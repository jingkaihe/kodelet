package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
)

func contextWithTUIConversation(ctx context.Context, conversationKey string) context.Context {
	return extensions.ContextWithExtensionUIScope(ctx, conversationKey)
}

func tuiConversationKeyFromContext(ctx context.Context) string {
	return extensions.ExtensionUIScopeFromContext(ctx)
}

func newConversationState(key, conversationID string, resumed bool, defaults conversationDefaults) *conversationState {
	profile := displayProfile(defaults.profile)
	profileOptions := normalizeProfileOptions(append([]string(nil), defaults.profileOptions...), profile)
	profileIndex := profileOptionIndex(profileOptions, profile)
	if profileIndex < 0 {
		profileIndex = 0
	}

	reasoningEffort := normalizeReasoningEffort(defaults.reasoningEffort)
	reasoningOptions := normalizeReasoningEffortOptions(append([]string(nil), defaults.reasoningEffortOptions...), reasoningEffort)
	reasoningIndex := reasoningEffortOptionIndex(reasoningOptions, reasoningEffort)
	if reasoningIndex < 0 {
		reasoningIndex = 0
	}

	status := "ready"
	if resumed {
		status = "loading"
	}
	return &conversationState{
		key:                     strings.TrimSpace(key),
		conversationID:          strings.TrimSpace(conversationID),
		conversationWasResumed:  resumed,
		loaded:                  !resumed,
		profile:                 profile,
		profileOptions:          profileOptions,
		profileIndex:            profileIndex,
		selectedModel:           strings.TrimSpace(defaults.selectedModel),
		modelOptions:            normalizeModelOptions(defaults.modelOptions, defaults.selectedModel),
		reasoningEffort:         reasoningEffort,
		reasoningEffortOptions:  reasoningOptions,
		reasoningEffortIndex:    reasoningIndex,
		reasoningPickerIndex:    reasoningIndex,
		reasoningEffortExplicit: defaults.reasoningEffortExplicit,
		cwd:                     defaults.cwd,
		requestedCWD:            defaults.requestedCWD,
		slashCommands:           withTUIBuiltInSlashCommands(nil),
		slashCommandIndex:       -1,
		autoFollow:              true,
		status:                  status,
	}
}

func (m *model) stateForKey(key string) *conversationState {
	if m == nil {
		return nil
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return m.conversationState
	}
	return m.conversations[key]
}

func (m *model) stateForRun(runID int) *conversationState {
	if m == nil || runID == 0 {
		return nil
	}
	if run := m.runs[runID]; run != nil {
		return m.conversations[run.conversationKey]
	}
	// Preserve compatibility with tests and injected runners that set the legacy
	// active fields directly without registering a run.
	if m.conversationState != nil && runID == m.activeRunID {
		return m.conversationState
	}
	return nil
}

func (m *model) saveActiveConversationPresentation() {
	if m == nil || m.conversationState == nil {
		return
	}
	m.draft = m.textarea.Value()
	m.viewportOffset = m.viewport.YOffset()
}

func (m *model) activateConversation(key string) (bool, tea.Cmd) {
	state := m.stateForKey(key)
	if state == nil {
		return false, nil
	}
	if m.conversationState == state {
		state.unread = false
		return true, nil
	}
	oldFocusKey, oldFocused := m.focusedExtensionSurfaceKey()
	var oldFocus tuiExtensionSurface
	if oldFocused {
		oldFocus = m.extensionSurfaces[oldFocusKey]
	}

	m.saveActiveConversationPresentation()
	m.cancelAudio()
	m.welcome.done = true
	m.welcomeSpin = welcomeSpinAnimation{}
	m.activeConversationKey = state.key
	m.conversationState = state
	state.unread = false
	m.pendingRefresh = false
	m.pendingRefreshBottom = false
	m.textarea.SetValue(state.draft)
	m.resize()
	cmds := m.updateExtensionSurfaceLayouts()
	cmds = append(cmds, m.extensionSurfaceFocusTransitionCommands(oldFocusKey, oldFocused, oldFocus)...)
	m.refreshViewport(false)
	if state.autoFollow {
		m.viewport.GotoBottom()
	} else {
		m.viewport.SetYOffset(state.viewportOffset)
	}
	m.loadVisibleImages()
	return true, tea.Sequence(cmds...)
}

func (m *model) createNewConversationAt(cwd string) tea.Cmd {
	m.nextConversationKey++
	key := fmt.Sprintf("new:%d", m.nextConversationKey)
	defaults := m.conversationDefaults
	defaults.cwd = m.defaultCWD
	defaults.requestedCWD = strings.TrimSpace(cwd)
	if defaults.requestedCWD != "" {
		defaults.cwd = defaults.requestedCWD
	}
	state := newConversationState(key, "", false, defaults)
	m.conversations[key] = state
	_, activateCmd := m.activateConversation(key)
	return tea.Batch(
		activateCmd,
		m.closeConversationPicker(),
		textarea.Blink,
		m.loadRemoteSlashCommands(state),
		m.loadRemoteMessageHistory(state),
	)
}

func (m *model) openNewConversationPrompt(initialCWD string) tea.Cmd {
	cancelButtonText := "Cancel"
	if m.conversationPicker != nil {
		cancelButtonText = "Back"
	}

	helpText := "Leave blank to use the execution environment's default working directory. Relative paths and ~ are resolved on the execution host."
	if m.defaultCWD != "" {
		helpText = fmt.Sprintf("Leave blank to use %s. Relative paths and ~ are resolved on the execution host.", displayCWD(m.defaultCWD))
	}
	return m.openUIPrompt(uiPromptState{
		mode:             uiPromptInput,
		origin:           uiPromptNewConversation,
		title:            "New conversation",
		message:          "Working directory",
		helpText:         helpText,
		defaultValue:     strings.TrimSpace(initialCWD),
		submitButtonText: "Create",
		cancelButtonText: cancelButtonText,
	})
}

func (m *model) ensureConversationID(state *conversationState) string {
	if m == nil || state == nil {
		return ""
	}
	if conversationID := strings.TrimSpace(state.conversationID); conversationID != "" {
		return conversationID
	}
	return m.setConversationID(state, convtypes.GenerateID())
}

// Typed turns and voice-first conversations freeze the same draft settings.
func (m model) conversationRequest(state *conversationState) chat.ChatRequest {
	request := chat.ChatRequest{
		ConversationID: state.conversationID,
		Profile:        profileForRequest(state.profile),
		CWD:            state.requestedCWD,
	}
	if !state.conversationWasResumed {
		// Keep resending the selected model on retries, rather than a CLI default.
		if selected := strings.TrimSpace(state.selectedModel); selected != "" {
			request.Options = &llmtypes.ExecutionOptions{Model: &selected}
		}
		request.ReasoningEffort = state.reasoningEffort
		request.EnvironmentProfile = m.environmentProfile
	} else if state.reasoningEffortExplicit {
		// Resumed conversations keep their saved effort unless one is chosen.
		request.ReasoningEffort = state.reasoningEffort
	}
	return request
}

func (m *model) setConversationID(state *conversationState, conversationID string) string {
	if m == nil || state == nil {
		return ""
	}
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return strings.TrimSpace(state.conversationID)
	}
	state.conversationID = conversationID
	return conversationID
}

func (m *model) startConversationStream(state *conversationState) tea.Cmd {
	if m == nil || state == nil || !m.remote || m.conversationStream == nil || (state.running && !state.streamTurnUncertain) || state.streamRunID != 0 {
		return nil
	}
	conversationID := strings.TrimSpace(state.conversationID)
	if conversationID == "" || !state.loaded {
		return nil
	}

	m.nextRunID++
	runID := m.nextRunID
	conversationKey := state.key
	streamCtx, cancel := context.WithCancel(contextWithTUIConversation(m.ctx, conversationKey))
	uiBroker := newTUIUIBrokerForConversation(m.runCh, runID, conversationKey)
	streamCtx = extensions.ContextWithUIInputBroker(streamCtx, uiBroker)
	state.streamRunID = runID
	state.cancelStream = cancel
	state.streamConnectedActive = false
	m.runs[runID] = &conversationRun{
		conversationKey: conversationKey,
		cancel:          cancel,
		observed:        true,
	}

	streamer := m.conversationStream
	runCh := m.runCh
	uiDone := m.ctx.Done()
	return func() tea.Msg {
		go func() {
			defer uiBroker.close()
			defer cancel()
			err := streamer.StreamConversation(streamCtx, conversationID, tuiSink{
				ch:              runCh,
				runID:           runID,
				conversationKey: conversationKey,
				done:            streamCtx.Done(),
			})
			cancel()
			select {
			case runCh <- conversationStreamDoneMsg{runID: runID, conversationKey: conversationKey, err: err}:
			case <-uiDone:
			}
		}()
		return nil
	}
}

func (m *model) stopConversationStream(state *conversationState) {
	if m == nil || state == nil {
		return
	}
	state.streamReconnectAttempt = 0
	state.streamTurnUncertain = false
	state.streamConnectedActive = false
	if state.streamRunID == 0 {
		return
	}
	runID := state.streamRunID
	if state.cancelStream != nil {
		state.cancelStream()
	}
	state.streamRunID = 0
	state.cancelStream = nil
	if run := m.runs[runID]; run != nil && run.observed {
		delete(m.runs, runID)
	}
	if m.runByState[state.key] == runID {
		delete(m.runByState, state.key)
	}
}

func conversationStreamReconnectDelay(attempt int) time.Duration {
	if attempt <= 1 {
		return conversationStreamReconnectInitialDelay
	}
	delay := conversationStreamReconnectInitialDelay
	for current := 1; current < attempt && delay < conversationStreamReconnectMaxDelay; current++ {
		delay *= 2
		if delay >= conversationStreamReconnectMaxDelay {
			return conversationStreamReconnectMaxDelay
		}
	}
	return delay
}

func reconnectConversationStreamAfter(conversationKey string, attempt int) tea.Cmd {
	delay := conversationStreamReconnectDelay(attempt)
	return tea.Tick(delay, func(time.Time) tea.Msg {
		return conversationStreamReconnectMsg{conversationKey: conversationKey, attempt: attempt}
	})
}

func markConversationStreamStableAfter(conversationKey string, runID int) tea.Cmd {
	return tea.Tick(conversationStreamStableDelay, func(time.Time) tea.Msg {
		return conversationStreamStableMsg{conversationKey: conversationKey, runID: runID}
	})
}

func reconcileConversationStreamAfter(conversationKey string, runID, turn, attempt int) tea.Cmd {
	delay := conversationStreamReconcileDelay
	if attempt > 0 {
		delay = conversationStreamReconnectDelay(attempt)
	}
	return tea.Tick(delay, func(time.Time) tea.Msg {
		return conversationStreamReconcileMsg{conversationKey: conversationKey, runID: runID, turn: turn, attempt: attempt}
	})
}

func conversationStreamShouldReconnect(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var classified interface {
		error
		Retryable() bool
	}
	if errors.As(err, &classified) {
		return classified.Retryable()
	}
	return true
}

func (m *model) cancelAllRuns() {
	for _, run := range m.runs {
		if run != nil && run.cancel != nil {
			run.cancel()
		}
	}
}
