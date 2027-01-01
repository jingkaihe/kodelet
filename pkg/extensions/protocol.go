package extensions

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/jingkaihe/kodelet/pkg/panels"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

const (
	protocolVersion                 = "2026-05-30"
	ConversationForkMethod          = "kodelet.conversation.fork"
	conversationForkUnavailableCode = -32004
)

type rpcRequest struct {
	JSONRPC  string `json:"jsonrpc"`
	ID       int64  `json:"id"`
	ParentID int64  `json:"parentId,omitempty"`
	Method   string `json:"method"`
	Params   any    `json:"params,omitempty"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type cancelRequestParams struct {
	ID int64 `json:"id"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcIncomingMessage struct {
	JSONRPC  string          `json:"jsonrpc"`
	ID       json.RawMessage `json:"id,omitempty"`
	ParentID json.RawMessage `json:"parentId,omitempty"`
	Method   string          `json:"method,omitempty"`
	Params   json.RawMessage `json:"params,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type conversationForkResult struct {
	ConversationID string `json:"conversationId"`
}

type conversationForkParams struct {
	Name    string `json:"name,omitempty"`
	AsChild bool   `json:"asChild,omitempty"`
}

type rpcHostRequestHandler interface {
	HandleRPCRequest(ctx context.Context, method string, params json.RawMessage) (any, *rpcError)
}

type rpcNotificationHandler interface {
	HandleRPCNotification(method string, params json.RawMessage)
}

type rpcAfterResponseHandler interface {
	afterRPCResponse()
}

// ToolRegistration is returned by an extension during initialization.
type ToolRegistration struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"inputSchema"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
	Group        string         `json:"group,omitempty"`
	// Short is an optional one-line summary for compact code-mode listings.
	Short        string   `json:"short,omitempty"`
	TimeoutInSec *float64 `json:"timeoutInSec,omitempty"`
}

// CommandRegistration is returned by an extension during initialization.
type CommandRegistration struct {
	Name         string         `json:"name"`
	Aliases      []string       `json:"aliases,omitempty"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"inputSchema,omitempty"`
	Kind         string         `json:"kind,omitempty"`
	TimeoutInSec *float64       `json:"timeoutInSec,omitempty"`
}

// ToolCardRegistration supplies a self-contained display document for an owned tool.
type ToolCardRegistration struct {
	Tool string `json:"tool"`
	HTML string `json:"html"`
}

// ComposerButtonRegistration offers an argument-free invocation of a primary command.
type ComposerButtonRegistration struct {
	Command string `json:"command"`
	Title   string `json:"title"`
	Icon    string `json:"icon,omitempty"`
}

// ShortcutRegistration is returned by an extension during initialization.
type ShortcutRegistration struct {
	Key         string `json:"key"`
	Description string `json:"description,omitempty"`
}

// Subscription declares an event handler registered by an extension.
type Subscription struct {
	Event        string   `json:"event"`
	Priority     int      `json:"priority,omitempty"`
	TimeoutInSec *float64 `json:"timeoutInSec,omitempty"`
}

// ProfileRegistration declares ordinary profile configuration for daemon resolution.
type ProfileRegistration struct {
	Name    string                 `json:"name"`
	Options llmtypes.ProfileConfig `json:"options"`
	Hidden  bool                   `json:"hidden"`
}

// Profile is a declaration bound to its runner-discovered source.
// Registration does not grant credentials or permission to execute a model.
type Profile struct {
	Name        string                 `json:"name"`
	ExtensionID string                 `json:"extensionId"`
	Options     llmtypes.ProfileConfig `json:"options"`
	Hidden      bool                   `json:"hidden"`
}

// Validate checks identity and required fields; the daemon decodes the configuration.
func (p ProfileRegistration) Validate() error {
	if !profileNamePattern.MatchString(p.Name) {
		return errors.New("invalid extension profile name: must contain 1 to 128 ASCII characters matching [A-Za-z0-9][A-Za-z0-9._-]*")
	}
	for _, name := range []string{"provider", "model"} {
		value, ok := p.Options[name].(string)
		if !ok || strings.TrimSpace(value) == "" || strings.ContainsRune(value, '\x00') {
			return errors.Errorf("extension profile option %s must be a nonempty string containing no NUL", name)
		}
	}
	if provider := p.Options["provider"].(string); provider != "openai" && provider != "anthropic" && provider != "google" {
		return errors.Errorf("unsupported extension profile provider %q", provider)
	}
	return nil
}

// Validate checks a source-bound profile without resolving it.
func (p Profile) Validate() error {
	if strings.TrimSpace(p.ExtensionID) == "" || strings.ContainsRune(p.ExtensionID, '\x00') {
		return errors.New("extension profile source id is required and must contain no NUL")
	}
	return (ProfileRegistration{Name: p.Name, Options: p.Options, Hidden: p.Hidden}).Validate()
}

// Clone returns a declaration with independent options.
func (p Profile) Clone() Profile {
	p.Options = p.Options.Clone()
	return p
}

var profileNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

type initializeParams struct {
	ProtocolVersion string                  `json:"protocolVersion"`
	Kodelet         map[string]any          `json:"kodelet"`
	Extension       initializeExtensionInfo `json:"extension"`
	Capabilities    map[string]any          `json:"capabilities"`
}

type initializeExtensionInfo struct {
	ID       string `json:"id"`
	RunnerID string `json:"runnerId,omitempty"`
	// Host is set only in the daemon, so extensions start lasting work only there.
	Host    Host           `json:"host,omitempty"`
	Config  map[string]any `json:"config"`
	CWD     string         `json:"cwd"`
	DataDir string         `json:"dataDir"`
}

// Host is the side of Kodelet that runs an extension.
type Host string

const (
	// HostRunner extensions run beside a workspace. It is the default.
	HostRunner Host = "runner"
	// HostDaemon extensions run once, beside central conversation state.
	HostDaemon Host = "daemon"
)

// InitializeResult is returned by extension.initialize.
type InitializeResult struct {
	Name            string                       `json:"name"`
	Version         string                       `json:"version,omitempty"`
	Host            Host                         `json:"host,omitempty"`
	Profiles        []ProfileRegistration        `json:"profiles,omitempty"`
	Tools           []ToolRegistration           `json:"tools,omitempty"`
	ToolCards       []ToolCardRegistration       `json:"toolCards,omitempty"`
	Commands        []CommandRegistration        `json:"commands,omitempty"`
	ComposerButtons []ComposerButtonRegistration `json:"composerButtons,omitempty"`
	Shortcuts       []ShortcutRegistration       `json:"shortcuts,omitempty"`
	Subscriptions   []Subscription               `json:"subscriptions,omitempty"`
	PanelTemplates  []panels.Template            `json:"panelTemplates,omitempty"`
}

type executeToolParams struct {
	Name    string               `json:"name"`
	Input   json.RawMessage      `json:"input"`
	Context ExtensionCallContext `json:"context"`
}

type executeCommandParams struct {
	Name       string               `json:"name"`
	Input      map[string]any       `json:"input"`
	Context    ExtensionCallContext `json:"context"`
	Invocation CommandInvocation    `json:"invocation"`
}

type executeShortcutParams struct {
	Key     string               `json:"key"`
	Context ExtensionCallContext `json:"context"`
}

type eventParams struct {
	ID      string               `json:"id"`
	Event   string               `json:"event"`
	Context ExtensionCallContext `json:"context"`
	Payload any                  `json:"payload"`
}

// ExtensionCallContext is passed to extension tool, event, command, and shortcut calls.
type ExtensionCallContext struct {
	SessionID      string `json:"sessionId,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	// RunnerID names the conversation's runner to a daemon extension.
	RunnerID   string `json:"runnerId,omitempty"`
	UIScopeID  string `json:"uiScopeId,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Model      string `json:"model,omitempty"`
	Profile    string `json:"profile,omitempty"`
	RecipeName string `json:"recipeName,omitempty"`
	InvokedBy  string `json:"invokedBy,omitempty"`
}

// ToolExecutionResult is returned by extension.tool.execute.
type ToolExecutionResult struct {
	Content           string                     `json:"content"`
	Data              map[string]any             `json:"data,omitempty"`
	StructuredContent any                        `json:"structuredContent,omitempty"`
	Error             string                     `json:"error,omitempty"`
	Attachments       []tooltypes.ToolAttachment `json:"attachments,omitempty"`
}

// CommandInvocation describes the user prompt that invoked an extension command.
type CommandInvocation struct {
	Raw         string         `json:"raw"`
	CommandName string         `json:"commandName"`
	Args        []string       `json:"args"`
	Flags       map[string]any `json:"flags"`
}

// CommandResult is returned by extension.command.execute.
type CommandResult struct {
	Action     string `json:"action"`
	Response   string `json:"response,omitempty"`
	Prompt     string `json:"prompt,omitempty"`
	RecipeName string `json:"recipeName,omitempty"`
	Display    string `json:"display,omitempty"`
}

// ShortcutResult is returned by extension.shortcut.execute when a shortcut
// asks the native TUI to submit a conversation message.
type ShortcutResult struct {
	Action  string `json:"action"`
	Message string `json:"message,omitempty"`
}

// EventResult is returned by extension.event.handle.
type EventResult struct {
	Input            json.RawMessage    `json:"input,omitempty"`
	Block            *EventBlock        `json:"block,omitempty"`
	Output           json.RawMessage    `json:"output,omitempty"`
	Message          *string            `json:"message,omitempty"`
	SystemPrompt     *SystemPromptPatch `json:"systemPrompt,omitempty"`
	Tools            *ToolListPatch     `json:"tools,omitempty"`
	FollowUpMessages []string           `json:"followUpMessages,omitempty"`
	FollowUps        []FollowUp         `json:"followUps,omitempty"`
}

// FollowUp is an extension notification appended after a completed model turn.
// Only hidden suppresses display; an empty visibility means visible. A key and
// positive revision enable conversation-local, per-extension deduplication.
type FollowUp struct {
	Text       string `json:"text"`
	Visibility string `json:"visibility,omitempty"`
	Key        string `json:"key,omitempty"`
	Revision   int64  `json:"revision,omitempty"`
}

// FollowUpMessage is a validated notification stamped by the host, never decoded
// from an extension result. The runner carries it to the conversation owner.
type FollowUpMessage struct {
	FollowUp
	ExtensionID string `json:"extensionId"`
}

// EventBlock asks Kodelet to block a mutable/blocking event.
type EventBlock struct {
	Reason string `json:"reason"`
}

// SystemPromptPatch describes an agent.init system prompt mutation.
type SystemPromptPatch struct {
	Prepend *string `json:"prepend,omitempty"`
	Append  *string `json:"append,omitempty"`
	Replace *string `json:"replace,omitempty"`
}

// ToolListPatch describes an agent.init mutation to the tool allowlist.
type ToolListPatch struct {
	Disable []string `json:"disable,omitempty"`
	Enable  []string `json:"enable,omitempty"`
}

type rpcClient struct {
	workspaceRPC   bool
	reader         *bufio.Reader
	writer         io.Writer
	writeMu        sync.Mutex
	stateMu        sync.Mutex
	readOnce       sync.Once
	nextID         int64
	pending        map[int64]*rpcPendingCall
	terminal       error
	host           rpcHostRequestHandler
	onFail         func(error)
	incomingMu     sync.Mutex
	incomingWG     sync.WaitGroup
	incomingClosed bool
}

type rpcPendingCall struct {
	ctx      context.Context
	handler  rpcHostRequestHandler
	response chan rpcCallResult
}

type rpcCallResult struct {
	response rpcResponse
	err      error
}

func newRPCClient(reader io.Reader, writer io.Writer) *rpcClient {
	return &rpcClient{
		reader:  bufio.NewReader(reader),
		writer:  writer,
		pending: make(map[int64]*rpcPendingCall),
	}
}

func (c *rpcClient) setHostRequestHandler(handler rpcHostRequestHandler) {
	c.stateMu.Lock()
	c.host = handler
	c.stateMu.Unlock()
}

func (c *rpcClient) setTerminalHandler(handler func(error)) {
	c.stateMu.Lock()
	c.onFail = handler
	c.stateMu.Unlock()
}

func (c *rpcClient) callWithHostHandler(ctx context.Context, method string, params any, result any, handler rpcHostRequestHandler) error {
	req, pending, err := c.registerCall(ctx, method, params, handler)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(req)
	if err != nil {
		c.removePending(req.ID, pending)
		return errors.Wrap(err, "failed to marshal rpc request")
	}

	if err := c.writePayload(payload); err != nil {
		c.fail(err)
		return err
	}
	c.readOnce.Do(func() { go c.readLoop() })

	select {
	case <-ctx.Done():
		if c.workspaceRPC {
			// Keep the response pending until the handler acknowledges the
			// cancellation or the workspace host kills the process.
			_ = c.cancel(req.ID)
			<-pending.response
		} else if c.removePending(req.ID, pending) {
			_ = c.cancel(req.ID)
		}
		return ctx.Err()
	case callResult := <-pending.response:
		if callResult.err != nil {
			return callResult.err
		}
		resp := callResult.response
		if resp.Error != nil {
			if c.workspaceRPC {
				if resp.Error.Code == -32602 {
					return RPCInvalidInput
				}
				return RPCFailed
			}
			return errors.Errorf("extension rpc error %d: %s", resp.Error.Code, resp.Error.Message)
		}
		if result == nil || len(resp.Result) == 0 {
			return nil
		}
		if err := json.Unmarshal(resp.Result, result); err != nil {
			return errors.Wrap(err, "failed to unmarshal rpc result")
		}
		return nil
	}
}

func (c *rpcClient) registerCall(ctx context.Context, method string, params any, handler rpcHostRequestHandler) (rpcRequest, *rpcPendingCall, error) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.terminal != nil {
		return rpcRequest{}, nil, c.terminal
	}
	c.nextID++
	pending := &rpcPendingCall{
		ctx:      ctx,
		handler:  handler,
		response: make(chan rpcCallResult, 1),
	}
	c.pending[c.nextID] = pending
	return rpcRequest{JSONRPC: "2.0", ID: c.nextID, Method: method, Params: params}, pending, nil
}

func (c *rpcClient) removePending(id int64, expected *rpcPendingCall) bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	pending, ok := c.pending[id]
	if !ok || pending != expected {
		return false
	}
	delete(c.pending, id)
	return true
}

func (c *rpcClient) readLoop() {
	read := readIncomingMessage
	if c.workspaceRPC {
		read = readWorkspaceResponse
	}
	for {
		msg, err := read(c.reader)
		if err != nil {
			c.fail(err)
			return
		}
		if msg.Method != "" {
			if len(msg.ID) == 0 || string(msg.ID) == "null" {
				c.dispatchIncomingNotification(msg)
				continue
			}
			c.startIncomingRequest(msg)
			continue
		}
		if err := c.dispatchResponse(msg); err != nil {
			c.fail(err)
			return
		}
	}
}

func (c *rpcClient) startIncomingRequest(msg rpcIncomingMessage) {
	c.incomingMu.Lock()
	if c.incomingClosed {
		c.incomingMu.Unlock()
		return
	}
	c.incomingWG.Add(1)
	c.incomingMu.Unlock()
	go func() {
		defer c.incomingWG.Done()
		c.dispatchIncomingRequest(msg)
	}()
}

func (c *rpcClient) stopIncomingRequests() {
	if c == nil {
		return
	}
	c.incomingMu.Lock()
	c.incomingClosed = true
	c.incomingMu.Unlock()
}

func (c *rpcClient) waitIncomingRequests() {
	if c == nil {
		return
	}
	c.stopIncomingRequests()
	c.incomingWG.Wait()
}

func (c *rpcClient) dispatchResponse(msg rpcIncomingMessage) error {
	resp, err := incomingResponse(msg)
	if err != nil {
		return err
	}

	c.stateMu.Lock()
	pending := c.pending[resp.ID]
	if pending != nil {
		delete(c.pending, resp.ID)
	}
	nextID := c.nextID
	c.stateMu.Unlock()

	if pending != nil {
		pending.response <- rpcCallResult{response: resp}
		return nil
	}
	if c.workspaceRPC || resp.ID > nextID {
		return errors.Errorf("unexpected rpc response id %d", resp.ID)
	}
	return nil
}

func (c *rpcClient) dispatchIncomingRequest(msg rpcIncomingMessage) {
	ctx, handler, parentMatched, ambiguousParentless := c.hostRequestTarget(msg.ParentID)
	if !hasRPCParentID(msg.ParentID) && msg.Method == BackgroundTaskReleaseMethod {
		// A retained lease release must not borrow an unrelated foreground
		// request's cancellation or run identity.
		c.stateMu.Lock()
		handler = c.host
		c.stateMu.Unlock()
		ctx = hostRequestContext(handler)
		if source, ok := handler.(interface{ backgroundHostContext() context.Context }); ok {
			ctx = source.backgroundHostContext()
		}
	}
	if isPersistentExtensionUIRequest(msg.Method) && !hasRPCParentID(msg.ParentID) {
		if hasExplicitExtensionUIScope(msg.Params) || ambiguousParentless {
			c.stateMu.Lock()
			handler = c.host
			c.stateMu.Unlock()
			ctx = hostRequestContext(handler)
		}
	}
	if msg.Method == "kodelet.tool.update" && !parentMatched {
		handler = invalidToolUpdateParentHandler{}
	}
	if msg.Method == ConversationForkMethod && !parentMatched {
		handler = invalidConversationForkParentHandler{}
	}
	if (msg.Method == BrowserAcquireMethod || msg.Method == BrowserReleaseMethod) && !parentMatched {
		handler = invalidBrowserParentHandler{}
	}
	if err := c.handleIncomingRequest(ctx, msg, handler); err != nil {
		c.fail(err)
	}
}

func (c *rpcClient) dispatchIncomingNotification(msg rpcIncomingMessage) {
	var handler rpcHostRequestHandler
	if len(msg.ParentID) > 0 && string(msg.ParentID) != "null" {
		_, handler, _, _ = c.hostRequestTarget(msg.ParentID)
	} else {
		c.stateMu.Lock()
		handler = c.host
		c.stateMu.Unlock()
	}
	if handler == nil {
		return
	}
	notificationHandler, ok := handler.(rpcNotificationHandler)
	if !ok {
		return
	}
	notificationHandler.HandleRPCNotification(msg.Method, msg.Params)
}

func (c *rpcClient) hostRequestTarget(parentID json.RawMessage) (context.Context, rpcHostRequestHandler, bool, bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	if len(parentID) > 0 && string(parentID) != "null" {
		var id int64
		if err := json.Unmarshal(parentID, &id); err != nil {
			return context.Background(), nil, false, false
		}
		if pending := c.pending[id]; pending != nil {
			return pending.ctx, pending.handler, pending.handler != nil, false
		}
		return context.Background(), nil, false, false
	}

	var selectedID int64
	var selected *rpcPendingCall
	candidates := 0
	for id, pending := range c.pending {
		if pending.handler == nil {
			continue
		}
		candidates++
		if selected == nil || id < selectedID {
			selectedID = id
			selected = pending
		}
	}
	if selected == nil {
		return hostRequestContext(c.host), c.host, false, false
	}
	return selected.ctx, selected.handler, false, candidates > 1
}

func hostRequestContext(handler rpcHostRequestHandler) context.Context {
	if provider, ok := handler.(interface{ hostContext() context.Context }); ok {
		return provider.hostContext()
	}
	return context.Background()
}

type invalidToolUpdateParentHandler struct{}

func (invalidToolUpdateParentHandler) HandleRPCRequest(_ context.Context, _ string, _ json.RawMessage) (any, *rpcError) {
	return nil, &rpcError{Code: -32602, Message: "kodelet.tool.update requires a valid parentId"}
}

type invalidConversationForkParentHandler struct{}

func (invalidConversationForkParentHandler) HandleRPCRequest(_ context.Context, _ string, _ json.RawMessage) (any, *rpcError) {
	return nil, &rpcError{Code: -32602, Message: "kodelet.conversation.fork requires a valid parentId"}
}

func isPersistentExtensionUIRequest(method string) bool {
	switch method {
	case UITranscriptAppendMethod, UIWidgetSetMethod, UIWidgetFrameMethod, UIWidgetRemoveMethod, UISurfaceOpenMethod, UISurfaceFrameMethod, UISurfaceCloseMethod:
		return true
	default:
		return false
	}
}

func hasRPCParentID(parentID json.RawMessage) bool {
	return len(parentID) > 0 && string(parentID) != "null"
}

func (c *rpcClient) fail(err error) {
	c.stopIncomingRequests()
	c.stateMu.Lock()
	if c.terminal != nil {
		c.stateMu.Unlock()
		return
	}
	c.terminal = err
	pending := c.pending
	c.pending = make(map[int64]*rpcPendingCall)
	onFail := c.onFail
	c.stateMu.Unlock()

	for _, call := range pending {
		call.response <- rpcCallResult{err: err}
	}
	if onFail != nil {
		go onFail(err)
	}
}

func (c *rpcClient) handleIncomingRequest(ctx context.Context, msg rpcIncomingMessage, handler rpcHostRequestHandler) error {
	if len(msg.ID) == 0 || string(msg.ID) == "null" {
		return nil
	}

	var response rpcResponse
	response.JSONRPC = "2.0"
	if err := json.Unmarshal(msg.ID, &response.ID); err != nil {
		response.Error = &rpcError{Code: -32600, Message: "invalid request id"}
		return c.writeResponse(response)
	}

	if handler == nil {
		response.Error = &rpcError{Code: -32601, Message: "host request method not found"}
		return c.writeResponse(response)
	}

	result, rpcErr := handler.HandleRPCRequest(ctx, msg.Method, msg.Params)
	if rpcErr != nil {
		response.Error = rpcErr
		return c.writeResponse(response)
	}
	if afterResponse, ok := result.(rpcAfterResponseHandler); ok {
		defer afterResponse.afterRPCResponse()
	}
	if result != nil {
		payload, err := json.Marshal(result)
		if err != nil {
			response.Error = &rpcError{Code: -32603, Message: err.Error()}
			return c.writeResponse(response)
		}
		response.Result = payload
	}
	return c.writeResponse(response)
}

func (c *rpcClient) writeResponse(response rpcResponse) error {
	payload, err := json.Marshal(response)
	if err != nil {
		return errors.Wrap(err, "failed to marshal rpc response")
	}
	return c.writePayload(payload)
}

func (c *rpcClient) cancel(id int64) error {
	return c.notify("$/cancelRequest", cancelRequestParams{ID: id})
}

func (c *rpcClient) notify(method string, params any) error {
	notif := rpcNotification{JSONRPC: "2.0", Method: method, Params: params}
	payload, err := json.Marshal(notif)
	if err != nil {
		return errors.Wrap(err, "failed to marshal rpc notification")
	}
	if err := c.writePayload(payload); err != nil {
		c.fail(err)
		return err
	}
	return nil
}

func (c *rpcClient) writePayload(payload []byte) error {
	if c.workspaceRPC && len(payload) > workspaceRPCMaxBytes {
		return RPCTooLarge
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeFrame(c.writer, payload)
}

func writeFrame(writer io.Writer, payload []byte) error {
	_, err := fmt.Fprintf(writer, "Content-Length: %d\r\n\r\n%s", len(payload), payload)
	return errors.Wrap(err, "failed to write rpc frame")
}

func readResponse(reader *bufio.Reader) (rpcResponse, error) {
	msg, err := readIncomingMessage(reader)
	if err != nil {
		return rpcResponse{}, err
	}
	return incomingResponse(msg)
}

func readIncomingMessage(reader *bufio.Reader) (rpcIncomingMessage, error) {
	payload, err := readFrame(reader)
	if err != nil {
		return rpcIncomingMessage{}, err
	}
	var msg rpcIncomingMessage
	if err := json.Unmarshal(payload, &msg); err != nil {
		return rpcIncomingMessage{}, errors.Wrap(err, "failed to unmarshal rpc response")
	}
	return msg, nil
}

func incomingResponse(msg rpcIncomingMessage) (rpcResponse, error) {
	var resp rpcResponse
	resp.JSONRPC = msg.JSONRPC
	resp.Result = msg.Result
	resp.Error = msg.Error
	if len(msg.ID) == 0 {
		return rpcResponse{}, errors.New("missing rpc response id")
	}
	if err := json.Unmarshal(msg.ID, &resp.ID); err != nil {
		return rpcResponse{}, errors.Wrap(err, "failed to unmarshal rpc response id")
	}
	return resp, nil
}

func readFrame(reader *bufio.Reader) ([]byte, error) {
	return readFrameLimited(reader, 0)
}

func readFrameLimited(reader *bufio.Reader, limit int) ([]byte, error) {
	contentLength := -1
	headerBytes := 0
	for {
		var line string
		var err error
		if limit > 0 {
			var raw []byte
			raw, err = reader.ReadSlice('\n')
			headerBytes += len(raw)
			if errors.Is(err, bufio.ErrBufferFull) || headerBytes > 4096 {
				return nil, RPCTooLarge
			}
			line = string(raw)
		} else {
			line, err = reader.ReadString('\n')
		}
		if err != nil {
			return nil, errors.Wrap(err, "failed to read rpc header")
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			if limit > 0 && contentLength != -1 {
				return nil, RPCFailed
			}
			parsed, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return nil, errors.Wrap(err, "invalid Content-Length header")
			}
			contentLength = parsed
			if limit > 0 && contentLength > limit {
				return nil, RPCTooLarge
			}
		}
	}
	if contentLength < 0 {
		return nil, errors.New("missing Content-Length header")
	}
	payload := make([]byte, contentLength)
	if _, err := io.ReadFull(reader, payload); err != nil {
		return nil, errors.Wrap(err, "failed to read rpc payload")
	}
	return payload, nil
}
