package controlplane

import (
	"context"
	"encoding/json"
	stdErrors "errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	chat "github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/jingkaihe/kodelet/pkg/telemetry"
	"github.com/jingkaihe/kodelet/pkg/tools"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type serverChatRunner struct {
	runner *chat.Executor
	server *Server
}

func (r *serverChatRunner) Run(ctx context.Context, req chat.ChatRequest, sink chat.ChatEventSink) (string, error) {
	conversationID := strings.TrimSpace(req.ConversationID)
	if r == nil || r.server == nil || r.runner == nil {
		return conversationID, errors.New("cannot start work because no runner is configured")
	}
	if r.server.extensionUI != nil && conversationID != "" {
		ctx = extensions.ContextWithExtensionUIHost(ctx, r.server.extensionUI)
		ctx = extensions.ContextWithExtensionUIScope(ctx, conversationID)
	}
	hasRunnerAffinity := false
	if r.server.runnerRegistry != nil && conversationID != "" {
		affinity, ok, err := r.server.runnerRegistry.ResolveConversationAffinity(ctx, conversationID)
		if err != nil {
			return conversationID, err
		}
		hasRunnerAffinity = ok
		if ok {
			if strings.TrimSpace(req.RunnerID) == "" {
				req.RunnerID = affinity.RunnerID
			}
			if strings.TrimSpace(req.EnvironmentProfile) == "" {
				req.EnvironmentProfile = affinity.EnvironmentProfile
			}
		}
	}
	if strings.TrimSpace(req.RunnerID) == "" && r.server.config != nil && r.server.config.EmbeddedRunner != nil {
		status := r.server.EmbeddedRunnerStatus()
		if !status.Ready {
			return conversationID, errors.New("the default runner is unavailable; check /api/status and the server logs, or select another runner")
		}
		req.RunnerID = status.RunnerID
	}
	if strings.TrimSpace(req.RunnerID) == "" {
		return conversationID, errors.New("no runner is selected; use --runner or start the server with 'kodelet serve --embedded-runner'")
	}
	if conversationID != "" && !hasRunnerAffinity {
		if r.server.conversationService == nil {
			return conversationID, errors.New("conversation service is unavailable")
		}
		_, err := r.server.conversationService.GetConversation(ctx, conversationID)
		switch {
		case err == nil:
			return conversationID, errors.New("this older conversation needs a runner before it can continue; use 'kodelet conversation move'")
		case stdErrors.Is(err, convtypes.ErrConversationNotFound):
			// A client may allocate the conversation ID before the first turn.
		default:
			return conversationID, errors.Wrap(err, "failed to inspect conversation before selecting a runner")
		}
	}
	if conversationID != "" && chatSupportsInteractiveUI(req) {
		if broker := r.server.uiInputBrokerForRun(conversationID); broker != nil {
			ctx = extensions.ContextWithUIInputBroker(ctx, broker)
		}
	}
	profileCtx := ctx
	ctx = chat.ContextWithProfileResolver(ctx, func(profile, effort string) (llmtypes.Config, error) {
		return r.server.resolveChatModelProfile(profileCtx, req, profile, effort)
	})
	resultConversationID, runErr := r.runner.Run(ctx, req, sink)
	if strings.TrimSpace(resultConversationID) == "" {
		resultConversationID = conversationID
	}
	if strings.TrimSpace(req.RunnerID) != "" {
		if err := r.server.commitRunnerAffinity(context.WithoutCancel(ctx), resultConversationID); err != nil && runErr == nil {
			runErr = err
		}
	}
	return resultConversationID, runErr
}

func (r *serverChatRunner) ResolveEnvironment(ctx context.Context, req chat.ChatRequest, conversationID string, config llmtypes.Config, _ string) (agentenv.Environment, error) {
	runnerID := strings.TrimSpace(req.RunnerID)
	if runnerID == "" {
		return nil, errors.New("runner id is required")
	}
	if r == nil || r.server == nil || r.server.runnerRegistry == nil {
		return nil, errors.New("runner registry is unavailable")
	}
	runner, ok := r.server.runnerRegistry.Runner(runnerID)
	if !ok {
		return nil, errors.New("runner not found")
	}
	if runner.Status == runnerregistry.RunnerStatusIncompatible {
		if runner.CompatibilityError != "" {
			return nil, errors.New(runner.CompatibilityError)
		}
		return nil, errors.New("runner is incompatible with this server")
	}
	if !runner.Connected {
		return nil, errors.New("runner is offline")
	}
	attachmentOption, err := r.server.sessionExtensionEnvironmentOption(ctx, req, conversationID, runnerID)
	if err != nil {
		return nil, err
	}
	var profileOption agentenv.RemoteEnvironmentOption
	if config.ExtensionProfile {
		// Registered profiles are not in the embedded runner's configured-profile
		// table. Keep their identity and explicit preferences in the run request.
		profileOption = agentenv.WithRemoteModelProfile("")
	} else if r.server.missingEmbeddedModelProfile(runnerID, config.Profile) {
		if r.server.conversationService == nil {
			return nil, errors.New("conversation service is unavailable")
		}
		record, err := r.server.conversationService.GetConversation(ctx, conversationID)
		if err != nil && !errors.Is(err, convtypes.ErrConversationNotFound) {
			return nil, errors.Wrap(err, "failed to load the conversation after its model profile was removed")
		}
		if err == nil {
			snapshot, hasSnapshot, err := conversations.ConfigSnapshotFromMetadata(record.Metadata)
			if err != nil {
				return nil, errors.Wrap(err, "failed to load the conversation's saved settings")
			}
			if hasSnapshot && strings.TrimSpace(snapshot.Profile) == strings.TrimSpace(config.Profile) {
				profileOption = agentenv.WithRemoteModelProfile("")
			}
		}
	}
	capabilities := protocol.ClientCapabilities{}
	if req.ClientCapabilities != nil {
		capabilities.InteractiveUI = req.ClientCapabilities.InteractiveUI
		capabilities.PersistentWidgets = req.ClientCapabilities.PersistentWidgets
		capabilities.PersistentSurfaces = req.ClientCapabilities.PersistentSurfaces
	}
	if broker := r.server.uiInputBrokerForRun(conversationID); broker != nil {
		broker.mu.Lock()
		capabilities.InteractiveUI, capabilities.PersistentSurfaces = false, false
		if broker.owner != nil && broker.owner.ctx.Err() == nil {
			caps := nativeCapabilities(broker.owner.ctx)
			capabilities.InteractiveUI, capabilities.PersistentSurfaces = true, caps.PersistentSurfaces
		}
		broker.mu.Unlock()
	}
	var controller agentenv.RemoteController = r.server.runnerRegistry
	admitted := ctx.Value(turnConversationIDKey{}) == conversationID
	if admitted {
		controller = admittedTurnController{Registry: r.server.runnerRegistry}
	}
	controller = profileRegisteringController{
		RemoteController: controller,
		server:           r.server,
		profile:          config.Profile,
	}
	artifacts := artifactController{
		RemoteController: controller,
		server:           r.server,
		conversationID:   conversationID,
		config:           config,
	}
	controller = artifacts
	projectID, panels, err := r.server.projectAccess(ctx, req, conversationID, runner)
	if err != nil {
		return nil, err
	}
	principal, authenticated := principalFromContext(ctx)
	controller = browserPolicyController{
		RemoteController: controller,
		allowed: r.server.config != nil && r.server.config.BrowserEnabled &&
			authenticated && principal.HasRole(RoleTerminal) && runner.WorkspaceBrowser,
	}
	remote := agentenv.NewRemoteEnvironment(
		controller,
		runnerID,
		profileOption,
		attachmentOption,
		agentenv.WithRemoteProject(panels),
		agentenv.WithRemoteClientCapabilities(capabilities),
		agentenv.WithRemoteRunIDGenerator(func() (string, error) {
			if id, ok := ctx.Value(turnRunIDKey{}).(string); ok && admitted {
				return id, nil
			}
			return convtypes.GenerateID(), nil
		}),
	)
	var projectTools []tooltypes.Tool
	if projectID != "" {
		projectTools = tools.ProjectDataTools()
	}
	return agentenv.NewControlPlaneEnvironment(remote, agentenv.ControlPlaneOptions{
		Tools:            projectTools,
		Extensions:       r.server.daemonExtensions.Tools,
		ReloadExtensions: r.server.daemonExtensions.Reload,
		FinishResult:     artifacts.finishResult,
		Services: func(ctx context.Context, toolName string) context.Context {
			ctx = extensions.ContextWithRunnerID(ctx, runnerID)
			return r.server.contextWithProjectTool(ctx, toolName, conversationID, projectID)
		},
	}), nil
}

// Browser policy is resolved by the server, not by the runner's advertised
// capability or an extension's agent.init tool-list patch. The underlying
// registry retains the runner's original manifest and digest.
type browserPolicyController struct {
	agentenv.RemoteController
	allowed bool
}

func (c browserPolicyController) OpenRun(ctx context.Context, runnerID string, params protocol.RunOpenParams) (runnerpayload.Manifest, error) {
	params.BrowserEnabled = c.allowed
	manifest, err := c.RemoteController.OpenRun(ctx, runnerID, params)
	if err != nil {
		return manifest, err
	}
	return c.filterManifest(manifest)
}

func (c browserPolicyController) ReloadRun(ctx context.Context, params protocol.RunReloadParams) (runnerpayload.RunReloadResult, error) {
	result, err := c.RemoteController.ReloadRun(ctx, params)
	if err != nil || result.Refusal != "" {
		return result, err
	}
	result.Manifest, err = c.filterManifest(result.Manifest)
	return result, err
}

func (c browserPolicyController) filterManifest(manifest runnerpayload.Manifest) (runnerpayload.Manifest, error) {
	if c.allowed {
		return manifest, nil
	}
	manifest.Tools = slices.DeleteFunc(slices.Clone(manifest.Tools), func(tool runnerpayload.ToolDefinition) bool {
		return tool.Name == "browser"
	})
	var err error
	manifest.Digest, err = runnerpayload.ComputeManifestDigest(manifest)
	return manifest, err
}

func (c browserPolicyController) ExecuteTool(ctx context.Context, params runnerpayload.ToolExecuteParams, updates func(runnerpayload.ToolUpdateParams)) (runnerpayload.ToolExecuteResult, error) {
	if params.Name == "browser" && !c.allowed {
		return runnerpayload.ToolExecuteResult{}, errors.New("browser access is disabled by server policy or requires terminal access")
	}
	return c.RemoteController.ExecuteTool(ctx, params, updates)
}

func (s *Server) commitRunnerAffinity(ctx context.Context, conversationID string) error {
	if s == nil || s.runnerRegistry == nil || s.conversationService == nil || strings.TrimSpace(conversationID) == "" {
		return nil
	}
	if _, err := s.conversationService.GetConversation(ctx, conversationID); err != nil {
		if stdErrors.Is(err, convtypes.ErrConversationNotFound) {
			s.runnerRegistry.ReleasePendingConversationAffinity(conversationID)
		}
		return err
	}
	return s.runnerRegistry.CommitConversationAffinity(ctx, conversationID)
}

func chatSupportsInteractiveUI(req chat.ChatRequest) bool {
	return req.ClientCapabilities != nil && req.ClientCapabilities.InteractiveUI
}

func (r *serverChatRunner) Close() error {
	if r == nil || r.runner == nil {
		return nil
	}
	return r.runner.Close()
}

func (r *serverChatRunner) CloseConversation(conversationID string) error {
	if r == nil || r.runner == nil {
		return nil
	}
	return r.runner.CloseConversation(conversationID)
}

type ndjsonEventSink struct {
	w       http.ResponseWriter
	flusher http.Flusher
	mu      sync.Mutex
	closed  bool
}

type subscriberEventSink struct {
	ch           chan chat.ChatEvent
	ctx          context.Context
	ownerID      string
	clientID     string
	capabilities chat.ChatClientCapabilities
	// accept, when set, filters events before they are buffered, so dropped
	// transcript detail cannot fill a background subscriber's buffer.
	accept     func(chat.ChatEvent) bool
	overflowed atomic.Bool
	mu         sync.RWMutex
	closed     bool
}

func newNDJSONEventSink(w http.ResponseWriter) (*ndjsonEventSink, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming is not supported by this response writer")
	}

	return &ndjsonEventSink{
		w:       w,
		flusher: flusher,
	}, nil
}

func (s *ndjsonEventSink) Send(event chat.ChatEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return io.ErrClosedPipe
	}
	// A slow or vanished UI must not indefinitely hold the provider or UI broker.
	controller := http.NewResponseController(s.w)
	_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()

	payload, err := json.Marshal(event)
	if err != nil {
		return errors.Wrap(err, "failed to marshal chat event")
	}

	if _, err := s.w.Write(append(payload, '\n')); err != nil {
		return errors.Wrap(err, "failed to write chat event")
	}
	s.flusher.Flush()
	return nil
}

func (s *ndjsonEventSink) KeepAlive() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return io.ErrClosedPipe
	}
	controller := http.NewResponseController(s.w)
	_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()
	if _, err := s.w.Write([]byte("\n")); err != nil {
		return errors.Wrap(err, "failed to write chat stream keepalive")
	}
	s.flusher.Flush()
	return nil
}

// Close drains in-flight writes and fences late UI cleanup before the HTTP handler returns.
func (s *ndjsonEventSink) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
}

func newSubscriberEventSink() *subscriberEventSink {
	return newSizedSubscriberEventSink(128)
}

func newSizedSubscriberEventSink(size int) *subscriberEventSink {
	return &subscriberEventSink{ch: make(chan chat.ChatEvent, size)}
}

func (s *subscriberEventSink) Send(event chat.ChatEvent) error {
	if s.accept != nil && !s.accept(event) {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return errors.New("subscriber is closed")
	}
	select {
	case s.ch <- event:
		return nil
	default:
		s.overflowed.Store(true)
		return errors.New("subscriber buffer full")
	}
}

func (s *subscriberEventSink) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	requestCtx := r.Context()
	span := trace.SpanFromContext(requestCtx)

	var req chat.ChatRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		s.writeErrorResponse(w, http.StatusBadRequest, "invalid chat request", err)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		s.writeErrorResponse(w, http.StatusBadRequest, "chat request must contain one JSON object", err)
		return
	}
	clientID := strings.TrimSpace(r.Header.Get(chat.ClientIDHeader))
	attachment, err := s.sessionExtensionsForRequest(r, req)
	if err != nil {
		s.writeErrorResponse(w, http.StatusForbidden, err.Error(), nil)
		return
	}
	if chatSupportsInteractiveUI(req) && !validUIClientID(clientID) {
		s.writeErrorResponse(w, http.StatusBadRequest, "interactive requests require a valid X-Kodelet-Client-ID header; upgrade the client", nil)
		return
	}

	message, imageInputs, err := chat.NormalizeRequest(req)
	if err != nil {
		s.writeErrorResponse(w, http.StatusBadRequest, "invalid chat request", err)
		return
	}

	if message == "" && len(imageInputs) == 0 {
		s.writeErrorResponse(w, http.StatusBadRequest, "message cannot be empty", nil)
		return
	}

	// A Web UI page that names its event socket receives the run's events
	// there, so this request returns once the turn starts.
	binding, err := s.reserveChatEventSubmission(r, clientID)
	if err != nil {
		s.writeChatEventBindingError(w, err)
		return
	}
	var sink *ndjsonEventSink
	if binding != nil {
		defer binding.release()
	} else {
		sink, err = newNDJSONEventSink(w)
		if err != nil {
			s.writeErrorResponse(w, http.StatusInternalServerError, "failed to initialize chat stream", err)
			return
		}
		defer sink.Close()

		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
	}

	conversationID := strings.TrimSpace(req.ConversationID)
	if conversationID == "" {
		conversationID = convtypes.GenerateID()
		req.ConversationID = conversationID
	}
	req.TurnID = strings.TrimSpace(req.TurnID)
	if req.TurnID == "" {
		req.TurnID = convtypes.GenerateID()
	}
	if !validReceiptID(conversationID) || !validReceiptID(req.TurnID) {
		s.writeErrorResponse(w, http.StatusBadRequest, "invalid conversation or turn ID", nil)
		return
	}
	req.ConversationID = conversationID
	span.SetAttributes(
		attribute.String("gen_ai.conversation.id", conversationID),
		attribute.String("kodelet.turn.id", req.TurnID),
	)
	if err := conversations.ValidateParentConversation(requestCtx, s.conversationService, conversationID, req.ParentConversationID); err != nil {
		s.writeErrorResponse(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if req.Session != nil {
		if _, err := conversations.ResolveConversationSession(requestCtx, s.conversationService, conversationID, req.Session); err != nil {
			s.writeErrorResponse(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
	}
	projectID, projectDefaults, err := s.newConversationProject(requestCtx, req)
	if err != nil {
		s.writeProjectError(w, err)
		return
	}
	var receipt chat.TurnReceipt
	if s.turns != nil {
		var admitted bool
		receipt, admitted, err = s.turns.admitToProject(requestCtx, req, projectID)
		if err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, errTurnConflict) || errors.Is(err, errConversationBusy) {
				code = http.StatusConflict
			} else if errors.Is(err, projects.ErrNotFound) {
				code = http.StatusNotFound
			}
			s.writeErrorResponse(w, code, err.Error(), nil)
			return
		}
		if receipt.RunID != "" {
			span.SetAttributes(attribute.String("kodelet.run.id", receipt.RunID))
		}
		if !admitted {
			if binding != nil {
				s.replyChatSubmission(w, req, &receipt)
				return
			}
			s.replyTurnReceipt(w, sink, receipt)
			return
		}
		w.Header().Set("X-Kodelet-Conversation-ID", conversationID)
		w.Header().Set("X-Kodelet-Turn-ID", req.TurnID)
	}
	// Admission identifies the turn by what the client sent, so a retry still
	// matches after the project's defaults change.
	projectDefaults.FillDefaults(&req.RunnerID, &req.CWD, &req.Profile, &req.EnvironmentProfile)
	if binding != nil {
		s.runChatForEventSubscription(w, r, req, clientID, attachment, receipt, binding)
		return
	}

	if replay, err := s.runAdmittedChat(requestCtx, req, sink, clientID, attachment, receipt); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, errConversationBusy) {
			code = http.StatusConflict
		}
		s.writeErrorResponse(w, code, err.Error(), nil)
	} else if replay != nil {
		s.replyTurnReceipt(w, sink, *replay)
	}
}

// chatRunObserver describes the client that submitted a server-owned run.
type chatRunObserver struct {
	// sink receives every event of the run. Nil discards them, for submitters
	// that already follow the conversation as a broadcast subscriber.
	sink chat.ChatEventSink
	// ownerCtx bounds interactive UI ownership; it defaults to the request context.
	ownerCtx context.Context
	// ownerSink receives owner-only UI such as prompts; it defaults to sink.
	ownerSink chat.ChatEventSink
	// started is called once the turn is registered and started, before any of
	// its events are sent.
	started func()
}

// runAdmittedChat is shared by typed chat and live voice. Execution belongs to
// the server; losing either observer must not cancel accepted coding work.
// A nil receipt means execution streamed normally, rather than receipt replay.
func (s *Server) runAdmittedChat(requestCtx context.Context, req chat.ChatRequest, sink chat.ChatEventSink, clientID string, attachment *sessionExtensionAttachment, receipt chat.TurnReceipt) (*chat.TurnReceipt, error) {
	return s.runObservedChat(requestCtx, req, chatRunObserver{sink: sink}, clientID, attachment, receipt)
}

// runObservedChat runs an admitted turn for the observer that submitted it.
//
//nolint:nilnil // Both nil signals normal streamed completion, not missing data.
func (s *Server) runObservedChat(requestCtx context.Context, req chat.ChatRequest, observer chatRunObserver, clientID string, attachment *sessionExtensionAttachment, receipt chat.TurnReceipt) (*chat.TurnReceipt, error) {
	sink := observer.sink
	if sink == nil {
		sink = discardChatEventSink{}
	}
	ownerSink := observer.ownerSink
	if ownerSink == nil {
		ownerSink = sink
	}
	ownerCtx := observer.ownerCtx
	if ownerCtx == nil {
		ownerCtx = requestCtx
	}
	conversationID := req.ConversationID
	registeredConversationID := conversationID
	span := trace.SpanFromContext(requestCtx)
	message, imageInputs, err := chat.NormalizeRequest(req)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(s.chatExecutionContext(requestCtx))
	if attachment != nil {
		ctx = context.WithValue(ctx, sessionExtensionContextKey{}, attachment)
		stop := context.AfterFunc(attachment.ctx, cancel)
		defer stop()
	}
	if receipt.RunID != "" {
		ctx = context.WithValue(ctx, turnRunIDKey{}, receipt.RunID)
		ctx = context.WithValue(ctx, turnConversationIDKey{}, conversationID)
	}
	run := newActiveChatRun(cancel)
	run.turnID = strings.TrimSpace(req.TurnID)
	run.eventSink = sink
	run.uiInput = newWebUIInputBroker(conversationID, ownerSink)
	if chatSupportsInteractiveUI(req) {
		detach := run.uiInput.setOwner(withNativeCapabilities(ownerCtx, req.ClientCapabilities), clientID, ownerSink)
		defer detach()
	}
	defer run.uiInput.close()
	if !s.registerActiveChat(conversationID, run) {
		if s.turns != nil {
			if err := s.turns.finish(context.WithoutCancel(requestCtx), conversationID, req.TurnID, "failed", nil, errConversationBusy); err != nil {
				cancel()
				return nil, errors.Wrap(err, "failed to save the rejected turn's status")
			}
			if receipt, err := s.turns.get(requestCtx, conversationID, req.TurnID); err == nil && receipt.Status == "cancelled" {
				cancel()
				return &receipt, nil
			}
		}
		cancel()
		return nil, errConversationBusy
	}
	defer s.unregisterActiveChat(registeredConversationID, run)
	defer cancel()
	if s.turns != nil {
		started, startErr := s.turns.start(ctx, conversationID, req.TurnID)
		if startErr != nil {
			if err := s.turns.finish(context.WithoutCancel(ctx), conversationID, req.TurnID, "failed", nil, startErr); err != nil {
				startErr = err
			}
			return nil, errors.Wrap(startErr, "failed to save and start the turn")
		}
		if !started {
			receipt, err := s.turns.get(requestCtx, conversationID, req.TurnID)
			if err != nil {
				return nil, errors.Wrap(err, "failed to update the turn status")
			}
			return &receipt, nil
		}
	}
	if observer.started != nil {
		observer.started()
	}

	broadcastingSink := &broadcastingEventSink{
		primary: sink,
		broadcast: func(id string, event chat.ChatEvent) {
			s.broadcastRealtimeProgress(id, req.TurnID, event)
			s.broadcastChatEvent(id, event)
		},
		conversationID: conversationID,
	}

	s.broadcastChatEvent(conversationID, chat.ChatEvent{
		Kind:           "conversation",
		ConversationID: conversationID,
		TurnID:         req.TurnID,
		Role:           "assistant",
	})
	var userContent any = message
	if contentBlocks := chat.ContentBlocksForUserInput(message, imageInputs); len(contentBlocks) > 0 {
		userContent = contentBlocks
	}
	s.broadcastChatEvent(conversationID, chat.ChatEvent{
		Kind:           "user-message",
		DelegatedUser:  req.UserMessageSource != "",
		SourceID:       req.UserMessageSource,
		ConversationID: conversationID,
		Role:           "user",
		Content:        userContent,
	})

	recordingSink := &turnEventSink{ChatEventSink: broadcastingSink}
	conversationID, runErr := s.chatRunner.Run(ctx, req, recordingSink)
	runErr = s.finishTurn(ctx, registeredConversationID, req.TurnID, recordingSink, runErr)
	if strings.TrimSpace(conversationID) == "" {
		conversationID = registeredConversationID
	}
	if runErr != nil {
		// A streamed failure can still have HTTP 200. Do not attach the
		// error message: provider/tool errors may contain user content.
		spanErr := runErr
		if errors.Is(runErr, io.ErrClosedPipe) {
			spanErr = context.Canceled
		}
		telemetry.SetSpanError(span, telemetry.ErrorType(spanErr, "chat_run_error"))
		if stdErrors.Is(runErr, io.ErrClosedPipe) || stdErrors.Is(runErr, context.Canceled) {
			s.unregisterActiveChat(registeredConversationID, run)
			completionEvent := chat.ChatEvent{
				Kind:           "done",
				ConversationID: conversationID,
				TurnID:         req.TurnID,
				Role:           "assistant",
				Cancelled:      true,
			}
			s.broadcastChatEvent(conversationID, completionEvent)
			_ = sink.Send(completionEvent)
			logger.G(requestCtx).WithError(runErr).Debug("chat run interrupted")
			return nil, nil
		}

		logger.G(ctx).WithError(runErr).Error("chat request failed")
		s.unregisterActiveChat(registeredConversationID, run)
		failureEvent := chat.ChatEvent{
			Kind:           "error",
			ConversationID: conversationID,
			TurnID:         req.TurnID,
			Role:           "assistant",
			Error:          runErr.Error(),
			ErrorCode:      turnErrorCode(runErr),
		}
		s.broadcastChatEvent(conversationID, failureEvent)
		_ = sink.Send(failureEvent)
		return nil, nil
	}

	s.unregisterActiveChat(registeredConversationID, run)
	completionEvent := chat.ChatEvent{
		Kind:           "done",
		ConversationID: conversationID,
		TurnID:         req.TurnID,
		Role:           "assistant",
	}
	s.broadcastChatEvent(conversationID, completionEvent)
	_ = sink.Send(completionEvent)
	return nil, nil
}

// discardChatEventSink drops events that a submitter receives in another way.
type discardChatEventSink struct{}

func (discardChatEventSink) Send(chat.ChatEvent) error {
	return nil
}

type broadcastingEventSink struct {
	mu             sync.Mutex
	primary        chat.ChatEventSink
	broadcast      func(string, chat.ChatEvent)
	conversationID string
}

func (s *broadcastingEventSink) Send(event chat.ChatEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// The initiating HTTP stream is only one observer of a server-owned run.
	// Detach it after a write failure without interrupting execution or fanout.
	if s.primary != nil {
		if err := s.primary.Send(event); err != nil {
			s.primary = nil
		}
	}

	if s.broadcast != nil {
		s.broadcast(s.conversationID, event)
	}
	return nil
}
