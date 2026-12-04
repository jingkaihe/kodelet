// Package acp implements the Agent Client Protocol (ACP) server for kodelet.
// ACP enables kodelet to be embedded in ACP-compatible clients like Zed or
// JetBrains IDEs using JSON-RPC 2.0 over stdio.
package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jingkaihe/kodelet/pkg/acp/acptypes"
	"github.com/jingkaihe/kodelet/pkg/acp/bridge"
	"github.com/jingkaihe/kodelet/pkg/acp/session"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/fragments"
	"github.com/jingkaihe/kodelet/pkg/llm"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	"github.com/jingkaihe/kodelet/pkg/steer"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jingkaihe/kodelet/pkg/version"
	pkgerrors "github.com/pkg/errors"
)

// Server implements the ACP agent server.
// The server handles JSON-RPC 2.0 messages concurrently - responses may arrive
// out-of-order relative to requests (which is allowed by JSON-RPC spec).
type Server struct {
	input  io.Reader
	output io.Writer

	// outputMu protects concurrent writes to output
	outputMu sync.Mutex

	// initialized is set after successful initialize handshake
	initialized atomic.Bool

	// clientCapsMu protects clientCaps
	clientCapsMu sync.RWMutex
	clientCaps   *acptypes.ClientCapabilities

	sessionManager    *session.Manager
	remoteSessions    *remoteSessionManager
	sessionStorage    session.SessionStorage
	database          *db.DB // local sessions only; owned by the caller
	steer             *steer.Store
	config            *ServerConfig
	fragmentProcessor *fragments.Processor

	ctx         context.Context
	cancel      context.CancelFunc
	clientCtx   context.Context
	closeClient context.CancelFunc

	// wg tracks in-flight request handlers for graceful shutdown
	wg           sync.WaitGroup
	shutdownOnce sync.Once

	pendingRequests map[string]chan clientRPCResponse
	pendingMu       sync.Mutex
	nextRequestID   int64

	// activePrompts tracks in-flight prompt requests for async processing.
	// Only one prompt can be active per session at a time.
	activePrompts   map[acptypes.SessionID]*activePrompt
	activePromptsMu sync.Mutex
}

type clientRPCResponse struct {
	result json.RawMessage
	err    *acptypes.RPCError
}

type activePrompt struct {
	steerMu       sync.Mutex
	steerWG       sync.WaitGroup
	steerable     bool
	ctx           context.Context
	cancel        context.CancelFunc
	turnID        string
	remoteClient  RemoteChatClient
	remoteStarted bool
	cancelling    bool
	stopping      bool
	stopDone      chan struct{}
	stopErr       error
	detached      bool
}

var errNoRunningTurn = errors.New("session does not have a running turn")

// ServerConfig holds configuration for the ACP server
type ServerConfig struct {
	Provider            string
	Model               string
	MaxTokens           int
	NoSkills            bool
	NoExtensions        bool
	EnableFSSearchTools bool
	MaxTurns            int
	CompactRatio        float64
}

// Option configures the server
type Option func(*Server)

// WithInput sets the input reader
func WithInput(r io.Reader) Option {
	return func(s *Server) { s.input = r }
}

// WithOutput sets the output writer
func WithOutput(w io.Writer) Option {
	return func(s *Server) { s.output = w }
}

// WithConfig sets the server configuration
func WithConfig(config *ServerConfig) Option {
	return func(s *Server) { s.config = config }
}

// WithContext sets the server context
func WithContext(ctx context.Context) Option {
	return func(s *Server) {
		s.ctx, s.cancel = context.WithCancel(ctx)
	}
}

// WithRemoteSessions configures ACP to use a control-plane-owned agentic loop
// backed by a registered daemon-owned or standalone workspace runner.
func WithRemoteSessions(config RemoteSessionConfig) Option {
	return func(s *Server) {
		s.remoteSessions = newRemoteSessionManager(config)
	}
}

// WithDatabase persists local sessions, their replayable updates, and their
// steering in database, which the caller owns and closes after Shutdown.
// Without it, local sessions are not persisted. Remote sessions ignore it.
func WithDatabase(database *db.DB) Option {
	return func(s *Server) { s.database = database }
}

// NewServer creates a new ACP server
func NewServer(opts ...Option) *Server {
	ctx, cancel := context.WithCancel(context.Background())

	s := &Server{
		input:           os.Stdin,
		output:          os.Stdout,
		ctx:             ctx,
		cancel:          cancel,
		pendingRequests: make(map[string]chan clientRPCResponse),
		activePrompts:   make(map[acptypes.SessionID]*activePrompt),
		config:          &ServerConfig{},
	}

	for _, opt := range opts {
		opt(s)
	}
	s.clientCtx, s.closeClient = context.WithCancel(s.ctx)
	if s.remoteSessions != nil {
		s.remoteSessions.attachExtensions = s.attachSessionExtensions
	}

	if s.remoteSessions == nil {
		var storage llm.Storage
		if s.database != nil {
			s.steer = steer.NewStore(s.database)
			storage = llm.Storage{Conversations: conversations.NewConversationStore(s.database), Steering: s.steer}
			s.sessionStorage = session.NewStorage(s.database)
		}
		s.sessionManager = session.NewManager(session.ManagerConfig{
			Provider:            s.config.Provider,
			Model:               s.config.Model,
			MaxTokens:           s.config.MaxTokens,
			NoSkills:            s.config.NoSkills,
			NoExtensions:        s.config.NoExtensions,
			EnableFSSearchTools: s.config.EnableFSSearchTools,
			MaxTurns:            s.config.MaxTurns,
			CompactRatio:        s.config.CompactRatio,
			Storage:             storage,
		})

		fp, err := fragments.NewFragmentProcessor()
		if err != nil {
			logger.G(ctx).WithError(err).Warn("Failed to create fragment processor for slash commands")
		}
		s.fragmentProcessor = fp
	}

	return s
}

// Run starts the server event loop.
// Requests are processed concurrently, so responses may arrive out-of-order.
// The method blocks until the input stream is closed or the context is cancelled.
func (s *Server) Run() error {
	scanner := bufio.NewScanner(s.input)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)

	for scanner.Scan() {
		select {
		case <-s.ctx.Done():
			s.closeSessionExtensions()
			s.cancelActivePromptContexts()
			s.wg.Wait()
			return s.ctx.Err()
		default:
		}

		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		// Copy buffer before spawning goroutine - scanner reuses the buffer
		data := append([]byte(nil), line...)
		handler := func() error { return s.handleMessage(data) }
		if prepared, ok := s.prepareOrderedRemoteMessage(data); ok {
			handler = prepared
		}

		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			if err := handler(); err != nil {
				logger.G(s.ctx).WithError(err).Error("Failed to handle message")
			}
		}()
	}

	s.closeSessionExtensions()
	s.cancelActivePromptContexts()
	s.wg.Wait()
	return scanner.Err()
}

func (s *Server) prepareOrderedRemoteMessage(data []byte) (func() error, bool) {
	if s.remoteSessions == nil {
		return nil, false
	}
	var probe struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, false
	}
	switch probe.Method {
	case "session/prompt":
		if probe.ID == nil || string(probe.ID) == "null" {
			return nil, false
		}
		var req acptypes.Request
		if err := json.Unmarshal(data, &req); err != nil {
			return nil, false
		}
		if !s.initialized.Load() {
			return func() error {
				return s.sendError(req.ID, acptypes.ErrCodeInternalError, "Not initialized", nil)
			}, true
		}
		var params acptypes.PromptRequest
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return func() error {
				return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "Invalid params", err.Error())
			}, true
		}
		promptCtx, active, err := s.registerActivePrompt(params.SessionID)
		if err != nil {
			return func() error {
				return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
			}, true
		}
		return func() error {
			return s.handlePreparedSessionPrompt(promptCtx, active, &req, params)
		}, true
	case "session/cancel":
		if probe.ID != nil && string(probe.ID) != "null" {
			return nil, false
		}
		var notif acptypes.Notification
		if err := json.Unmarshal(data, &notif); err != nil {
			return nil, false
		}
		var params acptypes.CancelRequest
		if err := json.Unmarshal(notif.Params, &params); err != nil {
			return nil, false
		}
		prompt, shouldStop := s.prepareRemotePromptCancellation(params.SessionID)
		return func() error {
			s.finishRemotePromptCancellation(params.SessionID, prompt, shouldStop)
			return nil
		}, true
	default:
		return nil, false
	}
}

func (s *Server) handleMessage(data []byte) error {
	var probe struct {
		ID     json.RawMessage    `json:"id"`
		Method string             `json:"method"`
		Result json.RawMessage    `json:"result"`
		Error  *acptypes.RPCError `json:"error"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return s.sendError(nil, acptypes.ErrCodeParseError, "Parse error", nil)
	}

	if probe.Method == "" && (probe.Result != nil || probe.Error != nil) {
		return s.handleResponse(probe.ID, probe.Result, probe.Error)
	}

	if probe.ID == nil || string(probe.ID) == "null" {
		return s.handleNotification(probe.Method, data)
	}

	return s.handleRequest(data)
}

func (s *Server) handleRequest(data []byte) error {
	var req acptypes.Request
	if err := json.Unmarshal(data, &req); err != nil {
		return s.sendError(nil, acptypes.ErrCodeParseError, "Parse error", nil)
	}

	switch req.Method {
	case "initialize":
		return s.handleInitialize(&req)
	case "authenticate":
		return s.handleAuthenticate(&req)
	case "session/new":
		return s.handleSessionNew(&req)
	case "session/load":
		return s.handleSessionLoad(&req)
	case "session/prompt":
		return s.handleSessionPrompt(&req)
	case acptypes.SessionSteeringMethod:
		return s.handleSessionSteering(&req)
	case "session/set_mode":
		return s.handleSetMode(&req)
	case sessionExtensionFrameMethod:
		return s.handleSessionExtensionFrame(&req)
	case acptypes.ConversationStatusMethod:
		return s.handleConversationStatus(&req)
	case acptypes.ConversationStopMethod:
		return s.handleConversationStop(&req)
	case acptypes.ConversationSearchMethod:
		return s.handleConversationSearch(&req)
	case acptypes.ConversationGetMethod:
		return s.handleConversationGet(&req)
	case acptypes.ConversationQueryMethod:
		return s.handleConversationQuery(&req)
	default:
		return s.sendError(req.ID, acptypes.ErrCodeMethodNotFound, "Method not found", nil)
	}
}

func (s *Server) handleSessionSteering(req *acptypes.Request) error {
	if !s.initialized.Load() {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, "Not initialized", nil)
	}

	var params acptypes.SessionSteeringRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "Invalid params", err.Error())
	}
	params.SessionID = acptypes.SessionID(strings.TrimSpace(string(params.SessionID)))
	if params.SessionID == "" {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "session ID is required", nil)
	}
	if len(params.Prompt) == 0 {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "steering prompt is required", nil)
	}
	if params.Meta != nil && params.Meta.Steering != nil {
		idleBehavior := params.Meta.Steering.IdleBehavior
		if idleBehavior != "" && idleBehavior != acptypes.SteeringIdleBehaviorPromptRequired {
			return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "unsupported steering idle behavior", nil)
		}
	}
	message, images := bridge.ContentBlocksToMessage(params.Prompt)
	message = strings.TrimSpace(message)
	if message == "" {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "steering prompt must contain text", nil)
	}
	if len(message) > steer.MaxMessageLength {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, fmt.Sprintf("steering message must be %d characters or fewer", steer.MaxMessageLength), nil)
	}
	if err := s.requireSession(params.SessionID); err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
	}

	err := s.enqueueSessionSteering(params.SessionID, message, images)
	if errors.Is(err, errNoRunningTurn) {
		return s.sendResult(req.ID, acptypes.SessionSteeringResponse{
			Outcome: acptypes.SessionSteeringOutcomePromptRequired,
			Reason:  "noRunningTurn",
		})
	}
	if err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
	}
	return s.sendResult(req.ID, acptypes.SessionSteeringResponse{Outcome: acptypes.SessionSteeringOutcomeInjected})
}

func (s *Server) requireSession(sessionID acptypes.SessionID) error {
	if s.remoteSessions != nil {
		if !s.remoteSessions.hasSession(sessionID) {
			return errors.New("session not found")
		}
		return nil
	}
	_, err := s.sessionManager.GetSession(sessionID)
	return err
}

func (s *Server) enqueueSessionSteering(sessionID acptypes.SessionID, message string, images []string) error {
	s.activePromptsMu.Lock()
	prompt := s.activePrompts[sessionID]
	if prompt == nil || prompt.cancelling || prompt.stopping {
		s.activePromptsMu.Unlock()
		return errNoRunningTurn
	}
	s.activePromptsMu.Unlock()

	prompt.steerMu.Lock()
	if !prompt.steerable {
		prompt.steerMu.Unlock()
		return errNoRunningTurn
	}
	prompt.steerWG.Add(1)
	remoteClient := prompt.remoteClient
	promptCtx := prompt.ctx
	prompt.steerMu.Unlock()
	defer prompt.steerWG.Done()
	if promptCtx == nil {
		promptCtx = s.ctx
	}
	steerCtx, cancel := context.WithTimeout(promptCtx, 15*time.Second)
	defer cancel()
	if s.remoteSessions != nil {
		if remoteClient == nil {
			return errNoRunningTurn
		}
		_, err := remoteClient.SteerConversation(steerCtx, string(sessionID), message, images)
		return err
	}

	if s.steer == nil {
		return errors.New("steering requires a persisted session")
	}
	_, err := s.steer.Enqueue(steerCtx, string(sessionID), message, images)
	return err
}

func (s *Server) enablePromptSteering(prompt *activePrompt) {
	if prompt == nil {
		return
	}
	prompt.steerMu.Lock()
	prompt.steerable = true
	prompt.steerMu.Unlock()
}

func (s *Server) closePromptSteering(prompt *activePrompt) {
	if prompt == nil {
		return
	}
	prompt.steerMu.Lock()
	if !prompt.steerable {
		prompt.steerMu.Unlock()
		return
	}
	prompt.steerable = false
	prompt.steerMu.Unlock()
	prompt.steerWG.Wait()
	prompt.cancel()
}

func (s *Server) handleNotification(method string, data []byte) error {
	switch method {
	case "session/cancel":
		var notif acptypes.Notification
		if err := json.Unmarshal(data, &notif); err != nil {
			return err
		}
		var params acptypes.CancelRequest
		if err := json.Unmarshal(notif.Params, &params); err != nil {
			return err
		}
		if s.remoteSessions != nil {
			s.cancelRemotePrompt(params.SessionID)
			return nil
		}

		// Mark session as cancelled first (best-effort, ignore errors since
		// cancellation is idempotent and the session may not exist yet)
		_ = s.sessionManager.Cancel(params.SessionID)

		if prompt := s.markPromptCancelling(params.SessionID); prompt != nil {
			prompt.cancel()
		}

		return nil
	default:
		logger.G(s.ctx).WithField("method", method).Warn("Unknown notification")
		return nil
	}
}

func (s *Server) handleResponse(id json.RawMessage, result json.RawMessage, rpcErr *acptypes.RPCError) error {
	idStr := string(id)

	s.pendingMu.Lock()
	ch, ok := s.pendingRequests[idStr]
	if ok {
		delete(s.pendingRequests, idStr)
	}
	s.pendingMu.Unlock()

	if !ok {
		logger.G(s.ctx).WithField("id", idStr).Warn("Response for unknown request")
		return nil
	}

	ch <- clientRPCResponse{result: result, err: rpcErr}
	return nil
}

func (s *Server) handleInitialize(req *acptypes.Request) error {
	var params acptypes.InitializeRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "Invalid params", err.Error())
	}

	s.clientCapsMu.Lock()
	s.clientCaps = &params.ClientCapabilities
	s.clientCapsMu.Unlock()

	protocolVersion := acptypes.ProtocolVersion
	if params.ProtocolVersion < protocolVersion {
		protocolVersion = params.ProtocolVersion
	}

	result := acptypes.InitializeResponse{
		ProtocolVersion: protocolVersion,
		AgentCapabilities: acptypes.AgentCapabilities{
			LoadSession: true,
			PromptCapabilities: &acptypes.PromptCapabilities{
				Image:           true,
				Audio:           false,
				EmbeddedContext: true,
			},
			SessionCapabilities: &acptypes.SessionCapabilities{
				SetMode: false,
			},
		},
		AgentInfo: &acptypes.Implementation{
			Name:    "kodelet",
			Title:   "Kodelet",
			Version: version.Version,
		},
		AuthMethods: []acptypes.AuthMethod{},
		Meta: map[string]any{
			"conversationHierarchy": map[string]any{"version": 1},
			"steering": map[string]any{
				"supported": true,
			},
		},
	}
	if s.remoteSessions != nil {
		result.Meta["sessionExtensions"] = map[string]any{"version": 1}
		// SDKs require version 1 exactly, so methods added later are
		// advertised as flags: query marks _conversation/query.
		result.Meta["conversations"] = map[string]any{"version": 1, "query": true}
	}

	s.initialized.Store(true)
	return s.sendResult(req.ID, result)
}

func (s *Server) handleAuthenticate(req *acptypes.Request) error {
	return s.sendResult(req.ID, map[string]any{})
}

func (s *Server) handleSessionNew(req *acptypes.Request) error {
	if !s.initialized.Load() {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, "Not initialized", nil)
	}

	var params acptypes.NewSessionRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "Invalid params", err.Error())
	}
	if _, err := acptypes.ConversationHierarchyParent(params.Meta); err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, err.Error(), nil)
	}
	if _, err := s.requestedSessionExtensions(params.Meta); err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, err.Error(), nil)
	}
	if s.remoteSessions != nil {
		sessionID, err := s.remoteSessions.newSession(s.ctx, params)
		if err != nil {
			return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
		}
		if err := s.sendResult(req.ID, acptypes.NewSessionResponse{SessionID: sessionID}); err != nil {
			return err
		}
		return s.sendRemoteAvailableCommands(sessionID)
	}

	sess, err := s.sessionManager.NewSession(s.ctx, params)
	if err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
	}

	result := acptypes.NewSessionResponse{
		SessionID: sess.ID,
	}

	if err := s.sendResult(req.ID, result); err != nil {
		return err
	}

	return s.sendAvailableCommands(sess.ID)
}

func (s *Server) handleSessionLoad(req *acptypes.Request) error {
	if !s.initialized.Load() {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, "Not initialized", nil)
	}

	var params acptypes.LoadSessionRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "Invalid params", err.Error())
	}
	if _, present := params.Meta["conversationHierarchy"]; present {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "conversationHierarchy is only supported by session/new, not session/load", nil)
	}
	if _, err := s.requestedSessionExtensions(params.Meta); err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, err.Error(), nil)
	}
	if s.remoteSessions != nil {
		history, err := s.remoteSessions.loadSession(s.ctx, params)
		if err != nil {
			return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
		}
		if err := bridge.ReplayConversationHistory(s, params.SessionID, history.Messages); err != nil {
			return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
		}
		if err := s.sendResult(req.ID, acptypes.LoadSessionResponse{}); err != nil {
			return err
		}
		return s.sendRemoteAvailableCommands(params.SessionID)
	}

	_, err := s.sessionManager.LoadSession(s.ctx, params)
	if err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
	}

	// Replay stored session updates before sending result (per ACP spec)
	if err := s.replaySessionUpdates(params.SessionID); err != nil {
		logger.G(s.ctx).WithError(err).Warn("Failed to replay session updates")
	}

	result := acptypes.LoadSessionResponse{}
	if err := s.sendResult(req.ID, result); err != nil {
		return err
	}

	return s.sendAvailableCommands(params.SessionID)
}

// replaySessionUpdates reads stored updates from JSONL and sends them to the client
func (s *Server) replaySessionUpdates(sessionID acptypes.SessionID) error {
	if s.sessionStorage == nil {
		return nil
	}

	updates, err := s.sessionStorage.ReadUpdates(sessionID)
	if err != nil {
		return err
	}

	for _, stored := range updates {
		// Unmarshal the stored update to send as notification
		var update any
		if err := json.Unmarshal(stored.Update, &update); err != nil {
			logger.G(s.ctx).WithError(err).Warn("Failed to unmarshal stored update")
			continue
		}

		params := map[string]any{
			"sessionId": sessionID,
			"update":    update,
		}
		if err := s.sendNotification("session/update", params); err != nil {
			return err
		}
	}

	return nil
}

func (s *Server) handleSessionPrompt(req *acptypes.Request) error {
	if !s.initialized.Load() {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, "Not initialized", nil)
	}

	var params acptypes.PromptRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "Invalid params", err.Error())
	}
	promptCtx, active, err := s.registerActivePrompt(params.SessionID)
	if err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
	}
	return s.handlePreparedSessionPrompt(promptCtx, active, req, params)
}

func (s *Server) registerActivePrompt(sessionID acptypes.SessionID) (context.Context, *activePrompt, error) {
	promptCtx, promptCancel := context.WithCancel(s.ctx)
	active := &activePrompt{ctx: promptCtx, cancel: promptCancel}
	if s.remoteSessions != nil {
		active.turnID = convtypes.GenerateID()
	}

	s.activePromptsMu.Lock()
	if _, exists := s.activePrompts[sessionID]; exists {
		s.activePromptsMu.Unlock()
		promptCancel()
		return nil, nil, errors.New("prompt already in progress for this session")
	}
	s.activePrompts[sessionID] = active
	s.activePromptsMu.Unlock()
	return promptCtx, active, nil
}

func (s *Server) handlePreparedSessionPrompt(promptCtx context.Context, active *activePrompt, req *acptypes.Request, params acptypes.PromptRequest) error {
	finish := func() {
		active.cancel()
		s.activePromptsMu.Lock()
		if s.activePrompts[params.SessionID] == active {
			delete(s.activePrompts, params.SessionID)
		}
		s.activePromptsMu.Unlock()
	}
	if s.remoteSessions != nil {
		stopReason, err := s.handleRemoteSessionPrompt(promptCtx, active, params)
		// Release both session and prompt ownership before the client can send
		// its next prompt in response to this result.
		finish()
		if err != nil {
			return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
		}
		return s.sendResult(req.ID, acptypes.PromptResponse{StopReason: stopReason})
	}
	defer finish()

	sess, err := s.sessionManager.GetSession(params.SessionID)
	if err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
	}

	// Store user_message_chunk for replay (don't send - client already displays it)
	for _, block := range params.Prompt {
		s.storeUpdate(params.SessionID, map[string]any{
			"sessionUpdate": acptypes.UpdateUserMessageChunk,
			"content":       block,
		})
	}

	prompt := params.Prompt
	if command, args, found := parseSlashCommand(params.Prompt); found {
		if command == slashcommands.ReloadCommandName {
			return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "/reload requires a runner-backed ACP session", nil)
		}
		commandResult, handled, err := s.tryExtensionCommand(promptCtx, sess, params.Prompt, command, args)
		if err != nil {
			return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
		}
		if handled {
			handledPrompt, shouldReturn, err := s.applyExtensionCommandResult(req.ID, params.SessionID, sess, params.Prompt, commandResult)
			if err != nil || shouldReturn {
				return err
			}
			prompt = handledPrompt
		} else if name, handled, err := slashcommands.ParseRenameCommand(command, args); handled {
			if err != nil {
				return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, err.Error(), nil)
			}
			name, err = conversations.RenameThread(promptCtx, sess.Thread, name)
			if err != nil {
				return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
			}
			if err := s.SendUpdate(params.SessionID, map[string]any{
				"sessionUpdate": acptypes.UpdateAgentMessageChunk,
				"content": acptypes.ContentBlock{
					Type: acptypes.ContentTypeText,
					Text: fmt.Sprintf("Renamed conversation to %q.", name),
				},
			}); err != nil {
				return err
			}
			if s.sessionStorage != nil {
				if err := s.sessionStorage.Flush(params.SessionID); err != nil {
					logger.G(s.ctx).WithError(err).Warn("Failed to flush session storage")
				}
			}
			return s.sendResult(req.ID, acptypes.PromptResponse{StopReason: acptypes.StopReasonEndTurn})
		} else if s.fragmentProcessor != nil {
			transformedPrompt, expansion, err := s.transformSlashCommandPrompt(command, args, params.Prompt)
			if err != nil {
				return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, err.Error(), nil)
			}
			metadata := conversations.AddSlashCommandDisplay(sess.Thread.GetMetadata(), expansion.Prompt, expansion.Display, expansion.Command)
			for key, value := range metadata {
				sess.Thread.SetMetadataValue(key, value)
			}
			prompt = transformedPrompt
		}
	}

	s.enablePromptSteering(active)
	stopReason, err := sess.HandlePrompt(promptCtx, prompt, s)
	s.closePromptSteering(active)
	if err != nil {
		if sess.IsCancelled() || errors.Is(err, context.Canceled) {
			stopReason = acptypes.StopReasonCancelled
		} else {
			return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
		}
	}

	// Flush any pending updates at turn boundary (merges accumulated text chunks)
	if s.sessionStorage != nil {
		if err := s.sessionStorage.Flush(params.SessionID); err != nil {
			logger.G(s.ctx).WithError(err).Warn("Failed to flush session storage")
		}
	}

	result := acptypes.PromptResponse{
		StopReason: stopReason,
	}
	return s.sendResult(req.ID, result)
}

func (s *Server) handleRemoteSessionPrompt(promptCtx context.Context, active *activePrompt, params acptypes.PromptRequest) (acptypes.StopReason, error) {
	firstPrompt, err := s.remoteSessions.beginPrompt(params.SessionID)
	if err != nil {
		return "", err
	}
	succeeded := false
	defer func() {
		s.remoteSessions.finishPrompt(params.SessionID, succeeded)
	}()

	client, request := s.remoteSessions.promptTarget(params.SessionID)
	turnID, started := s.startRemotePrompt(params.SessionID, client)
	if !started {
		cancelled := s.remotePromptCancellationConfirmed(params.SessionID)
		if err := s.sessionExtensionPromptError(params.SessionID); err != nil {
			return "", err
		}
		if cancelled {
			return acptypes.StopReasonCancelled, nil
		}
		return "", errors.New("ACP detached before submission; no turn was started")
	}
	defer s.closePromptSteering(active)
	message, images := bridge.ContentBlocksToMessage(params.Prompt)
	request.Message = message
	request.Content = chat.ContentBlocksForUserInput(message, images)
	request.ConversationID = string(params.SessionID)
	request.TurnID = turnID
	if firstPrompt {
		request.Profile = strings.TrimSpace(s.remoteSessions.config.Profile)
		request.ReasoningEffort = strings.TrimSpace(s.remoteSessions.config.ReasoningEffort)
	}

	sink := &remoteOutcomeSink{ChatEventSink: bridge.NewACPChatEventSink(s, params.SessionID)}
	_, err = client.Run(promptCtx, request, sink)
	cancelled := s.remotePromptCancellationConfirmed(params.SessionID) || sink.cancelled
	if err := s.sessionExtensionPromptError(params.SessionID); err != nil {
		return "", err
	}
	if cancelled {
		// A scoped stop can be acknowledged before submission is admitted.
		// Only a terminal stream event confirms that first-turn configuration
		// reached the daemon; otherwise retain it for the next prompt.
		succeeded = sink.done
		return acptypes.StopReasonCancelled, nil
	}
	if err != nil || promptCtx.Err() != nil {
		if !sink.done {
			s.remoteSessions.markUncertain(params.SessionID)
		}
		s.activePromptsMu.Lock()
		stopErr := active.stopErr
		s.activePromptsMu.Unlock()
		if stopErr != nil {
			err = pkgerrors.Wrap(stopErr, "could not confirm cancellation; the conversation may still be running")
		} else if err == nil {
			err = promptCtx.Err()
		}
		return "", pkgerrors.Wrapf(err, "the request failed or the connection was interrupted; before sending it again, check 'kodelet conversation turn %s %s'", params.SessionID, turnID)
	}
	succeeded = true
	if sink.resourcesReloaded {
		// Discover only after the stream succeeds, outside session and prompt
		// locks. A failed or cancelled reload must not refresh the command list.
		if err := s.sendRemoteAvailableCommands(params.SessionID); err != nil {
			return "", err
		}
	}
	return acptypes.StopReasonEndTurn, nil
}

func (s *Server) cancelRemotePrompt(sessionID acptypes.SessionID) {
	prompt, shouldStop := s.prepareRemotePromptCancellation(sessionID)
	s.finishRemotePromptCancellation(sessionID, prompt, shouldStop)
}

func (s *Server) prepareRemotePromptCancellation(sessionID acptypes.SessionID) (*activePrompt, bool) {
	prompt, shouldStop := s.beginRemotePromptStop(sessionID)
	if prompt == nil {
		return nil, false
	}
	prompt.cancel()
	return prompt, shouldStop
}

func (s *Server) finishRemotePromptCancellation(sessionID acptypes.SessionID, prompt *activePrompt, shouldStop bool) {
	if prompt == nil {
		return
	}
	var err error
	if shouldStop && s.remoteSessions != nil && s.remoteSessions.isActive(sessionID) {
		err = s.stopRemoteConversation(sessionID, prompt)
	}
	if shouldStop {
		s.completeRemotePromptStop(sessionID, prompt, err)
	}
	if err != nil {
		logger.G(s.ctx).WithField("session_id", sessionID).WithError(err).Warn("Failed to stop remote ACP conversation")
	}
}

func (s *Server) stopRemoteConversation(sessionID acptypes.SessionID, prompt *activePrompt) error {
	if prompt == nil || prompt.remoteClient == nil {
		return errors.New("remote ACP prompt has no server client")
	}
	stopCtx, cancelStop := context.WithTimeout(context.WithoutCancel(s.ctx), 15*time.Second)
	defer cancelStop()
	return prompt.remoteClient.StopConversationTurn(stopCtx, string(sessionID), prompt.turnID)
}

func (s *Server) startRemotePrompt(sessionID acptypes.SessionID, client RemoteChatClient) (string, bool) {
	s.activePromptsMu.Lock()
	defer s.activePromptsMu.Unlock()
	prompt := s.activePrompts[sessionID]
	if prompt == nil || prompt.cancelling || prompt.detached || client == nil {
		return "", false
	}
	prompt.remoteClient = client
	prompt.remoteStarted = true
	s.enablePromptSteering(prompt)
	return prompt.turnID, true
}

func (s *Server) markPromptCancelling(sessionID acptypes.SessionID) *activePrompt {
	s.activePromptsMu.Lock()
	defer s.activePromptsMu.Unlock()
	prompt := s.activePrompts[sessionID]
	if prompt == nil || prompt.cancelling {
		return nil
	}
	prompt.cancelling = true
	return prompt
}

func (s *Server) beginRemotePromptStop(sessionID acptypes.SessionID) (*activePrompt, bool) {
	s.activePromptsMu.Lock()
	defer s.activePromptsMu.Unlock()
	prompt := s.activePrompts[sessionID]
	if prompt == nil || prompt.cancelling || prompt.stopping {
		return nil, false
	}
	prompt.cancelling = true
	if prompt.remoteStarted {
		prompt.stopping = true
		prompt.stopDone = make(chan struct{})
	}
	return prompt, prompt.remoteStarted
}

func (s *Server) completeRemotePromptStop(sessionID acptypes.SessionID, prompt *activePrompt, err error) {
	s.activePromptsMu.Lock()
	defer s.activePromptsMu.Unlock()
	if prompt == nil || s.activePrompts[sessionID] != prompt || !prompt.stopping {
		return
	}
	done := prompt.stopDone
	prompt.stopping = false
	prompt.stopErr = err
	if done != nil {
		close(done)
	}
}

func (s *Server) remotePromptCancellationConfirmed(sessionID acptypes.SessionID) bool {
	s.activePromptsMu.Lock()
	prompt := s.activePrompts[sessionID]
	if prompt == nil {
		s.activePromptsMu.Unlock()
		return false
	}
	if !prompt.stopping || prompt.stopDone == nil {
		cancelling := prompt.cancelling && prompt.stopErr == nil
		s.activePromptsMu.Unlock()
		return cancelling
	}
	done := prompt.stopDone
	s.activePromptsMu.Unlock()

	<-done
	s.activePromptsMu.Lock()
	defer s.activePromptsMu.Unlock()
	return prompt.cancelling && prompt.stopErr == nil
}

func (s *Server) cancelActivePromptContexts() {
	s.activePromptsMu.Lock()
	prompts := make([]*activePrompt, 0, len(s.activePrompts))
	for _, prompt := range s.activePrompts {
		if prompt == nil {
			continue
		}
		if s.remoteSessions != nil {
			// EOF, process shutdown and transport loss detach the ACP client.
			// Only an explicit session/cancel notification stops daemon work.
			prompt.detached = true
		} else {
			prompt.cancelling = true
		}
		prompts = append(prompts, prompt)
	}
	s.activePromptsMu.Unlock()

	for _, prompt := range prompts {
		prompt.cancel()
	}
}

func (s *Server) tryExtensionCommand(ctx context.Context, sess *session.Session, originalPrompt []acptypes.ContentBlock, command, args string) (*extensions.RoutedCommandResult, bool, error) {
	if sess == nil || sess.Extensions == nil {
		return nil, false, nil
	}
	rawPrompt := slashcommands.BuildDisplay(command, args)
	for _, block := range originalPrompt {
		if block.Type == acptypes.ContentTypeText && strings.TrimSpace(block.Text) != "" {
			rawPrompt = strings.TrimSpace(block.Text)
			break
		}
	}

	threadConfig := sess.Thread.GetConfig()
	result, err := sess.Extensions.TryCommand(ctx, rawPrompt, command, args, extensions.ExtensionCallContext{
		ConversationID: string(sess.ID),
		CWD:            sess.CWD,
		Provider:       threadConfig.Provider,
		Model:          threadConfig.Model,
		Profile:        threadConfig.Profile,
		RecipeName:     threadConfig.RecipeName,
		InvokedBy:      "main",
	})
	if err != nil {
		return nil, false, err
	}
	return result, result != nil && result.Matched, nil
}

func (s *Server) applyExtensionCommandResult(reqID json.RawMessage, sessionID acptypes.SessionID, sess *session.Session, originalPrompt []acptypes.ContentBlock, result *extensions.RoutedCommandResult) ([]acptypes.ContentBlock, bool, error) {
	if result == nil {
		return originalPrompt, false, nil
	}

	switch result.Action {
	case extensions.CommandActionRespond:
		if strings.TrimSpace(result.Response) != "" {
			if err := s.SendUpdate(sessionID, map[string]any{
				"sessionUpdate": acptypes.UpdateAgentMessageChunk,
				"content": map[string]any{
					"type": acptypes.ContentTypeText,
					"text": result.Response,
				},
			}); err != nil {
				return nil, true, err
			}
		}
		if s.sessionStorage != nil {
			if err := s.sessionStorage.Flush(sessionID); err != nil {
				logger.G(s.ctx).WithError(err).Warn("Failed to flush session storage")
			}
		}
		return nil, true, s.sendResult(reqID, acptypes.PromptResponse{StopReason: acptypes.StopReasonEndTurn})
	case extensions.CommandActionRunAgent:
		if strings.TrimSpace(result.Prompt) == "" {
			return originalPrompt, false, pkgerrors.Errorf("extension command %s returned runAgent without a prompt", result.CommandName)
		}
		metadata := conversations.AddSlashCommandDisplay(sess.Thread.GetMetadata(), result.Prompt, result.Display, result.CommandName)
		if result.DisplayOverride {
			metadata = conversations.AddMessageDisplay(sess.Thread.GetMetadata(), result.Prompt, result.Display, "", "")
		}
		for key, value := range metadata {
			sess.Thread.SetMetadataValue(key, value)
		}
		if result.RecipeName != "" {
			sess.Thread.SetMetadataValue("recipe_name", result.RecipeName)
		}
		return transformExtensionCommandPrompt(result.Prompt, originalPrompt), false, nil
	case extensions.CommandActionPass, "":
		return originalPrompt, false, nil
	default:
		logger.G(s.ctx).WithField("command", result.CommandName).WithField("action", result.Action).Warn("extension command returned unknown action")
		return originalPrompt, false, nil
	}
}

func transformExtensionCommandPrompt(prompt string, originalPrompt []acptypes.ContentBlock) []acptypes.ContentBlock {
	newPrompt := []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: prompt}}
	for _, block := range originalPrompt {
		if block.Type == acptypes.ContentTypeText {
			continue
		}
		newPrompt = append(newPrompt, block)
	}
	return newPrompt
}

// transformSlashCommandPrompt transforms a slash command into a prompt with recipe content.
func (s *Server) transformSlashCommandPrompt(command, args string, originalPrompt []acptypes.ContentBlock) ([]acptypes.ContentBlock, *slashcommands.Expansion, error) {
	expansion, err := slashcommands.Expand(s.ctx, s.fragmentProcessor, command, args)
	if err != nil {
		return nil, nil, err
	}

	var newPrompt []acptypes.ContentBlock

	newPrompt = append(newPrompt, acptypes.ContentBlock{
		Type: acptypes.ContentTypeText,
		Text: expansion.Prompt,
	})

	for _, block := range originalPrompt {
		if block.Type == acptypes.ContentTypeText {
			continue
		}
		newPrompt = append(newPrompt, block)
	}

	return newPrompt, expansion, nil
}

func (s *Server) handleSetMode(req *acptypes.Request) error {
	return s.sendError(req.ID, acptypes.ErrCodeMethodNotFound, "session/set_mode not supported", nil)
}

// SendUpdate sends a session/update notification to the client and persists it for replay
func (s *Server) SendUpdate(sessionID acptypes.SessionID, update any) error {
	// Persist update for replay
	if s.sessionStorage != nil {
		if err := s.sessionStorage.AppendUpdate(sessionID, update); err != nil {
			logger.G(s.ctx).WithError(err).Warn("Failed to persist session update")
		}
	}

	params := map[string]any{
		"sessionId": sessionID,
		"update":    update,
	}
	return s.sendNotification("session/update", params)
}

// SendTransientUpdate sends a session/update notification without persisting
// it for replay. Streaming tool snapshots are superseded by the final result.
func (s *Server) SendTransientUpdate(sessionID acptypes.SessionID, update any) error {
	params := map[string]any{
		"sessionId": sessionID,
		"update":    update,
	}
	return s.sendNotification("session/update", params)
}

// storeUpdate persists an update for replay without sending it to the client.
// Used for user messages which the client already displays.
func (s *Server) storeUpdate(sessionID acptypes.SessionID, update any) {
	if s.sessionStorage != nil {
		if err := s.sessionStorage.AppendUpdate(sessionID, update); err != nil {
			logger.G(s.ctx).WithError(err).Warn("Failed to persist session update")
		}
	}
}

// CallClient makes an RPC call to the client and waits for response
func (s *Server) CallClient(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.clientCtx.Err() != nil {
		return nil, pkgerrors.New("ACP client connection is closed")
	}
	s.pendingMu.Lock()
	s.nextRequestID++
	id := s.nextRequestID
	idStr := fmt.Sprintf("%d", id)
	ch := make(chan clientRPCResponse, 1)
	s.pendingRequests[idStr] = ch
	s.pendingMu.Unlock()

	if err := s.sendRequest(id, method, params); err != nil {
		s.pendingMu.Lock()
		delete(s.pendingRequests, idStr)
		s.pendingMu.Unlock()
		return nil, err
	}

	select {
	case <-s.clientCtx.Done():
		s.pendingMu.Lock()
		delete(s.pendingRequests, idStr)
		s.pendingMu.Unlock()
		return nil, pkgerrors.New("ACP client connection is closed")
	case <-ctx.Done():
		s.pendingMu.Lock()
		delete(s.pendingRequests, idStr)
		s.pendingMu.Unlock()
		// Drain channel in case handleResponse is concurrently sending
		select {
		case <-ch:
		default:
		}
		return nil, ctx.Err()
	case response := <-ch:
		if response.err != nil {
			return nil, pkgerrors.Wrap(&protocol.RPCError{Code: response.err.Code, Message: response.err.Message, Data: response.err.Data}, "client returned error")
		}
		return response.result, nil
	}
}

// GetClientCapabilities returns the client capabilities
func (s *Server) GetClientCapabilities() *acptypes.ClientCapabilities {
	s.clientCapsMu.RLock()
	defer s.clientCapsMu.RUnlock()
	return s.clientCaps
}

func (s *Server) sendRequest(id int64, method string, params any) error {
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		req["params"] = params
	}
	return s.send(req)
}

func (s *Server) sendNotification(method string, params any) error {
	notif := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		notif["params"] = params
	}
	return s.send(notif)
}

func (s *Server) sendResult(id json.RawMessage, result any) error {
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
	return s.send(resp)
}

func (s *Server) sendError(id json.RawMessage, code int, message string, data any) error {
	errObj := map[string]any{
		"code":    code,
		"message": message,
	}
	if data != nil {
		errObj["data"] = data
	}

	resp := map[string]any{
		"jsonrpc": "2.0",
		"error":   errObj,
	}
	if id != nil {
		resp["id"] = id
	}
	return s.send(resp)
}

func (s *Server) send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return pkgerrors.Wrap(err, "failed to marshal message")
	}

	s.outputMu.Lock()
	_, err = s.output.Write(append(data, '\n'))
	s.outputMu.Unlock()
	if err != nil {
		s.closeClient()
	}
	return err
}

// getAvailableCommands returns available slash commands from the fragment/recipe system
func (s *Server) getAvailableCommands() []acptypes.AvailableCommand {
	return s.availableCommandsFromSlashCommands(slashcommands.List(s.ctx, s.fragmentProcessor))
}

func (s *Server) getAvailableCommandsForSession(sessionID acptypes.SessionID) []acptypes.AvailableCommand {
	availableCommands := slashcommands.List(s.ctx, s.fragmentProcessor)
	if sess, err := s.sessionManager.GetSession(sessionID); err == nil && sess.Extensions != nil {
		availableCommands = append(availableCommands, sess.Extensions.SlashCommands()...)
	}
	return s.availableCommandsFromSlashCommands(availableCommands)
}

func (s *Server) availableCommandsFromSlashCommands(availableCommands []slashcommands.Command) []acptypes.AvailableCommand {
	commands := make([]acptypes.AvailableCommand, 0, len(availableCommands))
	for _, availableCommand := range availableCommands {
		cmd := acptypes.AvailableCommand{
			Name:        availableCommand.Name,
			Description: availableCommand.Description,
		}
		if availableCommand.Hint != "" {
			cmd.Input = &acptypes.AvailableCommandInput{
				Hint: availableCommand.Hint,
			}
		}
		commands = append(commands, cmd)
	}

	return commands
}

// sendAvailableCommands sends the available_commands_update notification for a session
func (s *Server) sendAvailableCommands(sessionID acptypes.SessionID) error {
	commands := s.getAvailableCommandsForSession(sessionID)
	if len(commands) == 0 {
		return nil
	}

	update := acptypes.AvailableCommandsUpdate{
		SessionUpdate:     acptypes.UpdateAvailableCommands,
		AvailableCommands: commands,
	}

	return s.SendUpdate(sessionID, update)
}

func (s *Server) sendRemoteAvailableCommands(sessionID acptypes.SessionID) error {
	commands, err := s.remoteSessions.commands(s.ctx, sessionID)
	if err != nil {
		logger.G(s.ctx).WithField("session_id", sessionID).WithError(err).Warn("Failed to discover remote ACP slash commands")
		return nil
	}
	available := s.availableCommandsFromSlashCommands(commands)
	if len(available) == 0 {
		return nil
	}
	return s.SendUpdate(sessionID, acptypes.AvailableCommandsUpdate{
		SessionUpdate:     acptypes.UpdateAvailableCommands,
		AvailableCommands: available,
	})
}

// parseSlashCommand parses a slash command from prompt content.
// The command name is everything after the leading "/" up to the first space.
// Recipe names may contain slashes (e.g., "github/pr" from "/github/pr").
// Returns the command name, any arguments after the command, and whether a command was found.
func parseSlashCommand(prompt []acptypes.ContentBlock) (command string, args string, found bool) {
	for _, block := range prompt {
		if block.Type != acptypes.ContentTypeText {
			continue
		}

		text := strings.TrimSpace(block.Text)
		if !strings.HasPrefix(text, "/") {
			continue
		}

		text = strings.TrimPrefix(text, "/")
		parts := strings.SplitN(text, " ", 2)
		command = parts[0]
		if command == "" {
			continue
		}
		if len(parts) > 1 {
			args = parts[1]
		}
		return command, args, true
	}

	return "", "", false
}

// parseSlashCommandArgs parses key=value pairs and additional text from an arguments string.
//
// Grammar:
//
//	args           = *(key_value / word) [additional_text]
//	key_value      = key "=" value
//	key            = 1*non_space_non_eq
//	value          = quoted_value / unquoted_value
//	quoted_value   = DQUOTE *non_dquote DQUOTE
//	unquoted_value = *non_space
//	word           = 1*non_space (collected as additional_text)
//
// Examples:
//
//	"target=main"                    -> {"target": "main"}, ""
//	"target=main fix the bug"        -> {"target": "main"}, "fix the bug"
//	`title="my feature" draft=true`  -> {"title": "my feature", "draft": "true"}, ""
func parseSlashCommandArgs(args string) (kvArgs map[string]string, additionalText string) {
	return slashcommands.ParseArgs(args)
}

// buildCommandHint builds a hint string for a recipe based on its arguments
func buildCommandHint(arguments map[string]fragments.ArgumentMeta) string {
	return slashcommands.BuildCommandHint(arguments)
}

// Shutdown gracefully shuts down the server.
// It cancels the context and waits for in-flight requests to complete.
func (s *Server) Shutdown() {
	s.shutdownOnce.Do(func() {
		s.closeSessionExtensions()
		s.cancelActivePromptContexts()
		s.cancel()
		s.wg.Wait()

		if s.sessionManager != nil {
			if err := s.sessionManager.Close(context.Background()); err != nil {
				logger.G(s.ctx).WithError(err).Warn("Failed to close ACP session manager")
			}
		}

		if s.sessionStorage != nil {
			s.sessionStorage.Close()
		}
	})
}
