package extensions

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/jingkaihe/kodelet/pkg/logger"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

// ConversationQueryMethod runs one read-only query on the event log of saved
// conversations. Only daemon extensions may call it, and only during a tool call.
const ConversationQueryMethod = "kodelet.conversations.query"

const daemonRestartInterval = 15 * time.Second

// ConversationQuerier answers ConversationQueryMethod.
type ConversationQuerier func(context.Context, convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error)

var errRunsElsewhere = errors.New("the extension declares another host")

// checkHost settles where an extension runs, and rejects one that this
// runtime's host cannot serve.
func (r *Runtime) checkHost(result *InitializeResult) error {
	if result.Host == "" {
		result.Host = HostRunner
	}
	if result.Host != HostRunner && result.Host != HostDaemon {
		return errors.Errorf("unknown extension host %q; use %q or %q", result.Host, HostRunner, HostDaemon)
	}
	if result.Host != r.host {
		return errRunsElsewhere
	}
	if r.host == HostDaemon && len(result.Commands)+len(result.Subscriptions)+len(result.PanelTemplates)+len(result.Profiles)+len(result.Shortcuts) > 0 {
		return errors.New("daemon extensions can register only tools, not commands, events, panel templates, profiles or shortcuts")
	}
	return nil
}

// DaemonExtensions runs installed extensions that belong to the daemon. Unlike a
// runner's, they serve every conversation and are kept running.
type DaemonExtensions struct {
	ctx       context.Context
	cancel    context.CancelFunc
	load      func() (Config, error)
	query     ConversationQuerier
	reloading sync.Mutex
	retiring  sync.WaitGroup // Replaced runtimes whose calls have not finished.

	mu      sync.RWMutex
	current *Runtime
}

// NewDaemonExtensions starts the installed extensions without waiting for them.
// load returns the current settings.
func NewDaemonExtensions(ctx context.Context, query ConversationQuerier, load func() (Config, error)) (*DaemonExtensions, error) {
	d := &DaemonExtensions{query: query, load: load}
	d.ctx, d.cancel = context.WithCancel(ctx)
	var err error
	if d.current, err = d.start(); err != nil {
		d.cancel()
		return nil, err
	}
	return d, nil
}

func (d *DaemonExtensions) start() (*Runtime, error) {
	config, err := d.load()
	if err != nil {
		return nil, err
	}
	return newDaemonRuntime(d.ctx, config, d.query)
}

// Reload replaces every extension with a fresh copy, or none if one of them
// fails. Calls in progress finish on the old copies.
func (d *DaemonExtensions) Reload(ctx context.Context) error {
	if d == nil {
		return nil
	}
	d.reloading.Lock()
	defer d.reloading.Unlock()
	next, err := d.start()
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, next.cancelStarting)
	next.starting.Wait()
	stop()
	previous := d.runtime()
	if err := stderrors.Join(ctx.Err(), d.ctx.Err(), reloadFailures(previous, next)); err != nil {
		_ = next.Close()
		return err
	}
	d.mu.Lock()
	d.current = next
	d.mu.Unlock()
	d.retiring.Go(func() {
		finished := make(chan struct{})
		go func() {
			previous.calls.Wait()
			close(finished)
		}()
		select {
		case <-finished:
		case <-d.ctx.Done():
		}
		_ = previous.Close()
	})
	return nil
}

// reloadFailures ignores extensions that never said they belong to the daemon.
// The runner reports those.
func reloadFailures(previous, next *Runtime) error {
	served := map[string]bool{}
	for _, status := range previous.ExtensionStatuses() {
		served[status.Extension.ID] = status.Host == HostDaemon
	}
	var failures []error
	for _, status := range next.ExtensionStatuses() {
		if status.Err != nil && (status.Host == HostDaemon || served[status.Extension.ID]) {
			failures = append(failures, errors.Wrapf(status.Err, "server extension %s", status.Extension.ID))
		}
	}
	return stderrors.Join(failures...)
}

func (d *DaemonExtensions) runtime() *Runtime {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.current
}

// Tools returns the daemon extensions' tools.
func (d *DaemonExtensions) Tools() []tooltypes.Tool {
	if d == nil {
		return nil
	}
	tools := d.runtime().Tools()
	for i, tool := range tools {
		tools[i] = &daemonTool{Tool: tool.(*Tool), extensions: d}
	}
	return tools
}

// ExtensionStatuses returns what is known about each installed extension.
func (d *DaemonExtensions) ExtensionStatuses() []ExtensionStatus {
	if d == nil {
		return nil
	}
	return d.runtime().ExtensionStatuses()
}

// Close stops every extension without waiting for calls.
func (d *DaemonExtensions) Close() error {
	if d == nil {
		return nil
	}
	d.cancel()
	d.reloading.Lock() // A reload in progress stops early.
	defer d.reloading.Unlock()
	d.retiring.Wait()
	return d.runtime().Close()
}

// daemonTool calls the current copy of its extension, so a conversation in the
// middle of a run keeps working when another one reloads.
type daemonTool struct {
	*Tool
	extensions *DaemonExtensions
}

func (t *daemonTool) Execute(ctx context.Context, state tooltypes.State, parameters string) tooltypes.ToolResult {
	return t.ExecuteStreaming(ctx, state, parameters, nil)
}

func (t *daemonTool) ExecuteStreaming(ctx context.Context, state tooltypes.State, parameters string, onUpdate tooltypes.ToolUpdateCallback) tooltypes.ToolResult {
	t.extensions.mu.RLock()
	runtime := t.extensions.current
	runtime.calls.Add(1) // Under the lock, so a reload counts it before it waits.
	t.extensions.mu.RUnlock()
	defer runtime.calls.Done()
	runtime.mu.RLock()
	tool := runtime.tools[t.name]
	runtime.mu.RUnlock()
	if tool == nil {
		return tooltypes.BaseToolResult{
			Error:          t.name + " is no longer available, because its extension was changed or removed on the server",
			FailureKind:    "tool_error",
			FailureOutcome: "not_started",
		}
	}
	return tool.ExecuteStreaming(ctx, state, parameters, onUpdate)
}

// newDaemonRuntime starts one copy of each installed extension. Only starting an
// extension tells where it belongs, so each becomes available as soon as it
// answers and a slow one delays no other.
func newDaemonRuntime(ctx context.Context, config Config, query ConversationQuerier) (*Runtime, error) {
	discovery, err := NewDiscovery(WithConfig(config), installedOnly)
	if err != nil {
		return nil, err
	}
	found, err := discovery.Discover()
	if err != nil {
		return nil, err
	}
	r := emptyRuntimeWithContext(ctx)
	r.config, r.host, r.queryConversations = config, HostDaemon, query
	ctx, r.cancelStarting = context.WithCancel(ctx)
	for _, ext := range found {
		r.starting.Go(func() { r.adopt(ctx, ext) })
	}
	go r.keepRunning(daemonRestartInterval)
	return r, nil
}

// adopt starts one extension and keeps it if it belongs here. A failure affects
// no other extension.
func (r *Runtime) adopt(ctx context.Context, ext Extension) {
	started, err := r.startExtension(ctx, ext)
	if err != nil {
		_ = started.process.Close()
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if started.process == nil {
		r.statuses = append(r.statuses, started.status)
		return
	}
	log := logger.G(ctx).WithField("extension", ext.ID).WithField("path", ext.ExecPath)
	if err := r.register(ctx, started.process, started.result); err != nil {
		log.WithError(err).Warn("failed to register daemon extension")
		_ = started.process.Close()
		maps.DeleteFunc(r.tools, func(_ string, tool *Tool) bool { return tool.process == started.process })
		started.status.Err = err
		r.statuses = append(r.statuses, started.status)
		return
	}
	r.processes = append(r.processes, started.process)
	log.WithField("tools", len(started.result.Tools)).Info("started daemon extension")
}

// keepRunning restarts extensions that exit, since a daemon extension may have
// work to do when no tool is called.
func (r *Runtime) keepRunning(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.runtimeCtx.Done():
			return
		case <-ticker.C:
		}
		r.mu.RLock()
		processes := slices.Clone(r.processes)
		r.mu.RUnlock()
		for _, process := range processes {
			process.mu.Lock()
			process.disabled, process.failures = false, 0 // Never give up for good.
			process.mu.Unlock()
			if err := process.ensureRunning(r.runtimeCtx); err != nil && r.runtimeCtx.Err() == nil {
				logger.G(r.runtimeCtx).WithError(err).WithField("extension", process.Extension.ID).Warn("failed to restart daemon extension")
			}
		}
	}
}

// handleDaemonRequest answers a daemon extension during one of its tool calls.
func (p *Process) handleDaemonRequest(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	if method != ConversationQueryMethod || p.queryConversations == nil {
		return nil, &rpcError{Code: -32601, Message: "this request is not available to daemon extensions"}
	}
	var request convtypes.EventQueryRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &rpcError{Code: -32602, Message: err.Error()}
	}
	response, err := p.queryConversations(ctx, request)
	if err != nil {
		return nil, &rpcError{Code: -32000, Message: err.Error()}
	}
	return response, nil
}

func daemonCapabilities() map[string]any {
	return map[string]any{
		"tools":         true,
		"toolUpdates":   true,
		"commands":      false,
		"profiles":      map[string]any{"remote": true}, // SDKs refuse to answer without it; checkHost still rejects profiles.
		"conversations": map[string]any{"query": true},
		"events":        []string{},
	}
}
