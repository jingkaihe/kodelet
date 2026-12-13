package tui

import (
	"context"
	"fmt"
	"slices"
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

func newConversationState(key, conversationID string, resumed bool, defaults conversationSettings) *conversationState {
	// Each draft owns its picker options, independent of the startup defaults.
	defaults.profileOptions = slices.Clone(defaults.profileOptions)
	defaults.modelOptions = slices.Clone(defaults.modelOptions)
	defaults.reasoningEffortOptions = slices.Clone(defaults.reasoningEffortOptions)
	reasoningIndex := slices.Index(defaults.reasoningEffortOptions, defaults.reasoningEffort)
	status := "ready"
	if resumed {
		status = "loading"
	}
	return &conversationState{
		key:                    strings.TrimSpace(key),
		conversationID:         strings.TrimSpace(conversationID),
		conversationWasResumed: resumed,
		loaded:                 !resumed,
		conversationSettings:   defaults,
		profileIndex:           profileOptionIndex(defaults.profileOptions, defaults.profile),
		reasoningEffortIndex:   reasoningIndex,
		reasoningPickerIndex:   reasoningIndex,
		slashCommands:          withTUIBuiltInSlashCommands(nil),
		slashCommandIndex:      -1,
		autoFollow:             true,
		status:                 status,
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

func (state *conversationState) resetReadiness() {
	state.resourcesLoading = false
	state.resourceReload = false
	state.readinessStartedAt = time.Time{}
	state.readyDuration = 0
}

func (state *conversationState) beginRun(runID int, cancel context.CancelFunc) {
	state.running = true
	state.runCancelling = false
	state.activeRunID = runID
	state.cancelRun = cancel
	state.workingFrame = 0
	state.status = "working"
	state.err = nil
	state.updatedAt = time.Now()
}

func (state *conversationState) clearActiveRun() {
	state.finishActiveBlocks()
	state.clearActiveAssistantEntry()
	state.running = false
	state.runCancelling = false
	state.cancelRun = nil
	state.activeRunID = 0
	state.updatedAt = time.Now()
}

// finishRun returns the next queued command only after a successful turn.
func (state *conversationState) finishRun(err error, cancelled bool) string {
	state.clearActiveRun()
	switch {
	case cancelled:
		state.status = "cancelled"
	case err != nil:
		state.err = err
		state.status = "error"
	default:
		state.status = "ready"
	}
	if cancelled || err != nil {
		state.queuedFollowUps = nil
		if state.resourceReload {
			state.resetReadiness()
		}
	}
	if len(state.queuedFollowUps) == 0 {
		return ""
	}
	next := state.queuedFollowUps[0]
	state.queuedFollowUps = state.queuedFollowUps[1:]
	return next
}

// An inactive reconnect can end a turn without a terminal event. The next
// history refresh or run start will supply its status, not a queued command.
func (state *conversationState) finishUncertainRun(runID int) (finished, wasCancelling bool) {
	if runID == 0 || state.streamRunID != runID || !state.running || !state.streamTurnUncertain || state.streamConnectedActive {
		return false, false
	}
	wasCancelling = state.runCancelling
	state.clearActiveRun()
	state.streamTurnUncertain = false
	state.queuedFollowUps = nil
	return true, wasCancelling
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
		Profile:        state.profile,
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
	if m == nil || state == nil || m.conversationStream == nil || (state.running && !state.streamTurnUncertain) || state.streamRunID != 0 {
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
