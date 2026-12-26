package registry

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
)

// UIRequestRouter handles runner-originated extension UI requests in the control plane.
type UIRequestRouter interface {
	HandleRunnerUIRequest(ctx context.Context, identity UIRequestIdentity, method string, params json.RawMessage) (any, *protocol.RPCError)
}

// UIRequestIdentity fences runner-originated UI requests to one registered connection generation.
type UIRequestIdentity struct {
	RunnerID     string
	ConnectionID string
	Generation   int64
}

// Session binds one WebSocket peer to a generation-fenced runner registration.
type Session struct {
	registry     *Registry
	ui           UIRequestRouter
	principal    RegistrationPrincipal
	mu           sync.RWMutex
	peer         Link
	runnerID     string
	connectionID string
	generation   int64
	registered   bool
}

// NewSession creates a connection handler. Attach must be called before the peer starts.
func NewSession(registry *Registry, ui UIRequestRouter) *Session {
	return &Session{registry: registry, ui: ui, principal: RegistrationPrincipal{Mode: RegistrationAuthLegacy}}
}

// NewAuthenticatedSession creates a connection handler bound to an upgrade-authenticated runner principal.
func NewAuthenticatedSession(registry *Registry, ui UIRequestRouter, principal RegistrationPrincipal) *Session {
	return &Session{registry: registry, ui: ui, principal: principal}
}

// Attach binds the symmetric peer used for registration and reverse calls.
func (s *Session) Attach(peer Link) {
	s.mu.Lock()
	s.peer = peer
	s.mu.Unlock()
}

// HandleRequest implements protocol.RequestHandler.
func (s *Session) HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, *protocol.RPCError) {
	if method == protocol.MethodRunnerRegister {
		return s.handleRegister(params)
	}
	runnerID, connectionID, generation, registered := s.connectionIdentity()
	if !registered {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidRequest, Message: "runner.register must be the first request"}
	}
	if method == protocol.MethodSessionExtensionFrame {
		if router, ok := s.ui.(interface {
			HandleRunnerExtensionFrame(context.Context, UIRequestIdentity, json.RawMessage) (any, *protocol.RPCError)
		}); ok {
			return router.HandleRunnerExtensionFrame(ctx, UIRequestIdentity{
				RunnerID: runnerID, ConnectionID: connectionID, Generation: generation,
			}, params)
		}
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeUnavailable, Message: "session extension routing is unavailable"}
	}
	if method == protocol.MethodRunCheckpoint {
		value, err := decodeParams[protocol.RunCheckpointParams](params)
		if err != nil {
			return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: err.Error()}
		}
		return s.registry.checkpointRun(ctx, runnerID, connectionID, generation, value)
	}
	if method == runnerpayload.MethodModelHelperExecute {
		value, err := decodeParams[runnerpayload.ModelHelperParams](params)
		if err != nil {
			return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: err.Error()}
		}
		return s.registry.executeModelHelper(ctx, runnerID, connectionID, generation, value)
	}
	if method == protocol.MethodToolChildBegin || method == protocol.MethodToolChildEnd {
		value, err := decodeParams[runnerpayload.ToolChildParams](params)
		if err != nil {
			return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: err.Error()}
		}
		return s.registry.codeChild(ctx, UIRequestIdentity{RunnerID: runnerID, ConnectionID: connectionID, Generation: generation}, value, method == protocol.MethodToolChildBegin)
	}
	if method == protocol.MethodConversationFork {
		value, err := decodeParams[runnerpayload.ConversationForkParams](params)
		if err != nil {
			return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: err.Error()}
		}
		result, err := s.registry.forkToolConversation(ctx, runnerID, connectionID, generation, value)
		if err != nil {
			code := protocol.ErrorCodeInternal
			if errors.Is(err, llmtypes.ErrConversationForkUnavailable) {
				code = protocol.ErrorCodeUnavailable
			}
			return nil, &protocol.RPCError{Code: code, Message: err.Error()}
		}
		return result, nil
	}
	if method == runnerpayload.MethodProjectCall {
		if router, ok := s.ui.(interface {
			HandleRunnerProjectRequest(context.Context, UIRequestIdentity, json.RawMessage) (any, *protocol.RPCError)
		}); ok {
			return router.HandleRunnerProjectRequest(ctx, UIRequestIdentity{
				RunnerID: runnerID, ConnectionID: connectionID, Generation: generation,
			}, params)
		}
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeUnavailable, Message: "projects are unavailable"}
	}
	if method == runnerpayload.MethodArtifactUpload || method == runnerpayload.MethodArtifactResolve {
		if router, ok := s.ui.(interface {
			HandleRunnerArtifactRequest(context.Context, UIRequestIdentity, string, json.RawMessage) (any, *protocol.RPCError)
		}); ok {
			return router.HandleRunnerArtifactRequest(ctx, UIRequestIdentity{
				RunnerID:     runnerID,
				ConnectionID: connectionID,
				Generation:   generation,
			}, method, params)
		}
		return nil, &protocol.RPCError{
			Code:    protocol.ErrorCodeUnavailable,
			Message: "artifact storage is unavailable",
		}
	}
	if isUIRequest(method) {
		if s.ui == nil {
			return nil, &protocol.RPCError{Code: protocol.ErrorCodeUnavailable, Message: "runner UI routing is unavailable"}
		}
		return s.ui.HandleRunnerUIRequest(ctx, UIRequestIdentity{
			RunnerID:     runnerID,
			ConnectionID: connectionID,
			Generation:   generation,
		}, method, params)
	}
	return nil, &protocol.RPCError{Code: protocol.ErrorCodeMethodNotFound, Message: "runner request method not found"}
}

// HandleNotification implements protocol.NotificationHandler.
func (s *Session) HandleNotification(ctx context.Context, method string, params json.RawMessage) {
	runnerID, connectionID, generation, registered := s.connectionIdentity()
	if !registered || s.registry == nil {
		return
	}
	switch method {
	case protocol.MethodRunnerHeartbeat:
		value, err := decodeParams[protocol.HeartbeatParams](params)
		if err == nil {
			err = s.registry.Heartbeat(runnerID, connectionID, generation, value)
		}
		if err != nil {
			logger.G(ctx).
				WithField("runner_id", runnerID).
				WithField("generation", generation).
				WithError(err).
				Warn("failed to apply runner heartbeat")
		}
	case protocol.MethodRunnerManifestChanged:
		if value, err := decodeParams[protocol.ManifestChangedParams](params); err == nil {
			_ = s.registry.ManifestChanged(runnerID, connectionID, generation, value)
		}
	case protocol.MethodRunnerGoodbye:
		s.Detach(nil)
	case protocol.MethodRunEnvironmentError:
		if value, err := decodeParams[protocol.EnvironmentErrorParams](params); err == nil {
			_ = s.registry.EnvironmentError(runnerID, connectionID, generation, value)
		}
	case protocol.MethodToolUpdate:
		if value, err := decodeParams[runnerpayload.ToolUpdateParams](params); err == nil {
			_ = s.registry.DeliverToolUpdate(runnerID, connectionID, generation, value)
		}
	}
}

// Detach removes this session only when it remains the current runner generation.
func (s *Session) Detach(cause error) {
	runnerID, connectionID, generation, registered := s.connectionIdentity()
	if registered && s.registry != nil {
		s.registry.Detach(runnerID, connectionID, generation, cause)
		if ui, ok := s.ui.(interface{ RunnerUIDetached(UIRequestIdentity) }); ok {
			ui.RunnerUIDetached(UIRequestIdentity{RunnerID: runnerID, ConnectionID: connectionID, Generation: generation})
		}
		if router, ok := s.ui.(interface{ RunnerExtensionsDetached(UIRequestIdentity) }); ok {
			router.RunnerExtensionsDetached(UIRequestIdentity{RunnerID: runnerID, ConnectionID: connectionID, Generation: generation})
		}
	}
}

func (s *Session) handleRegister(params json.RawMessage) (any, *protocol.RPCError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.registered {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidRequest, Message: "runner is already registered on this connection"}
	}
	if s.registry == nil || s.peer == nil {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeInternal, Message: "runner session is not initialized"}
	}
	value, err := decodeParams[protocol.RegisterParams](params)
	if err != nil {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: err.Error()}
	}
	result, err := s.registry.RegisterAuthenticated(value, s.peer, s.principal)
	if err != nil {
		return nil, rpcErrorFor(err)
	}
	s.runnerID = result.RunnerID
	s.connectionID = result.ConnectionID
	s.generation = result.Generation
	s.registered = true
	return result, nil
}

func (s *Session) connectionIdentity() (string, string, int64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runnerID, s.connectionID, s.generation, s.registered
}

func isUIRequest(method string) bool {
	switch strings.TrimSpace(method) {
	case protocol.MethodUIInput,
		protocol.MethodUIConfirm,
		protocol.MethodUISelect,
		protocol.MethodUINotify,
		protocol.MethodUIWidgetSet,
		protocol.MethodUIWidgetFrame,
		protocol.MethodUIWidgetRemove,
		protocol.MethodUITranscriptAppend,
		protocol.MethodUISurfaceOpen,
		protocol.MethodUISurfaceFrame,
		protocol.MethodUISurfaceClose,
		protocol.MethodUIExtensionCleanup:
		return true
	default:
		return false
	}
}

func rpcErrorFor(err error) *protocol.RPCError {
	if err == nil {
		return nil
	}
	message := err.Error()
	code := protocol.ErrorCodeInvalidParams
	switch {
	case errors.Is(err, ErrRunnerNotFound):
		code = protocol.ErrorCodeStale
	case strings.Contains(message, "busy"), strings.Contains(message, "active run"):
		code = protocol.ErrorCodeBusy
	case strings.Contains(message, "stale"), strings.Contains(message, "generation"):
		code = protocol.ErrorCodeStale
	case strings.Contains(message, "another") || strings.Contains(message, "already"):
		code = protocol.ErrorCodeConflict
	}
	rpcErr := &protocol.RPCError{Code: code, Message: message}
	if errors.Is(err, ErrRunnerNotFound) {
		rpcErr.Data = protocol.RPCErrorData{Reason: protocol.ErrorReasonRunnerNotFound}
	}
	return rpcErr
}
