package extensions

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/jingkaihe/kodelet/pkg/logger"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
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

// NewDaemonRuntime runs installed extensions that belong to the daemon. Unlike a
// runner's, they serve every conversation and are kept running. Only starting an
// extension tells where it belongs, so each becomes available as soon as it
// answers and a slow one delays no other.
func NewDaemonRuntime(ctx context.Context, config Config, query ConversationQuerier) (*Runtime, error) {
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
		"conversations": map[string]any{"query": true},
		"events":        []string{},
	}
}
