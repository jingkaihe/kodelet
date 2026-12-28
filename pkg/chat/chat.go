// Package chat implements shared persisted chat orchestration for Kodelet UIs.
package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	conversationservice "github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/fragments"
	"github.com/jingkaihe/kodelet/pkg/llm"
	llmbase "github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	"github.com/jingkaihe/kodelet/pkg/tools"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

const (
	maxChatToolDisplayOutputBytes  = 128 * 1024
	chatToolOutputTruncationMarker = "\n\n[output truncated for remote display]"
	// ConversationStreamActiveHeader reports whether a conversation was active when a live stream attached.
	ConversationStreamActiveHeader = "X-Kodelet-Conversation-Active"
	// ClientIDHeader identifies one attached UI client, independently of its user login.
	ClientIDHeader = "X-Kodelet-Client-ID"
	// UICapabilitiesHeader declares UI features supported by a watching client.
	UICapabilitiesHeader = "X-Kodelet-UI-Capabilities"
)

// ChatRequest is the payload for a streamed chat turn.
type ChatRequest struct {
	UserMessageSource    string                     `json:"-"` // Server-only delegated input provenance.
	Message              string                     `json:"message"`
	Content              []ChatContentBlock         `json:"content,omitempty"`
	ConversationID       string                     `json:"conversationId,omitempty"`
	ParentConversationID string                     `json:"parentConversationId,omitempty"`
	Session              *convtypes.Session         `json:"session,omitempty"`
	ProjectID            string                     `json:"projectId,omitempty"` // Joined by a new conversation; a child inherits its parent's.
	TurnID               string                     `json:"turnId,omitempty"`
	RunnerID             string                     `json:"runnerId,omitempty"`
	SessionExtensionsID  string                     `json:"sessionExtensionsId,omitempty"`
	Profile              string                     `json:"profile,omitempty"`
	EnvironmentProfile   string                     `json:"environmentProfile,omitempty"`
	ReasoningEffort      string                     `json:"reasoningEffort,omitempty"`
	CWD                  string                     `json:"cwd,omitempty"`
	Options              *llmtypes.ExecutionOptions `json:"options,omitempty"`
	ClientCapabilities   *ChatClientCapabilities    `json:"clientCapabilities,omitempty"`
}

const (
	// RunnerIDMetadataKey identifies the remote runner that owns a conversation environment.
	RunnerIDMetadataKey = convtypes.RunnerIDMetadataKey
	// EnvironmentProfileMetadataKey stores the runner-owned profile independently from model policy.
	EnvironmentProfileMetadataKey = convtypes.RunnerEnvironmentProfileMetadataKey
)

// ChatClientCapabilities describes UI behavior supported by the client attached to a chat run.
type ChatClientCapabilities struct {
	InteractiveUI      bool `json:"interactiveUI"`
	PersistentWidgets  bool `json:"persistentWidgets"`
	PersistentSurfaces bool `json:"persistentSurfaces"`
}

// ChatContentBlock represents a typed chat content block.
type ChatContentBlock struct {
	Type     string              `json:"type"`
	Text     string              `json:"text,omitempty"`
	Command  string              `json:"command,omitempty"`
	Source   *ChatImageSource    `json:"source,omitempty"`
	ImageURL *ChatImageURLSource `json:"image_url,omitempty"`
}

// ChatImageSource represents embedded image data.
type ChatImageSource struct {
	Data      string `json:"data"`
	MediaType string `json:"media_type"`
}

// ChatImageURLSource represents URL-based image input.
type ChatImageURLSource struct {
	URL string `json:"url"`
}

// ChatEvent is a single streaming chat event.
type ChatEvent struct {
	ExtensionID       string                          `json:"extensionId,omitempty"`
	SourceID          string                          `json:"sourceId,omitempty"`
	DelegatedUser     bool                            `json:"delegatedUser,omitempty"`
	ResourceReloadID  string                          `json:"resource_reload_id,omitempty"`
	Kind              string                          `json:"kind"`
	ConversationID    string                          `json:"conversation_id,omitempty"`
	TurnID            string                          `json:"turn_id,omitempty"`
	ConversationName  string                          `json:"conversation_name,omitempty"`
	CWD               string                          `json:"cwd,omitempty"`
	Role              string                          `json:"role,omitempty"`
	Delta             string                          `json:"delta,omitempty"`
	Content           any                             `json:"content,omitempty"`
	TextData          any                             `json:"text_data,omitempty"`
	Usage             *llmtypes.Usage                 `json:"usage,omitempty"`
	Compaction        *llmtypes.CompactionMarker      `json:"compaction,omitempty"`
	BeforeCurrentUser bool                            `json:"before_current_user,omitempty"`
	ToolName          string                          `json:"tool_name,omitempty"`
	ToolCallID        string                          `json:"tool_call_id,omitempty"`
	Input             string                          `json:"input,omitempty"`
	ToolOutput        string                          `json:"tool_output,omitempty"`
	ToolResult        *tooltypes.StructuredToolResult `json:"tool_result,omitempty"`
	UIInput           *UIInputEvent                   `json:"ui_input,omitempty"`
	UIConfirm         *UIConfirmEvent                 `json:"ui_confirm,omitempty"`
	UISelect          *UISelectEvent                  `json:"ui_select,omitempty"`
	UINotify          *UINotifyEvent                  `json:"ui_notify,omitempty"`
	UIRequestID       string                          `json:"ui_request_id,omitempty"`
	UIWidget          *UIWidgetEvent                  `json:"ui_widget,omitempty"`
	UIWidgets         []UIWidgetEvent                 `json:"ui_widgets,omitempty"`
	UIWidgetRevision  string                          `json:"ui_widget_revision,omitempty"`
	UIPersistent      *UIPersistentEvent              `json:"ui_persistent,omitempty"`
	Cancelled         bool                            `json:"cancelled,omitempty"`
	Error             string                          `json:"error,omitempty"`
	ErrorCode         string                          `json:"errorCode,omitempty"`
	Result            *string                         `json:"result,omitempty"`
}

// UIInputEvent describes an extension-requested input prompt.
type UIInputEvent struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	HelpText         string `json:"helpText,omitempty"`
	Message          string `json:"message,omitempty"`
	Placeholder      string `json:"placeholder,omitempty"`
	DefaultValue     string `json:"defaultValue,omitempty"`
	SubmitButtonText string `json:"submitButtonText,omitempty"`
	CancelButtonText string `json:"cancelButtonText,omitempty"`
	Required         bool   `json:"required,omitempty"`
	Secret           bool   `json:"secret,omitempty"`
}

// UIConfirmEvent describes an extension-requested confirmation prompt.
type UIConfirmEvent struct {
	ID                string `json:"id"`
	Title             string `json:"title"`
	Message           string `json:"message,omitempty"`
	ConfirmButtonText string `json:"confirmButtonText,omitempty"`
	CancelButtonText  string `json:"cancelButtonText,omitempty"`
}

// UISelectEvent describes an extension-requested single-choice prompt.
type UISelectEvent struct {
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	Message          string   `json:"message,omitempty"`
	Options          []string `json:"options"`
	SubmitButtonText string   `json:"submitButtonText,omitempty"`
	CancelButtonText string   `json:"cancelButtonText,omitempty"`
}

// UINotifyEvent describes an extension-requested notification.
type UINotifyEvent struct {
	Title   string `json:"title,omitempty"`
	Message string `json:"message"`
}

// UIWidgetEvent carries one persistent extension widget snapshot or removal.
type UIWidgetEvent struct {
	Key         string             `json:"key"`
	ExtensionID string             `json:"extension_id"`
	Generation  string             `json:"generation"`
	ID          string             `json:"id"`
	Placement   string             `json:"placement,omitempty"`
	Frame       extensions.UIFrame `json:"frame"`
	Removed     bool               `json:"removed,omitempty"`
}

// ChatEventSink receives streamed chat events.
type ChatEventSink interface {
	Send(ChatEvent) error
}

// ConversationStreamLifecycleSink receives connection state for a persistent conversation stream.
type ConversationStreamLifecycleSink interface {
	ConversationStreamConnected(active bool) error
}

// ChatRunner executes a single persisted chat turn.
type ChatRunner interface {
	Run(ctx context.Context, req ChatRequest, sink ChatEventSink) (string, error)
}

// ConversationStreamer follows live events for a persisted conversation across turns.
type ConversationStreamer interface {
	StreamConversation(ctx context.Context, conversationID string, sink ChatEventSink) error
}

// ConversationSource supplies persisted conversation summaries and normalized history to a chat client.
type ConversationSource interface {
	ListConversations(ctx context.Context, limit int) ([]convtypes.ConversationSummary, error)
	LoadConversation(ctx context.Context, conversationID string) (ConversationHistory, error)
}

// ConversationSearcher optionally searches persisted conversations by full text.
type ConversationSearcher interface {
	SearchConversations(ctx context.Context, query string, limit int) (ConversationSearchResults, error)
}

type ConversationSearchResults struct {
	Conversations []convtypes.ConversationSummary
	// Pending counts conversations not yet indexed for search; results may
	// be incomplete while it is nonzero.
	Pending int
}

// ConversationHistory is the client-facing persisted state needed to resume a conversation.
type ConversationHistory struct {
	ID                     string
	ParentConversationID   string
	CWD                    string
	Title                  string
	Provider               string
	Model                  string
	Profile                string
	ReasoningEffort        string
	ReasoningEffortOptions []string
	RunnerID               string
	EnvironmentProfile     string
	UpdatedAt              time.Time
	Usage                  llmtypes.Usage
	Messages               []conversationservice.StreamableMessage
}

// ExtensionRuntimeProvider supplies extension runtimes for chat turns.
type ExtensionRuntimeProvider interface {
	Runtime(ctx context.Context, cwd string) (*extensions.Runtime, error)
}

type contextualExtensionRuntimeProvider interface {
	RuntimeWithCallContext(ctx context.Context, cwd string, callContext extensions.ExtensionCallContext) (*extensions.Runtime, error)
}

// EnvironmentResolver optionally selects a non-local environment for a chat request.
type EnvironmentResolver interface {
	ResolveEnvironment(ctx context.Context, req ChatRequest, conversationID string, config llmtypes.Config, resolvedCWD string) (agentenv.Environment, error)
}

// Executor orchestrates persisted chat turns, LLM threads, and execution environments.
type Executor struct {
	defaultCWD          string
	storage             llm.Storage
	extensionRuntimes   ExtensionRuntimeProvider
	environmentResolver EnvironmentResolver
	sessionsMu          sync.Mutex
	sessions            map[string]*defaultChatSession
	closed              bool
}

type defaultChatSession struct {
	mu                sync.Mutex
	thread            llmtypes.Thread
	configFingerprint string
	lastUsed          time.Time
	inUse             int
}

const (
	defaultChatSessionLimit   = 64
	defaultChatSessionIdleTTL = 30 * time.Minute
)

// NewExecutor creates a chat executor with cached conversation threads that
// persist to storage. The caller owns storage's database handle.
func NewExecutor(defaultCWD string, storage llm.Storage, extensionRuntimes ...ExtensionRuntimeProvider) *Executor {
	var provider ExtensionRuntimeProvider
	if len(extensionRuntimes) > 0 {
		provider = extensionRuntimes[0]
	}
	return &Executor{
		defaultCWD:        defaultCWD,
		storage:           storage,
		extensionRuntimes: provider,
		sessions:          make(map[string]*defaultChatSession),
	}
}

// Run executes a single persisted chat turn and streams events to the sink.
func (r *Executor) Run(ctx context.Context, req ChatRequest, sink ChatEventSink) (string, error) {
	if r == nil {
		return runDefaultChat(ctx, req, sink, "", nil, nil, nil)
	}
	r.sessionsMu.Lock()
	resolver := r.environmentResolver
	r.sessionsMu.Unlock()
	return runDefaultChat(ctx, req, sink, r.defaultCWD, r.extensionRuntimes, r, resolver)
}

// SetEnvironmentResolver configures remote environment selection for subsequent requests.
func (r *Executor) SetEnvironmentResolver(resolver EnvironmentResolver) {
	if r == nil {
		return
	}
	r.sessionsMu.Lock()
	r.environmentResolver = resolver
	r.sessionsMu.Unlock()
}

// Close releases cached conversation threads and their persistent transports.
func (r *Executor) Close() error {
	if r == nil {
		return nil
	}

	r.sessionsMu.Lock()
	if r.closed {
		r.sessionsMu.Unlock()
		return nil
	}
	r.closed = true
	sessions := make([]*defaultChatSession, 0, len(r.sessions))
	for _, session := range r.sessions {
		sessions = append(sessions, session)
	}
	r.sessions = make(map[string]*defaultChatSession)
	r.sessionsMu.Unlock()

	var firstErr error
	for _, session := range sessions {
		if err := closeDefaultChatSession(session); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// CloseConversation releases a cached thread when its conversation is removed.
func (r *Executor) CloseConversation(conversationID string) error {
	if r == nil {
		return nil
	}
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return nil
	}
	r.sessionsMu.Lock()
	session := r.sessions[conversationID]
	delete(r.sessions, conversationID)
	r.sessionsMu.Unlock()
	return closeDefaultChatSession(session)
}

// DefaultCWD returns the executor's configured default working directory.
func (r *Executor) DefaultCWD() string {
	if r == nil {
		return ""
	}
	return r.defaultCWD
}

// ExtensionRuntimeProvider returns the executor's configured extension runtime provider.
func (r *Executor) ExtensionRuntimeProvider() ExtensionRuntimeProvider {
	if r == nil {
		return nil
	}
	return r.extensionRuntimes
}

// RunDefaultChat executes a single persisted chat turn and streams events to the sink.
func RunDefaultChat(ctx context.Context, req ChatRequest, sink ChatEventSink, defaultCWD string, storage llm.Storage, extensionRuntimes ExtensionRuntimeProvider) (string, error) {
	executor := NewExecutor(defaultCWD, storage, extensionRuntimes)
	defer func() { _ = executor.Close() }()
	return executor.Run(ctx, req, sink)
}

func runDefaultChat(
	ctx context.Context,
	req ChatRequest,
	sink ChatEventSink,
	defaultCWD string,
	extensionRuntimes ExtensionRuntimeProvider,
	threadOwner *Executor,
	environmentResolver EnvironmentResolver,
) (resultSessionID string, resultErr error) {
	storage := threadOwner.threadStorage()
	req.Options = req.Options.Clone()
	if err := req.Options.Validate(); err != nil {
		return "", err
	}
	if req.Options != nil && req.Options.ReasoningEffort != nil {
		effort, _ := llmtypes.NormalizeReasoningEffort(*req.Options.ReasoningEffort)
		if req.ReasoningEffort != "" {
			legacy, err := llmtypes.NormalizeReasoningEffort(req.ReasoningEffort)
			if err != nil || legacy != effort {
				return "", errors.New("reasoningEffort conflicts with options.reasoningEffort")
			}
		}
		req.ReasoningEffort = effort
	}
	message, imageInputs, err := NormalizeRequest(req)
	if err != nil {
		return "", err
	}

	if message == "" && len(imageInputs) == 0 {
		return "", errors.New("message cannot be empty")
	}
	reload := false
	if command, args, found := slashcommands.Parse(message); found {
		reload, err = slashcommands.ParseReloadCommand(command, args)
		if err != nil {
			return req.ConversationID, err
		}
	}
	if reload {
		if len(imageInputs) > 0 {
			return req.ConversationID, errors.New("/reload does not accept images")
		}
		if strings.TrimSpace(req.RunnerID) == "" {
			return req.ConversationID, errors.New("/reload requires a runner-backed conversation")
		}
	}

	sessionID := strings.TrimSpace(req.ConversationID)
	if sessionID == "" {
		sessionID = convtypes.GenerateID()
	}
	if strings.TrimSpace(req.RunnerID) == "" && strings.TrimSpace(req.EnvironmentProfile) != "" {
		return sessionID, errors.New("environmentProfile requires a remote runner")
	}
	service, err := conversationServiceFor(storage.Conversations)
	if err != nil {
		return sessionID, err
	}
	if err := conversationservice.ValidateParentConversation(ctx, service, sessionID, req.ParentConversationID); err != nil {
		return sessionID, err
	}
	req.Session, err = conversationservice.ResolveConversationSession(ctx, service, sessionID, req.Session)
	if err != nil {
		return sessionID, err
	}
	invokedBy := "main"
	if strings.TrimSpace(req.ConversationID) != "" {
		invokedBy, err = resolveConversationInvokedBy(ctx, storage.Conversations, sessionID)
		if err != nil {
			return sessionID, err
		}
	}

	var llmConfig llmtypes.Config
	var resolvedCWD string
	var expectedCWD string
	var environmentProfile string
	if strings.TrimSpace(req.RunnerID) != "" {
		llmConfig, environmentProfile, err = ResolveRemoteConfigWithReasoningAndEnvironmentProfile(
			ctx,
			storage.Conversations,
			sessionID,
			strings.TrimSpace(req.Profile),
			req.ProfileReasoningEffort(),
			strings.TrimSpace(req.EnvironmentProfile),
		)
		if err == nil {
			resolvedCWD, expectedCWD = resolveRemoteWorkingDirectory(req.CWD, llmConfig.WorkingDirectory)
		}
	} else {
		llmConfig, resolvedCWD, err = ResolveConfigWithReasoning(
			ctx, storage.Conversations, sessionID, strings.TrimSpace(req.Profile),
			req.ProfileReasoningEffort(), strings.TrimSpace(req.CWD), defaultCWD,
		)
	}
	if err != nil {
		return sessionID, errors.Wrap(err, "failed to load configuration")
	}
	llmConfig, err = ResolveExecutionOptions(ctx, storage.Conversations, req, llmConfig)
	if err != nil {
		return sessionID, err
	}
	llmConfig.WorkingDirectory = resolvedCWD

	var extensionRuntime *extensions.Runtime
	var environment agentenv.Environment
	if strings.TrimSpace(req.RunnerID) != "" {
		if environmentResolver == nil {
			return sessionID, errors.New("remote runner environment resolver is unavailable")
		}
		environment, err = environmentResolver.ResolveEnvironment(ctx, req, sessionID, llmConfig, resolvedCWD)
		if err != nil {
			return sessionID, err
		}
	}
	extensionsDisabled := llmConfig.EnvironmentOptions().NoExtensions
	if environment == nil && extensionsDisabled != nil && *extensionsDisabled {
		// Do not initialize disabled extensions, including session.start hooks.
	} else if environment == nil && extensionRuntimes != nil {
		if contextualProvider, ok := extensionRuntimes.(contextualExtensionRuntimeProvider); ok {
			extensionRuntime, err = contextualProvider.RuntimeWithCallContext(ctx, resolvedCWD, extensionCallContext(sessionID, resolvedCWD, llmConfig, invokedBy))
		} else {
			extensionRuntime, err = extensionRuntimes.Runtime(ctx, resolvedCWD)
		}
	} else if environment == nil {
		extensionRuntime, err = extensions.NewRuntimeFromViper(ctx, resolvedCWD)
		if extensionRuntime != nil {
			defer func() {
				_ = extensionRuntime.Close()
			}()
		}
	}
	if err != nil {
		return sessionID, errors.Wrap(err, "failed to initialize extensions")
	}
	if extensionRuntime != nil {
		llmConfig.Extensions = extensionRuntime
	}

	if environment == nil {
		environment = agentenv.NewLocalEnvironment(resolvedCWD, extensionRuntime)
	}
	environmentHandedOff := false
	defer func() {
		if environmentHandedOff || environment == nil || !environment.IsOpen() {
			return
		}
		closeCtx := context.WithoutCancel(ctx)
		if closer, ok := environment.(agentenv.OutcomeCloser); ok {
			_ = closer.CloseWithOutcome(closeCtx, llmtypes.NewAgentRunOutcome(resultErr, ""))
			return
		}
		_ = environment.Close(closeCtx)
	}()
	runSpec := agentenv.RunSpec{
		Reload:                   reload,
		ConversationID:           sessionID,
		EnvironmentProfile:       environmentProfile,
		ExpectedWorkingDirectory: expectedCWD,
		Config:                   llmConfig,
		InvokedBy:                invokedBy,
	}
	var thread llmtypes.Thread
	releaseThread := func() {}
	checkpointSaved := false
	loadFailed := false
	prepareThread := func(ctx context.Context) error {
		if thread != nil {
			return nil
		}
		var newThread bool
		thread, newThread, releaseThread, err = acquireChatThread(threadOwner, sessionID, llmConfig)
		if err != nil {
			return errors.Wrap(err, "failed to create LLM thread")
		}
		thread.SetConversationID(sessionID)
		if newThread || !thread.IsPersisted() {
			if err := thread.EnablePersistence(ctx, true); err != nil {
				loadFailed = true
				return err
			}
		}
		// Another turn may have persisted this ID while we waited for its thread lock.
		if err := conversationservice.ValidateParentConversation(ctx, service, sessionID, req.ParentConversationID); err != nil {
			return err
		}
		_, hasSession := thread.GetMetadata()[convtypes.SessionMetadataKey]
		if req.Session != nil {
			if _, err := conversationservice.ResolveConversationSession(ctx, service, sessionID, req.Session); err != nil {
				return err
			}
			if !hasSession {
				thread.SetMetadataValue(convtypes.SessionMetadataKey, req.Session.MetadataValue())
			}
		} else if hasSession {
			return errors.New("conversation session changed during setup; retry the turn")
		}
		if req.ParentConversationID != "" {
			thread.SetMetadataValue(convtypes.ParentConversationIDMetadataKey, req.ParentConversationID)
		}
		if strings.TrimSpace(req.RunnerID) != "" {
			thread.SetMetadataValue(RunnerIDMetadataKey, strings.TrimSpace(req.RunnerID))
			thread.SetMetadataValue(EnvironmentProfileMetadataKey, environmentProfile)
		}
		return nil
	}
	defer func() {
		releaseThread()
		// Never cache a thread whose durable history failed to load.
		// A failed opening/user-message hook can leave admitted input only in the
		// durable checkpoint. Reload it rather than reuse the pre-input live cache.
		// Also evict a failed first turn's as-yet unsaved preferences.
		if threadOwner != nil && (loadFailed || ((checkpointSaved || req.Session != nil) && (resultErr != nil || ctx.Err() != nil))) {
			_ = threadOwner.CloseConversation(sessionID)
		}
	}()
	if strings.TrimSpace(req.RunnerID) != "" {
		ctx = agentenv.ContextWithRunCheckpoint(ctx, func(saveCtx context.Context, cwd string) error {
			llmConfig.WorkingDirectory = cwd
			if err := prepareThread(saveCtx); err != nil {
				return err
			}
			saver, ok := thread.(llmtypes.PendingUserMessageSaver)
			if !ok || !thread.IsPersisted() {
				return errors.New("cannot save the conversation before starting work")
			}
			if err := saver.SavePendingUserMessage(llmtypes.WithUserMessageSource(saveCtx, req.UserMessageSource), message, imageInputs...); err != nil {
				return errors.Wrap(err, "failed to save the user message before starting work")
			}
			checkpointSaved = true
			return nil
		})
	}
	var commandResult agentenv.CommandResult
	if reload {
		// The runner opens a fresh resource snapshot and rejects retained workers
		// and session callbacks. Never dispatch this host command to an extension
		// or the model, and finish cleanup before reporting success.
		manifest, openErr := environment.Open(ctx, runSpec)
		if openErr != nil {
			return sessionID, errors.Wrap(openErr, "failed to reload workspace resources")
		}
		llmConfig.WorkingDirectory = manifest.WorkingDirectory
		if err := environment.Close(ctx); err != nil {
			return sessionID, errors.Wrap(err, "failed to close reloaded workspace resources")
		}
		commandResult = agentenv.CommandResult{
			Matched:     true,
			Action:      agentenv.CommandActionRespond,
			CommandName: slashcommands.ReloadCommandName,
			Response:    "Reloaded workspace resources. Subsequent runs will use freshly discovered tools, schemas, recipes, skills, and context files.",
		}
	} else {
		commandResult, err = environment.ExecuteCommand(ctx, agentenv.CommandRequest{Message: message, RunSpec: runSpec})
	}
	if err != nil {
		return sessionID, err
	}
	if environment.IsOpen() {
		if effectiveCWD := strings.TrimSpace(environment.Manifest().WorkingDirectory); effectiveCWD != "" {
			llmConfig.WorkingDirectory = effectiveCWD
		}
	}
	if commandResult.Matched {
		switch commandResult.Action {
		case agentenv.CommandActionRespond:
			if err := prepareThread(ctx); err != nil {
				return sessionID, err
			}
			response := commandResult.Response
			var reloadMarkerID string
			if reload {
				response += "\n\n[Resource reload ID: " + convtypes.GenerateID() + "]"
				metadata := conversationservice.AddMessageDisplay(thread.GetMetadata(), response, agentenv.ResourcesReloadedDisplay, conversationservice.MessageDisplayKindResourceReload, "")
				thread.SetMetadataValue(conversationservice.MessageDisplayMetadataKey, metadata[conversationservice.MessageDisplayMetadataKey])
				reloadMarkerID = conversationservice.MessageDisplayKey(response)
			}
			if err := saveDirectCommandResponse(llmtypes.WithUserMessageSource(ctx, req.UserMessageSource), thread, message, response, imageInputs); err != nil {
				return sessionID, err
			}
			if err := sink.Send(ChatEvent{Kind: "conversation", ConversationID: sessionID, CWD: llmConfig.WorkingDirectory, Role: "assistant"}); err != nil {
				logger.G(ctx).WithError(err).Debug("failed to send extension command conversation event")
			}
			if !reload && strings.TrimSpace(commandResult.Response) != "" {
				if err := sink.Send(ChatEvent{Kind: "text", ConversationID: sessionID, Role: "assistant", Content: commandResult.Response}); err != nil {
					return sessionID, err
				}
			}
			if reload {
				if err := sink.Send(ChatEvent{Kind: conversationservice.MessageDisplayKindResourceReload, ResourceReloadID: reloadMarkerID, Content: agentenv.ResourcesReloadedDisplay, ConversationID: sessionID, CWD: llmConfig.WorkingDirectory}); err != nil {
					return sessionID, err
				}
			}
			if err := sink.Send(ChatEvent{Kind: "result", ConversationID: sessionID, Result: &commandResult.Response}); err != nil {
				logger.G(ctx).WithError(err).Debug("failed to send command result event")
			}
			return sessionID, nil
		case agentenv.CommandActionRunAgent:
			message = commandResult.Prompt
			if commandResult.DisplayOverride && strings.TrimSpace(commandResult.Display) != "" {
				displayContent := any(strings.TrimSpace(commandResult.Display))
				if contentBlocks := ContentBlocksForUserInput(strings.TrimSpace(commandResult.Display), imageInputs); len(contentBlocks) > 0 {
					displayContent = contentBlocks
				}
				if err := sink.Send(ChatEvent{
					Kind:           "user-message-display",
					SourceID:       req.UserMessageSource,
					DelegatedUser:  req.UserMessageSource != "",
					ConversationID: sessionID,
					Role:           "user",
					Content:        displayContent,
				}); err != nil {
					return sessionID, err
				}
			}
			if strings.TrimSpace(commandResult.RecipeName) != "" {
				llmConfig.RecipeName = commandResult.RecipeName
			}
			ApplyCommandRestrictions(ctx, &llmConfig, commandResult)
		default:
			logger.G(ctx).WithField("command", commandResult.CommandName).WithField("action", commandResult.Action).Warn("extension command returned unknown action")
		}
	}

	var renameName string
	if !commandResult.Matched {
		if command, args, found := slashcommands.Parse(message); found {
			renameName, _, err = slashcommands.ParseRenameCommand(command, args)
			if err != nil {
				return sessionID, err
			}
		}
	}

	if err := prepareThread(ctx); err != nil {
		return sessionID, err
	}
	if checkpointSaved && commandResult.Matched {
		setter, ok := thread.(interface {
			SetCommandConfig(llmtypes.Config)
		})
		if !ok {
			return sessionID, errors.New("conversation provider cannot apply command restrictions")
		}
		// The checkpoint cached this thread under the pre-command configuration.
		// Restore that policy before releasing the thread for the next turn.
		defer setter.SetCommandConfig(runSpec.Config)
		setter.SetCommandConfig(llmConfig)
	}
	if extensionSetter, ok := thread.(interface{ SetExtensions(any) }); ok {
		extensionSetter.SetExtensions(extensionRuntime)
	}

	if renameName != "" {
		name, err := conversationservice.RenameThread(ctx, thread, renameName)
		if err != nil {
			return sessionID, err
		}
		if err := sink.Send(ChatEvent{Kind: "conversation", ConversationID: sessionID, ConversationName: name, CWD: llmConfig.WorkingDirectory, Role: "assistant"}); err != nil {
			return sessionID, err
		}
		if err := sink.Send(ChatEvent{
			Kind:           "ui-notification",
			ConversationID: sessionID,
			UINotify: &UINotifyEvent{
				Title:   "Conversation renamed",
				Message: fmt.Sprintf("Renamed to %q", name),
			},
		}); err != nil {
			return sessionID, err
		}
		return sessionID, nil
	}
	if err := llm.SetEnvironment(thread, environment); err != nil {
		return sessionID, err
	}
	if commandResult.Matched && commandResult.Action == agentenv.CommandActionRunAgent {
		AddEnvironmentCommandDisplay(thread, commandResult)
	}
	if err := sink.Send(ChatEvent{
		Kind:           "conversation",
		ConversationID: sessionID,
		CWD:            llmConfig.WorkingDirectory,
		Role:           "assistant",
	}); err != nil {
		logger.G(ctx).WithError(err).Debug("failed to send initial conversation event")
	}

	handler := &chatMessageHandler{
		conversationID: sessionID,
		sink:           sink,
	}
	environmentHandedOff = true
	messageOpt := executionMessageOpt(req.Options)
	messageOpt.NoToolUse = messageOpt.NoToolUse || llmConfig.ExecutionOptions.ToolsDisabled()
	if strings.TrimSpace(req.RunnerID) != "" {
		ctx = contextWithCentralModelHelper(ctx, thread)
	}
	messageOpt.Images = imageInputs
	messageOpt.UserMessageSource = req.UserMessageSource
	result, err := thread.SendMessage(ctx, message, handler, messageOpt)
	if errors.Is(err, llmtypes.ErrPersistentDeadline) {
		return sessionID, llmtypes.ErrPersistentDeadline
	}
	if err != nil {
		return sessionID, errors.Wrap(err, "failed to process chat message")
	}
	if err := sink.Send(ChatEvent{Kind: "result", ConversationID: sessionID, Result: &result}); err != nil {
		logger.G(ctx).WithError(err).Debug("failed to send final result event")
	}

	return sessionID, nil
}

type assistantMessageAppender interface {
	AddAssistantMessage(ctx context.Context, message string)
}

func persistDirectCommandResponse(
	ctx context.Context,
	owner *Executor,
	conversationID string,
	config llmtypes.Config,
	runnerID string,
	environmentProfile string,
	message string,
	response string,
	images []string,
) error {
	thread, _, releaseThread, err := acquireChatThread(owner, conversationID, config)
	if err != nil {
		return errors.Wrap(err, "failed to create conversation thread for command response")
	}
	loadFailed := false
	defer func() {
		releaseThread()
		if loadFailed && owner != nil {
			_ = owner.CloseConversation(conversationID)
		}
	}()

	thread.SetConversationID(conversationID)
	if strings.TrimSpace(runnerID) != "" {
		thread.SetMetadataValue(RunnerIDMetadataKey, strings.TrimSpace(runnerID))
	}
	thread.SetMetadataValue(EnvironmentProfileMetadataKey, environmentProfile)
	if !thread.IsPersisted() {
		if err := thread.EnablePersistence(ctx, true); err != nil {
			loadFailed = true
			return err
		}
	}
	return saveDirectCommandResponse(ctx, thread, message, response, images)
}

func saveDirectCommandResponse(ctx context.Context, thread llmtypes.Thread, message, response string, images []string) error {
	appender, ok := thread.(assistantMessageAppender)
	if !ok {
		return errors.New("conversation provider cannot persist direct command responses")
	}
	thread.AddUserMessage(ctx, message, images...)
	if strings.TrimSpace(response) != "" {
		appender.AddAssistantMessage(ctx, response)
	}
	if err := thread.SaveConversation(ctx); err != nil {
		return errors.Wrap(err, "failed to persist direct command response")
	}
	return nil
}

func acquireChatThread(
	owner *Executor,
	sessionID string,
	config llmtypes.Config,
) (thread llmtypes.Thread, newThread bool, release func(), err error) {
	if owner == nil {
		thread, err = llm.NewThread(config)
		if err != nil {
			return nil, false, func() {}, err
		}
		return thread, true, func() {
			_ = llm.CloseThread(thread)
		}, nil
	}

	fingerprint, err := chatThreadConfigFingerprint(config)
	if err != nil {
		return nil, false, func() {}, err
	}

	owner.sessionsMu.Lock()
	if owner.closed {
		owner.sessionsMu.Unlock()
		return nil, false, func() {}, errors.New("chat runner is closed")
	}
	now := time.Now()
	evicted := owner.evictIdleSessionsLocked(sessionID, now)
	session := owner.sessions[sessionID]
	if session == nil {
		session = &defaultChatSession{lastUsed: now}
		owner.sessions[sessionID] = session
	}
	session.inUse++
	owner.sessionsMu.Unlock()
	for _, staleSession := range evicted {
		_ = closeDefaultChatSession(staleSession)
	}

	session.mu.Lock()
	// Close and CloseConversation detach sessions before waiting on session.mu.
	// Revalidate after acquiring it so a run cannot escape the owner's cache.
	owner.sessionsMu.Lock()
	runnerClosed := owner.closed
	sessionAttached := owner.sessions[sessionID] == session
	if runnerClosed || !sessionAttached {
		session.inUse--
		session.lastUsed = time.Now()
		owner.sessionsMu.Unlock()
		session.mu.Unlock()
		if runnerClosed {
			return nil, false, func() {}, errors.New("chat runner is closed")
		}
		return nil, false, func() {}, errors.New("chat session is closed")
	}
	owner.sessionsMu.Unlock()

	release = func() {
		session.mu.Unlock()
		owner.sessionsMu.Lock()
		session.inUse--
		session.lastUsed = time.Now()
		owner.sessionsMu.Unlock()
	}
	if session.thread != nil && session.configFingerprint == fingerprint {
		return session.thread, false, release, nil
	}
	oldThread := session.thread
	session.thread = nil
	session.configFingerprint = ""
	if err := llm.CloseThread(oldThread); err != nil {
		release()
		return nil, false, func() {}, err
	}

	thread, err = llm.NewThread(config, llm.WithStorage(owner.threadStorage()))
	if err != nil {
		release()
		return nil, false, func() {}, err
	}
	session.thread = thread
	session.configFingerprint = fingerprint
	return thread, true, release, nil
}

// conversationServiceFor reads conversations from store without owning it.
func conversationServiceFor(store conversationservice.ConversationStore) (*conversationservice.ConversationService, error) {
	if store == nil {
		return nil, errConversationStorageUnavailable
	}
	return conversationservice.NewConversationService(store), nil
}

// errConversationStorageUnavailable reports an executor without a
// conversation store, which can neither load nor persist conversations.
var errConversationStorageUnavailable = errors.New("conversation storage is unavailable")

// threadStorage returns the storage the executor's threads persist to. A nil
// executor has none, so its threads cannot be persisted.
func (r *Executor) threadStorage() llm.Storage {
	if r == nil {
		return llm.Storage{}
	}
	return r.storage
}

func chatThreadConfigFingerprint(config llmtypes.Config) (string, error) {
	config.Extensions = nil
	config.Profiles = nil
	config.Aliases = nil
	config.AllowedReasoningEfforts = nil
	// Config deliberately excludes execution options from JSON. Never reuse a
	// thread whose tool ceiling differs from this turn's effective restrictions.
	data, err := json.Marshal(struct {
		llmtypes.Config
		Policy *llmtypes.ExecutionOptions
	}{config, config.ExecutionOptions.Restrictions()})
	if err != nil {
		return "", errors.Wrap(err, "failed to fingerprint chat LLM configuration")
	}
	return string(data), nil
}

func (r *Executor) evictIdleSessionsLocked(currentID string, now time.Time) []*defaultChatSession {
	evicted := make([]*defaultChatSession, 0)
	for id, session := range r.sessions {
		if id == currentID || session.inUse != 0 || now.Sub(session.lastUsed) < defaultChatSessionIdleTTL {
			continue
		}
		delete(r.sessions, id)
		evicted = append(evicted, session)
	}

	for len(r.sessions) >= defaultChatSessionLimit {
		var oldestID string
		var oldest *defaultChatSession
		for id, session := range r.sessions {
			if id == currentID || session.inUse != 0 {
				continue
			}
			if oldest == nil || session.lastUsed.Before(oldest.lastUsed) {
				oldestID = id
				oldest = session
			}
		}
		if oldest == nil {
			break
		}
		delete(r.sessions, oldestID)
		evicted = append(evicted, oldest)
	}
	return evicted
}

func closeDefaultChatSession(session *defaultChatSession) error {
	if session == nil {
		return nil
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	err := llm.CloseThread(session.thread)
	session.thread = nil
	session.configFingerprint = ""
	return err
}

func resolveConversationInvokedBy(ctx context.Context, store conversationservice.ConversationStore, conversationID string) (string, error) {
	invokedBy, _, err := resolveConversationExtensionMetadata(ctx, store, conversationID)
	return invokedBy, err
}

func resolveConversationExtensionMetadata(ctx context.Context, store conversationservice.ConversationStore, conversationID string) (string, string, error) {
	service, err := conversationServiceFor(store)
	if err != nil {
		return "", "", errors.Wrap(err, "failed to open conversation service")
	}

	record, err := service.GetConversation(ctx, strings.TrimSpace(conversationID))
	if errors.Is(err, convtypes.ErrConversationNotFound) {
		return "main", "", nil
	}
	if err != nil {
		return "", "", errors.Wrap(err, "failed to load conversation context")
	}
	recipeName, _ := record.Metadata["recipe_name"].(string)
	return llmbase.ExtensionInvokedByFromMetadata(record.Metadata), strings.TrimSpace(recipeName), nil
}

// ResolveExtensionCallContext builds the extension context for an interactive
// operation, including the persisted origin of a resumed conversation.
func ResolveExtensionCallContext(ctx context.Context, store conversationservice.ConversationStore, conversationID, cwd string, config llmtypes.Config) (extensions.ExtensionCallContext, error) {
	conversationID = strings.TrimSpace(conversationID)
	invokedBy := "main"
	persistedRecipeName := ""
	if conversationID != "" {
		var err error
		invokedBy, persistedRecipeName, err = resolveConversationExtensionMetadata(ctx, store, conversationID)
		if err != nil {
			return extensions.ExtensionCallContext{}, err
		}
	}
	if strings.TrimSpace(config.RecipeName) == "" {
		config.RecipeName = persistedRecipeName
	}
	return extensionCallContext(conversationID, cwd, config, invokedBy), nil
}

func extensionCallContext(conversationID, cwd string, config llmtypes.Config, invokedBy string) extensions.ExtensionCallContext {
	return extensions.ExtensionCallContext{
		ConversationID: strings.TrimSpace(conversationID),
		CWD:            strings.TrimSpace(cwd),
		Provider:       strings.TrimSpace(config.Provider),
		Model:          strings.TrimSpace(config.Model),
		Profile:        strings.TrimSpace(config.Profile),
		RecipeName:     strings.TrimSpace(config.RecipeName),
		InvokedBy:      strings.TrimSpace(invokedBy),
	}
}

func ResolveConfig(ctx context.Context, store conversationservice.ConversationStore, conversationID, requestedProfile, requestedCWD, defaultCWDInput string) (llmtypes.Config, string, error) {
	return ResolveConfigWithReasoning(ctx, store, conversationID, requestedProfile, "", requestedCWD, defaultCWDInput)
}

func ResolveConfigWithReasoning(ctx context.Context, store conversationservice.ConversationStore, conversationID, requestedProfile, requestedReasoningEffort, requestedCWD, defaultCWDInput string) (llmtypes.Config, string, error) {
	defaultCWD, err := ResolveConfiguredDefaultCWD(defaultCWDInput)
	if err != nil {
		return llmtypes.Config{}, "", err
	}

	expandedRequestedCWD, err := ExpandCWDInput(requestedCWD, defaultCWD)
	if err != nil {
		return llmtypes.Config{}, "", err
	}

	if strings.TrimSpace(conversationID) == "" {
		config, err := ResolveConfigForNewConversation(requestedProfile, requestedReasoningEffort)
		if err != nil {
			return llmtypes.Config{}, "", err
		}
		resolution, err := conversationservice.ResolveCWD(ctx, nil, "", expandedRequestedCWD, defaultCWD, false)
		if err != nil {
			return llmtypes.Config{}, "", err
		}
		config.WorkingDirectory = resolution.CWD
		return config, resolution.CWD, nil
	}

	service, err := conversationServiceFor(store)
	if err != nil {
		return llmtypes.Config{}, "", errors.Wrap(err, "failed to open conversation service")
	}

	record, recordErr := service.GetConversation(ctx, conversationID)
	if recordErr == nil {
		if runnerID, _ := record.Metadata[RunnerIDMetadataKey].(string); strings.TrimSpace(runnerID) != "" {
			return llmtypes.Config{}, "", errors.Errorf("conversation is bound to runner %s and cannot be resumed as a local chat", strings.TrimSpace(runnerID))
		}
	}

	resolution, err := conversationservice.ResolveCWD(ctx, ServiceStoreAdapter{Service: service}, conversationID, expandedRequestedCWD, defaultCWD, false)
	if err != nil {
		return llmtypes.Config{}, "", err
	}

	if recordErr != nil {
		config, newErr := ResolveConfigForNewConversation(requestedProfile, requestedReasoningEffort)
		if newErr != nil {
			return llmtypes.Config{}, "", newErr
		}
		config.WorkingDirectory = resolution.CWD
		return config, resolution.CWD, nil
	}
	config, err := ResolveConfigForExistingConversation(record, requestedReasoningEffort)
	if err != nil {
		return llmtypes.Config{}, "", err
	}
	config.WorkingDirectory = resolution.CWD
	return config, resolution.CWD, nil
}

// ResolveRemoteConfigWithReasoning resolves only control-plane provider settings.
// The runner manifest supplies the authoritative workspace path and environment configuration.
func ResolveRemoteConfigWithReasoning(ctx context.Context, store conversationservice.ConversationStore, conversationID, requestedProfile, requestedReasoningEffort string) (llmtypes.Config, error) {
	config, _, err := ResolveRemoteConfigWithReasoningAndEnvironmentProfile(ctx, store, conversationID, requestedProfile, requestedReasoningEffort, "")
	return config, err
}

type profileResolverContextKey struct{}

// ContextWithProfileResolver installs the daemon's caller/runner-bound profile lookup.
func ContextWithProfileResolver(ctx context.Context, resolve func(string, string) (llmtypes.Config, error)) context.Context {
	return context.WithValue(ctx, profileResolverContextKey{}, resolve)
}

func resolveRemoteNewConversationConfig(ctx context.Context, profile, effort string) (llmtypes.Config, error) {
	if resolve, ok := ctx.Value(profileResolverContextKey{}).(func(string, string) (llmtypes.Config, error)); ok {
		return resolve(profile, effort)
	}
	return ResolveConfigForNewConversation(profile, effort)
}

// ResolveRemoteConfigWithReasoningAndEnvironmentProfile resolves central model policy and the independently locked runner profile.
func ResolveRemoteConfigWithReasoningAndEnvironmentProfile(ctx context.Context, store conversationservice.ConversationStore, conversationID, requestedProfile, requestedReasoningEffort, requestedEnvironmentProfile string) (llmtypes.Config, string, error) {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		config, err := resolveRemoteNewConversationConfig(ctx, requestedProfile, requestedReasoningEffort)
		config.WorkingDirectory = ""
		return config, NormalizeEnvironmentProfile(requestedEnvironmentProfile), err
	}

	service, err := conversationServiceFor(store)
	if err != nil {
		return llmtypes.Config{}, "", errors.Wrap(err, "failed to open conversation service")
	}

	record, err := service.GetConversation(ctx, conversationID)
	if err != nil {
		if !errors.Is(err, convtypes.ErrConversationNotFound) {
			return llmtypes.Config{}, "", errors.Wrap(err, "failed to load remote conversation")
		}
		config, configErr := resolveRemoteNewConversationConfig(ctx, requestedProfile, requestedReasoningEffort)
		config.WorkingDirectory = ""
		return config, NormalizeEnvironmentProfile(requestedEnvironmentProfile), configErr
	}
	config, err := resolveConfigForExistingConversation(ctx, record, requestedReasoningEffort)
	if err != nil {
		return llmtypes.Config{}, "", err
	}
	environmentProfile, err := resolveEnvironmentProfile(record.Metadata, requestedEnvironmentProfile)
	if err != nil {
		return llmtypes.Config{}, "", err
	}
	config.WorkingDirectory = strings.TrimSpace(record.CWD)
	return config, environmentProfile, nil
}

func resolveRemoteWorkingDirectory(requestedCWD, storedCWD string) (string, string) {
	requestedCWD = strings.TrimSpace(requestedCWD)
	storedCWD = strings.TrimSpace(storedCWD)
	if requestedCWD == "" {
		requestedCWD = storedCWD
	}
	return requestedCWD, storedCWD
}

// NormalizeEnvironmentProfile maps blank and the reserved default name to runner base configuration.
func NormalizeEnvironmentProfile(profile string) string {
	profile = strings.TrimSpace(profile)
	if strings.EqualFold(profile, "default") {
		return ""
	}
	return profile
}

func resolveEnvironmentProfile(metadata map[string]any, requested string) (string, error) {
	requested = NormalizeEnvironmentProfile(requested)
	stored := ""
	if metadata != nil {
		if value, exists := metadata[EnvironmentProfileMetadataKey]; exists {
			profile, ok := value.(string)
			if !ok {
				return "", errors.New("conversation environment profile metadata is invalid")
			}
			stored = NormalizeEnvironmentProfile(profile)
		}
	}
	if requested != "" && requested != stored {
		locked := stored
		if locked == "" {
			locked = "default"
		}
		return "", errors.Errorf("conversation environment profile is locked to %q; cannot resume with %q", locked, requested)
	}
	if requested != "" {
		return requested, nil
	}
	return stored, nil
}

type ServiceStoreAdapter struct {
	Service conversationservice.ConversationServiceInterface
}

func (s ServiceStoreAdapter) Save(context.Context, convtypes.ConversationRecord) error {
	return errors.New("save not implemented")
}

func (s ServiceStoreAdapter) Delete(context.Context, string) error {
	return errors.New("delete not implemented")
}

func (s ServiceStoreAdapter) Query(context.Context, convtypes.QueryOptions) (convtypes.QueryResult, error) {
	return convtypes.QueryResult{}, errors.New("query not implemented")
}

func (s ServiceStoreAdapter) Close() error { return nil }

func (s ServiceStoreAdapter) Load(ctx context.Context, id string) (convtypes.ConversationRecord, error) {
	record, err := s.Service.GetConversation(ctx, id)
	if err != nil {
		return convtypes.ConversationRecord{}, err
	}
	return convtypes.ConversationRecord{
		ID:                record.ID,
		CWD:               record.CWD,
		Provider:          record.Provider,
		Metadata:          record.Metadata,
		RawMessages:       record.RawMessages,
		CompactionHistory: record.CompactionHistory,
		CreatedAt:         record.CreatedAt,
		UpdatedAt:         record.UpdatedAt,
		Usage:             record.Usage,
		Summary:           record.Summary,
		ToolResults:       record.ToolResults,
	}, nil
}

func ResolveConfigForNewConversation(requestedProfile string, requestedReasoningEfforts ...string) (llmtypes.Config, error) {
	requestedReasoningEffort := ""
	if len(requestedReasoningEfforts) > 0 {
		requestedReasoningEffort = requestedReasoningEfforts[0]
	}
	config, err := llm.GetConfigFromViperWithProfile(requestedProfile)
	if err != nil {
		return llmtypes.Config{}, err
	}
	if strings.TrimSpace(requestedReasoningEffort) != "" {
		config.ReasoningEffort = requestedReasoningEffort
	}
	if err := llmtypes.NormalizeReasoningConfig(&config); err != nil {
		return llmtypes.Config{}, err
	}
	return config, nil
}

func ResolveConfigForExistingConversation(record *conversationservice.GetConversationResponse, requestedReasoningEfforts ...string) (llmtypes.Config, error) {
	return resolveConfigForExistingConversation(context.Background(), record, requestedReasoningEfforts...)
}

func resolveConfigForExistingConversation(ctx context.Context, record *conversationservice.GetConversationResponse, requestedReasoningEfforts ...string) (llmtypes.Config, error) {
	requestedReasoningEffort := ""
	if len(requestedReasoningEfforts) > 0 {
		requestedReasoningEffort = requestedReasoningEfforts[0]
	}
	if record != nil {
		snapshot, hasSnapshot, err := conversationservice.ConfigSnapshotFromMetadata(record.Metadata)
		if err != nil {
			return llmtypes.Config{}, errors.Wrap(err, "failed to load the conversation's saved settings")
		}
		if hasSnapshot {
			requested, err := llmtypes.NormalizeReasoningEffort(requestedReasoningEffort)
			if err != nil {
				return llmtypes.Config{}, err
			}
			base, policy, err := snapshotBaseConfig(ctx, snapshot)
			if err != nil {
				return llmtypes.Config{}, err
			}
			var allowed []string
			if policy {
				allowed = slices.Clone(base.AllowedReasoningEfforts)
			}
			config, err := snapshot.Apply(base)
			if err != nil {
				return llmtypes.Config{}, err
			}
			// Effort may change between turns; the next save updates the snapshot.
			if requested != "" && requested != config.ReasoningEffort {
				options := snapshot.ReasoningEffortOptions(allowed)
				if !slices.Contains(options, requested) {
					return llmtypes.Config{}, errors.Errorf("reasoning effort %q is not available for this conversation; choose one of: %s", requested, strings.Join(options, ", "))
				}
				config.ReasoningEffort = requested
			}
			return config, nil
		}
	}

	profileName := ""
	hasStoredProfile := false
	if record != nil && record.Metadata != nil {
		if rawProfile, ok := record.Metadata["profile"].(string); ok {
			hasStoredProfile = true
			profileName = NormalizeRequestedProfile(rawProfile)
		}
	}

	var (
		config llmtypes.Config
		err    error
	)
	if hasStoredProfile && profileName == "" {
		config, err = llm.GetConfigFromViperWithoutProfile()
	} else {
		config, err = llm.GetConfigFromViperWithProfile(profileName)
	}
	if err != nil {
		return llmtypes.Config{}, err
	}

	if record == nil {
		return config, nil
	}

	if strings.TrimSpace(record.Provider) != "" {
		config.Provider = strings.TrimSpace(record.Provider)
	}
	if record.Metadata != nil {
		if model, ok := record.Metadata["model"].(string); ok && strings.TrimSpace(model) != "" {
			config.Model = strings.TrimSpace(model)
		}

		if strings.EqualFold(config.Provider, "openai") {
			if config.OpenAI == nil {
				config.OpenAI = &llmtypes.OpenAIConfig{}
			}
			if platform, ok := record.Metadata["platform"].(string); ok && strings.TrimSpace(platform) != "" {
				config.OpenAI.Platform = strings.TrimSpace(platform)
			}
			if apiMode, ok := record.Metadata["api_mode"].(string); ok && strings.TrimSpace(apiMode) != "" {
				config.OpenAI.APIMode = llmtypes.OpenAIAPIMode(strings.TrimSpace(apiMode))
			}
			if serviceTier, ok := record.Metadata["service_tier"].(string); ok && strings.TrimSpace(serviceTier) != "" {
				config.OpenAI.ServiceTier = llmtypes.OpenAIServiceTier(strings.TrimSpace(serviceTier))
			}
		}
	}

	if strings.TrimSpace(requestedReasoningEffort) != "" {
		return llmtypes.Config{}, errors.New("cannot override reasoning_effort when resuming a legacy conversation without config_snapshot metadata")
	}
	return config, nil
}

func NormalizeRequestedProfile(profile string) string {
	return strings.TrimSpace(profile)
}

// snapshotBaseConfig loads the live config a snapshot overlays; policy reports
// whether its allowed_reasoning_efforts still apply to the conversation.
func snapshotBaseConfig(ctx context.Context, snapshot *llmtypes.ConversationConfigSnapshot) (config llmtypes.Config, policy bool, err error) {
	profileName := NormalizeRequestedProfile(snapshot.Profile)
	switch {
	case snapshot.ExtensionProfile:
		config, err = extensionSnapshotBase(ctx, snapshot)
		return config, true, err
	case profileName != "" && llm.HasConfiguredProfile(profileName):
		config, err = llm.GetConfigFromViperWithProfile(profileName)
		return config, true, err
	default:
		config, err = llm.GetConfigFromViperWithoutProfile()
		return config, profileName == "", err
	}
}

// ConversationReasoningEffortOptions lists efforts for a conversation's next
// turn, or nil for legacy conversations without a config snapshot. Extension
// profiles need the caller's profile resolver installed in ctx.
func ConversationReasoningEffortOptions(ctx context.Context, record *conversationservice.GetConversationResponse) []string {
	if record == nil {
		return nil
	}
	snapshot, hasSnapshot, err := conversationservice.ConfigSnapshotFromMetadata(record.Metadata)
	if err != nil || !hasSnapshot {
		return nil
	}
	base, policy, err := snapshotBaseConfig(ctx, snapshot)
	if err != nil {
		// Without the live policy, offer nothing the next turn might reject.
		effort, _ := llmtypes.NormalizeReasoningEffort(snapshot.ReasoningEffort)
		return []string{effort}
	}
	var allowed []string
	if policy {
		allowed = base.AllowedReasoningEfforts
	}
	return snapshot.ReasoningEffortOptions(allowed)
}

func NormalizeRequest(req ChatRequest) (string, []string, error) {
	message := strings.TrimSpace(req.Message)
	if len(req.Content) == 0 {
		return message, nil, nil
	}

	textParts := make([]string, 0, len(req.Content))
	imageInputs := make([]string, 0, len(req.Content))

	for _, block := range req.Content {
		switch block.Type {
		case "text":
			if trimmed := strings.TrimSpace(block.Text); trimmed != "" {
				textParts = append(textParts, trimmed)
			}
		case "image":
			if block.Source != nil {
				data := strings.TrimSpace(block.Source.Data)
				mediaType := strings.TrimSpace(block.Source.MediaType)
				if data == "" || mediaType == "" {
					return "", nil, errors.New("image source must include data and media_type")
				}
				imageInputs = append(imageInputs, fmt.Sprintf("data:%s;base64,%s", mediaType, data))
				continue
			}

			if block.ImageURL != nil {
				url := strings.TrimSpace(block.ImageURL.URL)
				if url == "" {
					return "", nil, errors.New("image_url must include url")
				}
				imageInputs = append(imageInputs, url)
				continue
			}

			return "", nil, errors.New("image block must include source or image_url")
		default:
			return "", nil, errors.Errorf("unsupported content block type: %s", block.Type)
		}
	}

	if len(textParts) > 0 {
		message = strings.Join(textParts, "\n\n")
	}

	return message, imageInputs, nil
}

func newFragmentProcessor(cwd string) (*fragments.Processor, error) {
	return fragments.NewFragmentProcessor(fragments.WithDefaultDirsForCWD(cwd))
}

func TryExtensionCommand(
	ctx context.Context,
	message string,
	extensionRuntime *extensions.Runtime,
	llmConfig llmtypes.Config,
	conversationID string,
	workingDir string,
) (*extensions.RoutedCommandResult, bool, error) {
	if extensionRuntime == nil {
		return nil, false, nil
	}

	command, args, found := slashcommands.Parse(message)
	if !found {
		return nil, false, nil
	}

	result, err := extensionRuntime.TryCommand(ctx, message, command, args, extensions.ExtensionCallContext{
		ConversationID: conversationID,
		CWD:            workingDir,
		Provider:       llmConfig.Provider,
		Model:          llmConfig.Model,
		Profile:        llmConfig.Profile,
		RecipeName:     llmConfig.RecipeName,
		InvokedBy:      "main",
	})
	if err != nil {
		return nil, false, err
	}
	if result == nil || !result.Matched {
		return nil, false, nil
	}
	return result, true, nil
}

func ExpandSlashCommand(ctx context.Context, message string, cwd string) (string, *slashcommands.Expansion, error) {
	command, args, found := slashcommands.Parse(message)
	if !found {
		return message, nil, nil
	}

	processor, err := newFragmentProcessor(cwd)
	if err != nil {
		return "", nil, errors.Wrap(err, "failed to initialize slash commands")
	}

	expansion, err := slashcommands.Expand(ctx, processor, command, args)
	if err != nil {
		return "", nil, err
	}

	return expansion.Prompt, expansion, nil
}

func ApplyFragmentRestrictions(ctx context.Context, llmConfig *llmtypes.Config, fragmentMetadata *fragments.Metadata) {
	if fragmentMetadata == nil {
		return
	}

	if len(fragmentMetadata.AllowedTools) > 0 {
		if err := tools.ValidateTools(fragmentMetadata.AllowedTools); err != nil {
			logger.G(ctx).WithError(err).Warn("Invalid tools in fragment metadata, ignoring allowed_tools")
		} else {
			llmConfig.AllowedTools = fragmentMetadata.AllowedTools
			llmConfig.RecipeToolRestriction = true
		}
	}
}

// ApplyCommandRestrictions applies model/tool restrictions returned by an environment command.
func ApplyCommandRestrictions(ctx context.Context, llmConfig *llmtypes.Config, result agentenv.CommandResult) {
	ApplyFragmentRestrictions(ctx, llmConfig, &fragments.Metadata{
		AllowedTools: result.AllowedTools,
	})
}

func AddSlashCommandDisplay(thread llmtypes.Thread, expansion *slashcommands.Expansion) {
	if thread == nil || expansion == nil {
		return
	}

	metadata := conversationservice.AddSlashCommandDisplay(thread.GetMetadata(), expansion.Prompt, expansion.Display, expansion.Command)
	for key, value := range metadata {
		thread.SetMetadataValue(key, value)
	}
}

func AddExtensionCommandDisplay(thread llmtypes.Thread, result *extensions.RoutedCommandResult) {
	if thread == nil || result == nil {
		return
	}

	metadata := commandDisplayMetadata(thread.GetMetadata(), result.Prompt, result.Display, result.CommandName, result.DisplayOverride)
	for key, value := range metadata {
		thread.SetMetadataValue(key, value)
	}
}

// AddEnvironmentCommandDisplay stores the compact display for an environment-routed command.
func AddEnvironmentCommandDisplay(thread llmtypes.Thread, result agentenv.CommandResult) {
	if thread == nil || !result.Matched {
		return
	}

	metadata := commandDisplayMetadata(thread.GetMetadata(), result.Prompt, result.Display, result.CommandName, result.DisplayOverride)
	for key, value := range metadata {
		thread.SetMetadataValue(key, value)
	}
}

func commandDisplayMetadata(metadata map[string]any, prompt, display, command string, override bool) map[string]any {
	if override {
		return conversationservice.AddMessageDisplay(metadata, prompt, display, "", "")
	}
	return conversationservice.AddSlashCommandDisplay(metadata, prompt, display, command)
}

func BuildState(
	ctx context.Context,
	llmConfig llmtypes.Config,
	sessionID string,
	workingDir string,
	extensionRuntime *extensions.Runtime,
) (*tools.BasicState, error) {
	stateOpts := []tools.BasicStateOption{
		tools.WithWorkingDirectory(workingDir),
		tools.WithLLMConfig(llmConfig),
		tools.WithMainTools(),
		tools.WithSkillTool(),
	}
	if extensionRuntime != nil {
		stateOpts = append(stateOpts, tools.WithExtensionTools(extensionRuntime.Tools()))
	}

	return tools.NewBasicState(ctx, stateOpts...), nil
}

type chatMessageHandler struct {
	conversationID string
	sink           ChatEventSink
	broadcast      func(string, ChatEvent)
	eventMu        sync.Mutex
	usageMu        sync.Mutex
	hasLastUsage   bool
	lastUsage      llmtypes.Usage
}

func (h *chatMessageHandler) sendEvent(event ChatEvent) {
	h.eventMu.Lock()
	defer h.eventMu.Unlock()
	_ = h.sink.Send(event)
	if h.broadcast != nil {
		h.broadcast(h.conversationID, event)
	}
}

func (h *chatMessageHandler) HandleText(text string) {
	h.HandleStructuredText(text, nil)
}

func (h *chatMessageHandler) HandleStructuredText(text string, data any) {
	if strings.TrimSpace(text) == "" {
		return
	}

	event := ChatEvent{
		Kind:           "text",
		Content:        text,
		TextData:       data,
		ConversationID: h.conversationID,
		Role:           "assistant",
	}
	h.sendEvent(event)
}

func (h *chatMessageHandler) HandleCompaction(marker llmtypes.CompactionMarker, beforeCurrentUser bool) {
	h.sendEvent(ChatEvent{
		Kind:              "context-compacted",
		ConversationID:    h.conversationID,
		Compaction:        &marker,
		BeforeCurrentUser: beforeCurrentUser,
	})
}

func (h *chatMessageHandler) HandleResourceReload(kind, markerID, text string) {
	h.sendEvent(ChatEvent{Kind: kind, ResourceReloadID: markerID, Content: text, ConversationID: h.conversationID})
}

func (h *chatMessageHandler) HandleUserMessage(content string, images []string) {
	h.HandleSourcedUserMessage(content, images, "")
}

func (h *chatMessageHandler) HandleExtensionUserMessage(content, extensionID string) {
	h.sendEvent(ChatEvent{
		Kind:           "user-message",
		ExtensionID:    extensionID,
		Content:        content,
		ConversationID: h.conversationID,
		Role:           "user",
	})
}

func (h *chatMessageHandler) HandleSourcedUserMessage(content string, images []string, sourceID string) {
	contentBlocks := ContentBlocksForUserInput(content, images)

	var eventContent any = content
	if len(contentBlocks) > 0 {
		eventContent = contentBlocks
	}

	h.sendEvent(ChatEvent{
		Kind:           "user-message",
		SourceID:       sourceID,
		DelegatedUser:  sourceID != "",
		Content:        eventContent,
		ConversationID: h.conversationID,
		Role:           "user",
	})
}

func ContentBlocksForUserInput(text string, imageInputs []string) []ChatContentBlock {
	hasImages := false
	for _, imageInput := range imageInputs {
		if strings.TrimSpace(imageInput) != "" {
			hasImages = true
			break
		}
	}
	if !hasImages {
		return nil
	}

	contentBlocks := make([]ChatContentBlock, 0, len(imageInputs)+1)
	if trimmed := strings.TrimSpace(text); trimmed != "" {
		contentBlocks = append(contentBlocks, ChatContentBlock{Type: "text", Text: trimmed})
	}

	for _, imageInput := range imageInputs {
		imageInput = strings.TrimSpace(imageInput)
		if imageInput == "" {
			continue
		}
		if strings.HasPrefix(imageInput, "data:") {
			if source, ok := ParseDataURL(imageInput); ok {
				contentBlocks = append(contentBlocks, ChatContentBlock{Type: "image", Source: source})
				continue
			}
		}
		if !strings.HasPrefix(imageInput, "https://") {
			dataURL, err := llmbase.ReadImageFileAsDataURL(strings.TrimPrefix(imageInput, "file://"))
			if err == nil {
				if source, ok := ParseDataURL(dataURL); ok {
					contentBlocks = append(contentBlocks, ChatContentBlock{Type: "image", Source: source})
					continue
				}
			}
		}

		contentBlocks = append(contentBlocks, ChatContentBlock{
			Type:     "image",
			ImageURL: &ChatImageURLSource{URL: imageInput},
		})
	}

	return contentBlocks
}

func (h *chatMessageHandler) HandleToolUse(toolCallID string, toolName string, input string) {
	event := ChatEvent{
		Kind:           "tool-use",
		ConversationID: h.conversationID,
		Role:           "assistant",
		ToolCallID:     toolCallID,
		ToolName:       toolName,
		Input:          input,
	}
	h.sendEvent(event)
}

func (h *chatMessageHandler) HandleToolUpdate(toolCallID string, toolName string, result tooltypes.ToolResult) {
	structuredResult := result.StructuredData()
	if structuredResult.ToolName == "" || structuredResult.ToolName == "unknown" {
		structuredResult.ToolName = toolName
	}

	event := ChatEvent{
		Kind:           "tool-update",
		ConversationID: h.conversationID,
		Role:           "assistant",
		ToolCallID:     toolCallID,
		ToolName:       structuredResult.ToolName,
		ToolOutput:     chatToolDisplayOutput(result, structuredResult.ToolName),
		ToolResult:     &structuredResult,
	}
	h.sendEvent(event)
}

func (h *chatMessageHandler) HandleToolResult(toolCallID string, toolName string, result tooltypes.ToolResult) {
	structuredResult := result.StructuredData()
	if structuredResult.ToolName == "" || structuredResult.ToolName == "unknown" {
		structuredResult.ToolName = toolName
	}

	event := ChatEvent{
		Kind:           "tool-result",
		ConversationID: h.conversationID,
		Role:           "assistant",
		ToolCallID:     toolCallID,
		ToolName:       structuredResult.ToolName,
		ToolOutput:     chatToolDisplayOutput(result, structuredResult.ToolName),
		ToolResult:     &structuredResult,
	}
	h.sendEvent(event)
}

func chatToolDisplayOutput(result tooltypes.ToolResult, toolName string) string {
	if result == nil || toolName == "bash" {
		return ""
	}
	output := result.GetResult()
	if len(output) <= maxChatToolDisplayOutputBytes {
		return output
	}
	limit := maxChatToolDisplayOutputBytes - len(chatToolOutputTruncationMarker)
	for limit > 0 && !utf8.RuneStart(output[limit]) {
		limit--
	}
	return output[:limit] + chatToolOutputTruncationMarker
}

func (h *chatMessageHandler) HandleThinking(thinking string) {
	if strings.TrimSpace(thinking) == "" {
		return
	}

	event := ChatEvent{
		Kind:           "thinking",
		Content:        thinking,
		ConversationID: h.conversationID,
		Role:           "assistant",
	}
	h.sendEvent(event)
}

func (h *chatMessageHandler) HandleDone() {}

func (h *chatMessageHandler) HandleUsage(usage llmtypes.Usage) {
	usage = usage.ForDisplay()
	h.usageMu.Lock()
	if h.hasLastUsage && reflect.DeepEqual(h.lastUsage, usage) {
		h.usageMu.Unlock()
		return
	}
	h.lastUsage = usage
	h.hasLastUsage = true
	h.usageMu.Unlock()

	h.sendEvent(ChatEvent{
		Kind:           "usage",
		ConversationID: h.conversationID,
		Role:           "assistant",
		Usage:          &usage,
	})
}

func (h *chatMessageHandler) HandleTextDelta(delta string) {
	if delta == "" {
		return
	}

	event := ChatEvent{
		Kind:           "text-delta",
		Delta:          delta,
		ConversationID: h.conversationID,
		Role:           "assistant",
	}
	h.sendEvent(event)
}

func (h *chatMessageHandler) HandleThinkingStart() {
	event := ChatEvent{
		Kind:           "thinking-start",
		ConversationID: h.conversationID,
		Role:           "assistant",
	}
	h.sendEvent(event)
}

func (h *chatMessageHandler) HandleThinkingDelta(delta string) {
	if delta == "" {
		return
	}

	event := ChatEvent{
		Kind:           "thinking-delta",
		Delta:          delta,
		ConversationID: h.conversationID,
		Role:           "assistant",
	}
	h.sendEvent(event)
}

func (h *chatMessageHandler) HandleThinkingBlockEnd() {
	event := ChatEvent{
		Kind:           "thinking-end",
		ConversationID: h.conversationID,
		Role:           "assistant",
	}
	h.sendEvent(event)
}

func (h *chatMessageHandler) HandleContentBlockEnd() {
	event := ChatEvent{
		Kind:           "content-end",
		ConversationID: h.conversationID,
		Role:           "assistant",
	}
	h.sendEvent(event)
}

// ResolveConfiguredDefaultCWD resolves a configured default working directory.
func ResolveConfiguredDefaultCWD(configuredCWD string) (string, error) {
	trimmed := strings.TrimSpace(configuredCWD)
	if trimmed == "" {
		return conversationservice.CurrentWorkingDirectory()
	}

	return conversationservice.NormalizeCWD(trimmed)
}

// ExpandCWDInput expands user-entered working-directory text relative to a default cwd.
func ExpandCWDInput(query, defaultCWD string) (string, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return "", nil
	}

	if strings.HasPrefix(trimmed, "~") {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return "", errors.Wrap(err, "failed to resolve home directory")
		}
		if trimmed == "~" {
			return homeDir, nil
		}
		if strings.HasPrefix(trimmed, "~/") {
			return filepath.Join(homeDir, strings.TrimPrefix(trimmed, "~/")), nil
		}
	}

	if filepath.IsAbs(trimmed) {
		return trimmed, nil
	}

	if IsNaturalDirectoryQuery(trimmed) {
		exactCandidates := []string{
			filepath.Join(defaultCWD, trimmed),
			filepath.Join(filepath.Dir(defaultCWD), trimmed),
		}

		for _, candidate := range exactCandidates {
			resolved, err := conversationservice.NormalizeCWD(candidate)
			if err == nil {
				return resolved, nil
			}
		}
	}

	return filepath.Join(defaultCWD, trimmed), nil
}

// IsNaturalDirectoryQuery reports whether query is a bare directory name.
func IsNaturalDirectoryQuery(query string) bool {
	trimmed := strings.TrimSpace(query)
	return trimmed != "" &&
		!strings.HasPrefix(trimmed, "~") &&
		!filepath.IsAbs(trimmed) &&
		!strings.ContainsRune(trimmed, os.PathSeparator)
}

// ParseDataURL parses a base64 data URL into a chat image source.
func ParseDataURL(dataURL string) (*ChatImageSource, bool) {
	if !strings.HasPrefix(dataURL, "data:") {
		return nil, false
	}

	prefix, data, found := strings.Cut(dataURL, ",")
	if !found {
		return nil, false
	}

	mediaType, hasBase64 := strings.CutPrefix(prefix, "data:")
	if !hasBase64 {
		return nil, false
	}

	mediaType = strings.TrimSuffix(mediaType, ";base64")
	if mediaType == "" || !strings.HasSuffix(prefix, ";base64") {
		return nil, false
	}

	return &ChatImageSource{Data: data, MediaType: mediaType}, true
}
