package extensions

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	conversationmeta "github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/jingkaihe/kodelet/pkg/telemetry"
	kodelettools "github.com/jingkaihe/kodelet/pkg/tools"
	conversationtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Process is an extension RPC endpoint backed by a subprocess or session transport.
type Process struct {
	Extension    Extension
	cmd          *exec.Cmd
	client       *rpcClient
	stdin        io.WriteCloser
	stdout       io.ReadCloser
	transport    io.ReadWriteCloser
	attachCancel context.CancelFunc
	config       Config
	workspaceCWD string
	workspaceRPC bool
	runtimeCtx   context.Context
	lifecycleMu  sync.Mutex
	mu           sync.Mutex
	uiMu         sync.RWMutex
	closed       bool
	shutdown     bool
	disabled     bool
	failures     int
	uiHost       ExtensionUIHost
	uiSource     *processExtensionUISource
	host         Host

	queryConversations ConversationQuerier
	stderr             *extensionStderrWriter
}

// recentStderr returns the extension's last plain stderr lines. Read it after
// Close, which waits for the process and its stderr copy to finish.
func (p *Process) recentStderr() string {
	if p == nil {
		return ""
	}
	return p.stderr.recentOutput()
}

// RuntimeCapabilities describes host capabilities available to an extension process.
type RuntimeCapabilities struct {
	BackgroundTasks bool
	// Browser reports local CDP acquisition support, not authorization for a run.
	Browser bool
	// ConversationHierarchy reports negotiated support for explicit child forks.
	ConversationHierarchy bool
	// RemoteProfiles reports negotiated daemon support for profile manifests.
	RemoteProfiles bool
}

type (
	runtimeCapabilitiesContextKey struct{}
	runnerIDContextKey            struct{}
)

// ContextWithRunnerID identifies the runner hosting an extension.
func ContextWithRunnerID(ctx context.Context, runnerID string) context.Context {
	return context.WithValue(ctx, runnerIDContextKey{}, runnerID)
}

// ContextWithRuntimeCapabilities overrides extension runtime capabilities for an execution environment.
func ContextWithRuntimeCapabilities(ctx context.Context, capabilities RuntimeCapabilities) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, runtimeCapabilitiesContextKey{}, capabilities)
}

// RuntimeCapabilitiesFromContext returns runtime capabilities, defaulting to persistent local background tasks.
func RuntimeCapabilitiesFromContext(ctx context.Context) RuntimeCapabilities {
	if ctx != nil {
		if capabilities, ok := ctx.Value(runtimeCapabilitiesContextKey{}).(RuntimeCapabilities); ok {
			return capabilities
		}
	}
	return RuntimeCapabilities{BackgroundTasks: true, ConversationHierarchy: true}
}

var extensionProcessGeneration atomic.Uint64

const (
	workspaceCWDEnvKey         = "KODELET_EXTENSION_WORKSPACE_CWD"
	extensionInitializeTimeout = 3 * time.Minute
	extensionProcessWaitDelay  = time.Second
	maxProcessFailures         = 3
	restartBackoffBase         = 100 * time.Millisecond
	restartBackoffMax          = 2 * time.Second
)

// StartProcess starts an extension subprocess and initializes its JSON-RPC client.
func StartProcess(ctx context.Context, ext Extension, config Config, workspaceCWD string) (*Process, error) {
	return startProcess(ctx, ext, config, workspaceCWD, HostRunner, nil)
}

func startProcess(ctx context.Context, ext Extension, config Config, workspaceCWD string, host Host, query ConversationQuerier) (*Process, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	p := &Process{
		host:         host,
		Extension:    ext,
		config:       config,
		workspaceCWD: workspaceCWD,

		queryConversations: query,
		runtimeCtx:         ctx,
		closed:             true,
	}
	if err := p.start(); err != nil {
		return nil, err
	}
	return p, nil
}

// AttachProcess binds an already connected, nonrestartable session transport.
// The process takes ownership of the transport; callers still invoke Initialize.
func AttachProcess(ctx context.Context, ext Extension, config Config, cwd string, transport io.ReadWriteCloser) (*Process, error) {
	if transport == nil {
		return nil, errors.New("session extension transport is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runtimeCtx, cancel := context.WithCancel(ctx)
	p := &Process{Extension: ext, config: config, workspaceCWD: cwd, runtimeCtx: runtimeCtx, transport: transport, attachCancel: cancel}
	p.bindRPC(transport, transport)
	return p, nil
}

// attachedCallContext ties reverse requests to the callback generation as well
// as their originating operation. Installed subprocess lifetime is unchanged.
func (p *Process) attachedCallContext(ctx context.Context) (context.Context, func()) {
	if p.transport == nil {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.runtimeCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (p *Process) start() error {
	runtimeCtx := p.runtimeCtx
	if runtimeCtx == nil {
		runtimeCtx = context.Background()
	}
	cmd := exec.CommandContext(runtimeCtx, p.Extension.ExecPath)
	cmd.Dir = p.Extension.Dir
	cmd.Env = extensionProcessEnv(p.workspaceCWD)
	// Keep extension diagnostics on the host's configured log sink so a
	// full-screen UI can redirect them without replacing the process stderr.
	if !p.workspaceRPC {
		p.stderr = newExtensionStderrWriter(runtimeCtx, p.Extension.ID, logger.G(runtimeCtx).Logger.Out)
		cmd.Stderr = p.stderr
	}
	osutil.SetProcessGroup(cmd)
	cmd.WaitDelay = extensionProcessWaitDelay

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errors.Wrap(err, "failed to create extension stdin")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errors.Wrap(err, "failed to create extension stdout")
	}
	if err := cmd.Start(); err != nil {
		return errors.Wrap(err, "failed to start extension process")
	}

	p.cmd = cmd
	p.stdin = stdin
	p.stdout = stdout
	p.bindRPC(stdout, stdin)
	return nil
}

func (p *Process) bindRPC(reader io.Reader, writer io.Writer) {
	client := newRPCClient(reader, writer)
	client.setTerminalHandler(func(error) { p.failClientGeneration(client) })
	p.client = client
	p.closed = false
	if p.workspaceRPC {
		client.workspaceRPC = true
		return
	}
	generation := extensionProcessGeneration.Add(1)
	source := &processExtensionUISource{
		process: p,
		client:  client,
		owner:   UIExtensionOwner{ExtensionID: p.Extension.ID, Generation: generation},
	}
	client.setHostRequestHandler(source)
	p.uiSource = source
}

func extensionProcessEnv(workspaceCWD string) []string {
	env := os.Environ()
	if strings.TrimSpace(workspaceCWD) == "" {
		return env
	}
	entry := workspaceCWDEnvKey + "=" + workspaceCWD
	for i, existing := range env {
		if strings.HasPrefix(existing, workspaceCWDEnvKey+"=") {
			env[i] = entry
			return env
		}
	}
	return append(env, entry)
}

func (p *Process) ensureRunning(ctx context.Context) error {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	p.mu.Lock()

	if p.disabled {
		p.mu.Unlock()
		return errors.Errorf("extension %s disabled after repeated failures", p.Extension.ID)
	}
	if p.shutdown {
		p.mu.Unlock()
		return errors.Errorf("extension %s is shut down", p.Extension.ID)
	}
	if !p.closed {
		p.mu.Unlock()
		return nil
	}
	if p.transport != nil {
		p.mu.Unlock()
		return errors.Errorf("session extension %s is disconnected; explicit reattachment is required", p.Extension.ID)
	}

	backoff := restartBackoffBase
	for range max(0, p.failures-1) {
		backoff *= 2
		if backoff >= restartBackoffMax {
			backoff = restartBackoffMax
			break
		}
	}
	if backoff > restartBackoffMax {
		backoff = restartBackoffMax
	}
	if backoff > 0 {
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			p.mu.Unlock()
			return ctx.Err()
		case <-timer.C:
		}
	}

	if err := p.start(); err != nil {
		p.recordFailureLocked()
		p.mu.Unlock()
		return err
	}
	client := p.client
	source := p.uiSource
	cwd := p.workspaceCWD
	p.mu.Unlock()

	initCtx, cancel := context.WithTimeout(ctx, extensionInitializeTimeout)
	_, err := p.initialize(initCtx, cwd, client, source)
	cancel()

	p.mu.Lock()
	if err != nil {
		var closedClient *rpcClient
		if p.client == client && !p.closed {
			closedClient, _ = p.closeProcessLocked()
			p.recordFailureLocked()
		}
		p.mu.Unlock()
		closedClient.waitIncomingRequests()
		return err
	}
	if p.client == client && !p.closed {
		p.failures = 0
	}
	p.mu.Unlock()
	return nil
}

func (p *Process) recordFailureLocked() {
	if p.shutdown || p.disabled {
		return
	}
	p.failures++
	if p.failures >= maxProcessFailures {
		p.disabled = true
	}
}

// Initialize initializes the extension process and returns its registrations.
func (p *Process) Initialize(ctx context.Context, cwd string) (*InitializeResult, error) {
	ctx, cancel := p.attachedCallContext(ctx)
	defer cancel()
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	p.mu.Lock()
	p.workspaceCWD = cwd
	client := p.client
	source := p.uiSource
	p.mu.Unlock()
	return p.initialize(ctx, cwd, client, source)
}

func (p *Process) initialize(ctx context.Context, cwd string, client *rpcClient, source *processExtensionUISource) (*InitializeResult, error) {
	if p.transport != nil {
		capabilities := RuntimeCapabilitiesFromContext(ctx)
		capabilities.BackgroundTasks = false
		capabilities.Browser = false
		ctx = ContextWithRuntimeCapabilities(ctx, capabilities)
	}
	if source != nil {
		source.setHostContext(ctx)
	}
	uiHost, hasExtensionUI := ExtensionUIHostFromContext(ctx)
	if hasExtensionUI {
		p.uiMu.Lock()
		p.uiHost = uiHost
		p.uiMu.Unlock()
	}
	p.uiMu.RLock()
	activeUIHost := p.uiHost
	hasExtensionUI = activeUIHost != nil
	_, hasExtensionTranscript := activeUIHost.(ExtensionUITranscriptHost)
	p.uiMu.RUnlock()
	hasExtensionWidgets := hasExtensionUI
	hasExtensionSurfaces := hasExtensionUI
	if capabilityProvider, ok := activeUIHost.(ExtensionUIHostCapabilityProvider); ok {
		capabilities := capabilityProvider.ExtensionUIHostCapabilities(ctx)
		hasExtensionWidgets = capabilities.Widgets
		hasExtensionSurfaces = capabilities.Surfaces
		hasExtensionTranscript = capabilities.Transcript
	}
	runtimeCapabilities := RuntimeCapabilitiesFromContext(ctx)
	runnerID, _ := ctx.Value(runnerIDContextKey{}).(string)

	config := p.config.Config[strings.ToLower(p.Extension.ID)]
	params, err := p.Extension.initializeParams(cwd, runnerID, config)
	if err != nil {
		return nil, err
	}
	params.Capabilities = map[string]any{
		"tools":       true,
		"toolUpdates": true,
		"commands":    true,
		"profiles": map[string]any{
			"remote": runtimeCapabilities.RemoteProfiles,
		},
		"runtime": map[string]any{
			"backgroundTasks": runtimeCapabilities.BackgroundTasks,
		},
		"shortcuts": map[string]any{
			"submit": true,
		},
		"conversations": map[string]any{
			"fork":      true,
			"hierarchy": runtimeCapabilities.ConversationHierarchy,
		},
		"ui": map[string]any{
			"input":      true,
			"confirm":    true,
			"select":     true,
			"notify":     true,
			"widgets":    hasExtensionWidgets,
			"surfaces":   hasExtensionSurfaces,
			"transcript": hasExtensionTranscript,
		},
		"events": []string{
			"session.start",
			"resources.discover",
			"user.message",
			"agent.init",
			"agent.start",
			"turn.start",
			"tool.call",
			"tool.update",
			"tool.result",
			"turn.end",
			"agent.end",
			"agent.finished",
			"session.end",
		},
	}

	if p.host == HostDaemon {
		params.Extension.Host = HostDaemon
		params.Capabilities = daemonCapabilities()
	} else if runtimeCapabilities.Browser {
		params.Capabilities["browser"] = map[string]any{"version": 1}
	}
	var result InitializeResult
	if client == nil || source == nil {
		return nil, errors.Errorf("extension %s is not running", p.Extension.ID)
	}
	if err := client.callWithHostHandler(ctx, "extension.initialize", params, &result, source); err != nil {
		return nil, err
	}
	return &result, nil
}

// Each host supplies its own trusted configuration and capabilities.
func (e Extension) initializeParams(cwd, runnerID string, config map[string]any) (initializeParams, error) {
	dir, err := extensionDataDir(e.ID)
	if err != nil {
		return initializeParams{}, err
	}
	if config == nil {
		config = map[string]any{}
	}
	return initializeParams{
		ProtocolVersion: protocolVersion,
		Kodelet:         map[string]any{"version": "dev"},
		Extension: initializeExtensionInfo{
			ID:       e.ID,
			RunnerID: runnerID,
			CWD:      cwd,
			DataDir:  dir,
			Config:   config,
		},
	}, nil
}

func extensionDataDir(extensionID string) (string, error) {
	basePath, err := conversationtypes.GetDefaultBasePath()
	if err == nil {
		basePath = osutil.CanonicalizePath(basePath)
	} else if home, homeErr := os.UserHomeDir(); homeErr == nil {
		basePath = osutil.CanonicalizePath(filepath.Join(home, ".kodelet"))
	} else {
		return "", errors.Wrap(err, "failed to resolve extension data directory")
	}
	dataDir := filepath.Join(basePath, "extensions", "data", safeDataDirName(extensionID))
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", errors.Wrap(err, "failed to create extension data directory")
	}
	return osutil.CanonicalizePath(dataDir), nil
}

func safeDataDirName(extensionID string) string {
	extensionID = strings.TrimSpace(extensionID)
	if extensionID == "" {
		return "extension"
	}
	var builder strings.Builder
	for _, char := range extensionID {
		switch {
		case char >= 'a' && char <= 'z':
			builder.WriteRune(char)
		case char >= 'A' && char <= 'Z':
			builder.WriteRune(char)
		case char >= '0' && char <= '9':
			builder.WriteRune(char)
		case char == '.', char == '-', char == '_', char == '@':
			builder.WriteRune(char)
		default:
			builder.WriteRune('_')
		}
	}
	name := strings.Trim(builder.String(), "._")
	if name == "" {
		return "extension"
	}
	return name
}

// ExecuteTool invokes an extension-provided tool.
func (p *Process) ExecuteTool(ctx context.Context, name string, input json.RawMessage, callContext ExtensionCallContext) (*ToolExecutionResult, error) {
	return p.executeTool(ctx, name, input, callContext, nil)
}

// ExecuteToolStreaming invokes an extension-provided tool and forwards transient updates.
func (p *Process) ExecuteToolStreaming(ctx context.Context, name string, input json.RawMessage, callContext ExtensionCallContext, onUpdate func(ToolExecutionResult)) (*ToolExecutionResult, error) {
	return p.executeTool(ctx, name, input, callContext, onUpdate)
}

func (p *Process) executeTool(ctx context.Context, name string, input json.RawMessage, callContext ExtensionCallContext, onUpdate func(ToolExecutionResult)) (*ToolExecutionResult, error) {
	ctx, cancel := p.attachedCallContext(ctx)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		return nil, err
	}
	client, source := p.rpcSession()
	if client == nil || source == nil {
		return nil, errors.Errorf("extension %s is not running", p.Extension.ID)
	}

	callContext = extensionCallContextWithUIScope(ctx, callContext)
	params := executeToolParams{Name: name, Input: input, Context: callContext}
	var result ToolExecutionResult
	handler := toolExecutionHostHandler{
		source:      source,
		onUpdate:    onUpdate,
		extensionID: p.Extension.ID,
		toolName:    name,
	}
	if acquire := BrowserAcquirerFromContext(ctx); p.transport == nil && acquire != nil {
		handler.browser = newBrowserToolCall(ctx, acquire)
		defer handler.browser.close()
	}
	if err := client.callWithHostHandler(ctx, "extension.tool.execute", params, &result, handler); err != nil {
		if handler.browser != nil {
			handler.browser.close()
		}
		if shouldRestartAfterCallError(err) {
			p.failClientGeneration(client)
		}
		return nil, err
	}
	return &result, nil
}

type toolExecutionHostHandler struct {
	source      *processExtensionUISource
	onUpdate    func(ToolExecutionResult)
	extensionID string
	toolName    string
	browser     *browserToolCall
}

func (h toolExecutionHostHandler) HandleRPCRequest(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	if h.source != nil && h.source.process.host == HostDaemon && method != "kodelet.tool.update" {
		return h.source.process.handleDaemonRequest(ctx, method, params)
	}
	if method == BrowserAcquireMethod || method == BrowserReleaseMethod {
		return h.browser.request(method, params)
	}
	if method == ConversationForkMethod {
		var forkParams conversationForkParams
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &forkParams); err != nil {
				return nil, &rpcError{Code: -32602, Message: err.Error()}
			}
		}
		if forkParams.AsChild && !RuntimeCapabilitiesFromContext(ctx).ConversationHierarchy {
			return nil, &rpcError{Code: conversationForkUnavailableCode, Message: "conversation hierarchy is unavailable; upgrade the daemon and runner"}
		}
		toolContext := kodelettools.ToolContextFromContext(ctx)
		forker, ok := toolContext.MetadataStore.(llmtypes.ConversationForker)
		if !ok {
			return nil, &rpcError{Code: conversationForkUnavailableCode, Message: "live conversation forking is unavailable for this tool call"}
		}
		if strings.TrimSpace(h.extensionID) != "" && strings.TrimSpace(h.toolName) != "" {
			ctx = conversationtypes.ContextWithConversationForkInitiator(ctx, conversationtypes.ConversationForkInitiator{
				Type:        conversationtypes.ConversationForkInitiatorTypeExtensionTool,
				ExtensionID: h.extensionID,
				ToolName:    h.toolName,
			})
		}
		ctx = conversationmeta.ContextWithConversationForkName(ctx, forkParams.Name)
		ctx = conversationtypes.ContextWithConversationForkAsChild(ctx, forkParams.AsChild)
		conversationID, err := forker.ForkConversation(ctx)
		if err != nil {
			if errors.Is(err, llmtypes.ErrConversationForkUnavailable) {
				return nil, &rpcError{Code: conversationForkUnavailableCode, Message: err.Error()}
			}
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		if strings.TrimSpace(conversationID) == "" {
			return nil, &rpcError{Code: -32000, Message: "live conversation fork returned an empty conversation ID"}
		}
		return conversationForkResult{ConversationID: conversationID}, nil
	}

	if method != "kodelet.tool.update" {
		return h.source.HandleRPCRequest(ctx, method, params)
	}

	var update ToolExecutionResult
	if err := json.Unmarshal(params, &update); err != nil {
		return nil, &rpcError{Code: -32602, Message: err.Error()}
	}
	if h.onUpdate != nil {
		h.onUpdate(update)
	}
	return map[string]any{"accepted": true}, nil
}

// ExecuteCommand invokes an extension-provided command over JSON-RPC.
func (p *Process) ExecuteCommand(ctx context.Context, name string, input map[string]any, invocation CommandInvocation, callContext ExtensionCallContext) (*CommandResult, error) {
	ctx, cancel := p.attachedCallContext(ctx)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		return nil, err
	}
	client, source := p.rpcSession()
	if client == nil || source == nil {
		return nil, errors.Errorf("extension %s is not running", p.Extension.ID)
	}

	callContext = extensionCallContextWithUIScope(ctx, callContext)
	params := executeCommandParams{Name: name, Input: input, Invocation: invocation, Context: callContext}
	var result CommandResult
	if err := client.callWithHostHandler(ctx, "extension.command.execute", params, &result, source); err != nil {
		if shouldRestartAfterCallError(err) {
			p.failClientGeneration(client)
		}
		return nil, err
	}
	return &result, nil
}

// ExecuteShortcut invokes an extension-provided keyboard shortcut over JSON-RPC.
func (p *Process) ExecuteShortcut(ctx context.Context, key string, callContext ExtensionCallContext) error {
	result, err := p.ExecuteShortcutWithResult(ctx, key, callContext)
	if err != nil {
		return err
	}
	if result != nil {
		return errors.New("extension shortcut returned a host action; use ExecuteShortcutWithResult")
	}
	return nil
}

// ExecuteShortcutWithResult invokes an extension-provided keyboard shortcut
// and returns its optional host action.
func (p *Process) ExecuteShortcutWithResult(ctx context.Context, key string, callContext ExtensionCallContext) (*ShortcutResult, error) {
	ctx, cancel := p.attachedCallContext(ctx)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		return nil, err
	}
	client, source := p.rpcSession()
	if client == nil || source == nil {
		return nil, errors.Errorf("extension %s is not running", p.Extension.ID)
	}

	callContext = extensionCallContextWithUIScope(ctx, callContext)
	params := executeShortcutParams{Key: key, Context: callContext}
	var result *ShortcutResult
	if err := client.callWithHostHandler(ctx, "extension.shortcut.execute", params, &result, source); err != nil {
		if shouldRestartAfterCallError(err) {
			p.failClientGeneration(client)
		}
		return nil, err
	}
	return result, nil
}

// HandleEvent invokes an extension event handler.
func (p *Process) HandleEvent(ctx context.Context, eventID string, eventName string, payload any, callContext ExtensionCallContext) (result *EventResult, err error) {
	ctx, cancel := p.attachedCallContext(ctx)
	defer cancel()
	// Cleanup must never restart a failed generation merely to notify it that
	// its session ended. Ordinary events retain their existing restart policy.
	client, source := p.rpcSession()
	if eventName == EventSessionEnd && (client == nil || source == nil) {
		return &EventResult{}, nil
	}

	ctx, span := telemetry.Tracer("kodelet.extensions").Start(ctx, "extension "+p.Extension.ID+" "+eventName,
		trace.WithAttributes(
			attribute.String("kodelet.extension.id", p.Extension.ID),
			attribute.String("kodelet.extension.event", eventName),
		),
	)
	defer func() {
		telemetry.RecordSpanError(span, err)
		span.End()
	}()

	if eventName != EventSessionEnd {
		if err := p.ensureRunning(ctx); err != nil {
			return nil, err
		}
		client, source = p.rpcSession()
	}
	if client == nil || source == nil {
		return nil, errors.Errorf("extension %s is not running", p.Extension.ID)
	}

	callContext = extensionCallContextWithUIScope(ctx, callContext)
	params := eventParams{ID: eventID, Event: eventName, Context: callContext, Payload: payload}
	result = &EventResult{}
	if err := client.callWithHostHandler(ctx, "extension.event.handle", params, result, source); err != nil {
		if shouldRestartAfterCallError(err) {
			p.failClientGeneration(client)
		}
		return nil, err
	}
	if span.IsRecording() && (eventName == EventToolUpdate || eventName == EventToolResult) && len(result.Output) > 0 {
		// The runtime applies output validation and its existing fail-open/closed
		// policy after this call. Reflect invalid output without changing that policy.
		var output tooltypes.StructuredToolResult
		telemetry.RecordSpanError(span, json.Unmarshal(result.Output, &output))
	}
	return result, nil
}

func extensionCallContextWithUIScope(ctx context.Context, callContext ExtensionCallContext) ExtensionCallContext {
	if strings.TrimSpace(callContext.UIScopeID) == "" {
		callContext.UIScopeID = ExtensionUIScopeFromContext(ctx)
	}
	return callContext
}

func (p *Process) HandleRPCRequest(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	_, source := p.rpcSession()
	return p.handleRPCRequest(ctx, source, method, params)
}

func (p *Process) handleRPCRequest(ctx context.Context, source UIExtensionSource, method string, params json.RawMessage) (any, *rpcError) {
	if p.host == HostDaemon {
		return nil, &rpcError{Code: -32601, Message: "daemon extensions may make requests only during a tool call"}
	}
	if p.transport != nil {
		capabilities := RuntimeCapabilitiesFromContext(ctx)
		capabilities.BackgroundTasks = false
		ctx = ContextWithRuntimeCapabilities(ctx, capabilities)
	}
	if isPersistentExtensionUIRequest(method) && !hasExplicitExtensionUIScope(params) {
		ctx = ContextWithExtensionUIImplicitScope(ctx)
	}
	switch method {
	case BackgroundTaskAcquireMethod:
		if !RuntimeCapabilitiesFromContext(ctx).BackgroundTasks {
			return nil, &rpcError{Code: -32000, Message: "extension background tasks are not available"}
		}
		var request BackgroundTaskAcquireRequest
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &request); err != nil {
				return nil, &rpcError{Code: -32602, Message: err.Error()}
			}
		}
		host, ok := BackgroundTaskHostFromContext(ctx)
		if !ok {
			return BackgroundTaskAcquireResponse{}, nil
		}
		response, err := host.AcquireBackgroundTask(ctx, source, request)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		return response, nil
	case BackgroundTaskReleaseMethod:
		if !RuntimeCapabilitiesFromContext(ctx).BackgroundTasks {
			return nil, &rpcError{Code: -32000, Message: "extension background tasks are not available"}
		}
		var request BackgroundTaskReleaseRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		host, ok := BackgroundTaskHostFromContext(ctx)
		if !ok {
			return BackgroundTaskReleaseResponse{Released: true}, nil
		}
		response, err := host.ReleaseBackgroundTask(ctx, source, request)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		return response, nil
	case UIWidgetSetMethod:
		var request UIWidgetSetRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		return p.handleExtensionUIRequest(func(host ExtensionUIHost) (UIFrameResponse, error) {
			return host.SetWidget(ctx, source, request)
		})
	case UIWidgetFrameMethod:
		var request UIWidgetFrameRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		return p.handleExtensionUIRequest(func(host ExtensionUIHost) (UIFrameResponse, error) {
			return host.UpdateWidget(ctx, source, request)
		})
	case UIWidgetRemoveMethod:
		var request UIWidgetRemoveRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		return p.handleExtensionUIRequest(func(host ExtensionUIHost) (UIFrameResponse, error) {
			return host.RemoveWidget(ctx, source, request)
		})
	case UITranscriptAppendMethod:
		var request UITranscriptAppendRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		p.uiMu.RLock()
		host, ok := p.uiHost.(ExtensionUITranscriptHost)
		p.uiMu.RUnlock()
		if !ok {
			return UITranscriptAppendResponse{Reason: "extension transcript is not available"}, nil
		}
		response, err := host.AppendTranscript(ctx, source, request)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		return response, nil
	case UISurfaceOpenMethod:
		var request UISurfaceOpenRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		return p.handleExtensionUIRequest(func(host ExtensionUIHost) (UIFrameResponse, error) {
			return host.OpenSurface(ctx, source, request)
		})
	case UISurfaceFrameMethod:
		var request UISurfaceFrameRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		return p.handleExtensionUIRequest(func(host ExtensionUIHost) (UIFrameResponse, error) {
			return host.UpdateSurface(ctx, source, request)
		})
	case UISurfaceCloseMethod:
		var request UISurfaceCloseRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		return p.handleExtensionUIRequest(func(host ExtensionUIHost) (UIFrameResponse, error) {
			return host.CloseSurface(ctx, source, request)
		})
	case "kodelet.ui.input":
		var request UIInputRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if request.ID == "" {
			request.ID = NewUIInputRequestID()
		}
		broker, ok := UIInputBrokerFromContext(ctx)
		if !ok {
			return UIInputResponse{Status: UIInputStatusUnavailable, Reason: "ui input is not available"}, nil
		}
		response, err := broker.Input(ctx, request)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		if response.Status == "" {
			response.Status = UIInputStatusDismissed
		}
		return response, nil
	case "kodelet.ui.confirm":
		var request UIConfirmRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if request.ID == "" {
			request.ID = NewUIInputRequestID()
		}
		broker, ok := UIConfirmBrokerFromContext(ctx)
		if !ok {
			return UIInputResponse{Status: UIInputStatusUnavailable, Reason: "ui confirm is not available"}, nil
		}
		response, err := broker.Confirm(ctx, request)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		if response.Status == "" {
			response.Status = UIInputStatusDismissed
		}
		return response, nil
	case "kodelet.ui.select":
		var request UISelectRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if request.ID == "" {
			request.ID = NewUIInputRequestID()
		}
		broker, ok := UISelectBrokerFromContext(ctx)
		if !ok {
			return UIInputResponse{Status: UIInputStatusUnavailable, Reason: "ui select is not available"}, nil
		}
		response, err := broker.Select(ctx, request)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		if response.Status == "" {
			response.Status = UIInputStatusDismissed
		}
		return response, nil
	case "kodelet.ui.notify":
		var request UINotifyRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		broker, ok := UINotifyBrokerFromContext(ctx)
		if !ok {
			return UIInputResponse{Status: UIInputStatusUnavailable, Reason: "ui notify is not available"}, nil
		}
		response, err := broker.Notify(ctx, request)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		if response.Status == "" {
			response.Status = UIInputStatusSubmitted
		}
		return response, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "host request method not found"}
	}
}

func (p *Process) handleRPCNotification(source UIExtensionSource, method string, params json.RawMessage) {
	switch method {
	case UIWidgetFrameMethod, UISurfaceFrameMethod:
		ctx := context.Background()
		if processSource, ok := source.(*processExtensionUISource); ok {
			ctx = processSource.hostContext()
		}
		_, _ = p.handleRPCRequest(ctx, source, method, params)
	}
}

func (p *Process) handleExtensionUIRequest(handle func(ExtensionUIHost) (UIFrameResponse, error)) (any, *rpcError) {
	p.uiMu.RLock()
	host := p.uiHost
	p.uiMu.RUnlock()
	if host == nil {
		return UIFrameResponse{Reason: "extension UI is not available"}, nil
	}
	response, err := handle(host)
	if err != nil {
		return nil, &rpcError{Code: -32000, Message: err.Error()}
	}
	return response, nil
}

func (p *Process) rpcSession() (*rpcClient, *processExtensionUISource) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.disabled || p.shutdown {
		return nil, nil
	}
	return p.client, p.uiSource
}

type processExtensionUISource struct {
	process          *Process
	client           *rpcClient
	owner            UIExtensionOwner
	hostCtxMu        sync.RWMutex
	hostCtx          context.Context
	hostCancel       context.CancelFunc
	backgroundCtx    context.Context
	backgroundCancel context.CancelFunc
	notifyMu         sync.Mutex
	notify           map[string]*orderedExtensionUINotifications
	notifyLifecycles map[string]uint64
}

func (s *processExtensionUISource) setHostContext(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	hostCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.hostCtxMu.Lock()
	if s.backgroundCtx == nil {
		s.backgroundCtx, s.backgroundCancel = context.WithCancel(context.WithoutCancel(ctx))
	}
	previousCancel := s.hostCancel
	s.hostCtx = hostCtx
	s.hostCancel = cancel
	s.hostCtxMu.Unlock()
	if previousCancel != nil {
		previousCancel()
	}
}

// Background lease releases outlive individual run contexts and reinitialization,
// but never the authenticated extension process generation.
func (s *processExtensionUISource) backgroundHostContext() context.Context {
	s.hostCtxMu.RLock()
	defer s.hostCtxMu.RUnlock()
	if s.backgroundCtx == nil {
		return context.Background()
	}
	return s.backgroundCtx
}

func (s *processExtensionUISource) hostContext() context.Context {
	if s == nil {
		return context.Background()
	}
	s.hostCtxMu.RLock()
	ctx := s.hostCtx
	s.hostCtxMu.RUnlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (s *processExtensionUISource) cancelHostContext() {
	if s == nil {
		return
	}
	s.hostCtxMu.Lock()
	cancel := s.hostCancel
	backgroundCancel := s.backgroundCancel
	s.backgroundCancel = nil
	s.backgroundCtx = nil
	s.hostCancel = nil
	s.hostCtx = nil
	s.hostCtxMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if backgroundCancel != nil {
		backgroundCancel()
	}
}

type orderedExtensionUINotifications struct {
	next    uint64
	sending bool
	pending map[uint64]extensionUINotification
}

type extensionUINotification struct {
	method string
	params any
}

func (s *processExtensionUISource) HandleRPCRequest(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	if !s.current() {
		return nil, &rpcError{Code: -32000, Message: "extension process generation is no longer active"}
	}
	ctx = ContextWithUIExtensionOwner(ctx, s.owner)
	return s.process.handleRPCRequest(ctx, s, method, params)
}

func (s *processExtensionUISource) HandleRPCNotification(method string, params json.RawMessage) {
	if s.current() {
		s.process.handleRPCNotification(s, method, params)
	}
}

func (s *processExtensionUISource) ExtensionUIOwner() UIExtensionOwner {
	if s == nil {
		return UIExtensionOwner{}
	}
	return s.owner
}

func (s *processExtensionUISource) NotifyExtensionUI(_ context.Context, method string, params any) error {
	return s.notifyExtensionUI(method, params, 0, false)
}

// NotifyExtensionUISurfaceEvent sends an event only if its surface lifecycle is current.
func (s *processExtensionUISource) NotifyExtensionUISurfaceEvent(_ context.Context, lifecycle uint64, method string, params any) error {
	return s.notifyExtensionUI(method, params, lifecycle, true)
}

func (s *processExtensionUISource) notifyExtensionUI(method string, params any, lifecycle uint64, lifecycleScoped bool) error {
	if !s.current() {
		return errors.New("extension process generation is no longer active")
	}
	key, sequence, ordered := extensionUIEventSequence(method, params)
	if !ordered {
		return s.client.notify(method, params)
	}

	s.notifyMu.Lock()
	if lifecycleScoped && (s.notifyLifecycles == nil || s.notifyLifecycles[key] != lifecycle) {
		s.notifyMu.Unlock()
		return nil
	}
	if s.notify == nil {
		s.notify = map[string]*orderedExtensionUINotifications{}
	}
	state := s.notify[key]
	if state == nil {
		state = &orderedExtensionUINotifications{next: 1, pending: map[uint64]extensionUINotification{}}
		s.notify[key] = state
	}
	if sequence < state.next {
		s.notifyMu.Unlock()
		return nil
	}
	if _, exists := state.pending[sequence]; !exists {
		state.pending[sequence] = extensionUINotification{method: method, params: params}
	}
	_, ready := state.pending[state.next]
	start := !state.sending && ready
	if start {
		state.sending = true
	}
	s.notifyMu.Unlock()
	if start {
		go s.sendOrderedExtensionUINotifications(key)
	}
	return nil
}

func (s *processExtensionUISource) sendOrderedExtensionUINotifications(key string) {
	for {
		s.notifyMu.Lock()
		state := s.notify[key]
		if state == nil {
			s.notifyMu.Unlock()
			return
		}
		notification, ok := state.pending[state.next]
		if !ok {
			state.sending = false
			s.notifyMu.Unlock()
			return
		}
		delete(state.pending, state.next)
		state.next++
		if !s.current() {
			state.sending = false
			s.notifyMu.Unlock()
			return
		}
		if err := s.client.notify(notification.method, notification.params); err != nil {
			state.sending = false
			s.notifyMu.Unlock()
			return
		}
		s.notifyMu.Unlock()
	}
}

// PrepareUISurfaceEventLifecycle resets event ordering for an accepted lifecycle.
func (s *processExtensionUISource) PrepareUISurfaceEventLifecycle(scopeID, id string, lifecycle uint64) {
	if s == nil || strings.TrimSpace(id) == "" || lifecycle == 0 {
		return
	}
	key := extensionUISurfaceEventKey(scopeID, id)
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	if s.notify != nil {
		delete(s.notify, key)
	}
	if s.notifyLifecycles == nil {
		s.notifyLifecycles = map[string]uint64{}
	}
	s.notifyLifecycles[key] = lifecycle
}

func extensionUIEventSequence(method string, params any) (string, uint64, bool) {
	switch method {
	case UISurfaceInputMethod:
		switch value := params.(type) {
		case UISurfaceInputNotification:
			return extensionUISurfaceEventKey(value.ScopeID, value.ID), value.Sequence, value.ID != "" && value.Sequence > 0
		case *UISurfaceInputNotification:
			if value != nil {
				return extensionUISurfaceEventKey(value.ScopeID, value.ID), value.Sequence, value.ID != "" && value.Sequence > 0
			}
		}
	case UISurfaceResizeMethod:
		switch value := params.(type) {
		case UISurfaceResizeNotification:
			return extensionUISurfaceEventKey(value.ScopeID, value.ID), value.Sequence, value.ID != "" && value.Sequence > 0
		case *UISurfaceResizeNotification:
			if value != nil {
				return extensionUISurfaceEventKey(value.ScopeID, value.ID), value.Sequence, value.ID != "" && value.Sequence > 0
			}
		}
	}
	return "", 0, false
}

func extensionUISurfaceEventKey(scopeID, id string) string {
	return strings.TrimSpace(scopeID) + "\x00" + id
}

func (s *processExtensionUISource) current() bool {
	if s == nil || s.process == nil || s.client == nil {
		return false
	}
	p := s.process
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.closed && !p.disabled && !p.shutdown && p.client == s.client && p.uiSource == s
}

func shouldRestartAfterCallError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return !strings.Contains(err.Error(), "extension rpc error")
}

func (p *Process) failClientGeneration(failedClient *rpcClient) {
	p.mu.Lock()
	if p.closed || p.shutdown || p.disabled || p.client != failedClient {
		p.mu.Unlock()
		return
	}
	closedClient, _ := p.closeProcessLocked()
	// A failed call means this process generation is no longer usable even if
	// it disappeared before cmd/process state was fully populated.
	p.recordFailureLocked()
	p.mu.Unlock()
	closedClient.waitIncomingRequests()
}

// Close terminates the extension process.
func (p *Process) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	p.shutdown = true
	closedClient, err := p.closeProcessLocked()
	p.mu.Unlock()
	closedClient.waitIncomingRequests()
	return err
}

func (p *Process) closeProcessLocked() (*rpcClient, error) {
	client := p.client
	var backgroundHost BackgroundTaskHost
	if p.uiSource != nil {
		backgroundHost, _ = BackgroundTaskHostFromContext(p.uiSource.hostContext())
	}
	if p.uiSource != nil {
		p.uiSource.cancelHostContext()
	}
	client.stopIncomingRequests()
	if p.closed {
		return client, nil
	}
	p.closed = true
	owner := UIExtensionOwner{}
	if p.uiSource != nil {
		owner = p.uiSource.owner
	}
	p.uiMu.RLock()
	uiHost := p.uiHost
	p.uiMu.RUnlock()
	if uiHost != nil && owner.Generation != 0 {
		uiHost.CleanupExtensionUI(owner)
	}
	if backgroundHost != nil && owner.Generation != 0 {
		backgroundHost.CleanupBackgroundTasks(owner)
	}
	if p.transport != nil {
		// Also fail calls when no reader has started yet. Closing the transport
		// must unblock both reads and writes without waiting for remote execution.
		p.attachCancel()
		client.fail(io.ErrClosedPipe)
		return client, p.transport.Close()
	}
	if p.cmd == nil || p.cmd.Process == nil {
		return client, nil
	}
	forceKillErr := osutil.ForceKillProcessGroup(p.cmd)
	if forceKillErr != nil {
		if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return client, errors.Wrapf(forceKillErr, "failed to force kill extension process group; direct process kill also failed: %v", err)
		}
	}
	_ = p.stdin.Close()
	_ = p.stdout.Close()
	err := p.cmd.Wait()
	if forceKillErr != nil {
		return client, errors.Wrap(forceKillErr, "failed to force kill extension process group")
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return client, nil
	}
	if err != nil && strings.Contains(err.Error(), "process already finished") {
		return client, nil
	}
	return client, err
}
