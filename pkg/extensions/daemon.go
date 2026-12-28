package extensions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/osutil"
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

// checkToolConflicts keeps one daemon extension from stopping the others.
func (r *Runtime) checkToolConflicts(result *InitializeResult) error {
	for _, tool := range result.Tools {
		if other := r.tools[tool.Name]; other != nil && r.host == HostDaemon {
			return errors.Errorf("tool %s is already provided by daemon extension %s", tool.Name, other.extensionID)
		}
	}
	return nil
}

// DaemonExtensionDirs are where a named daemon extension is looked up: beside
// the Kodelet executable, then on the daemon's own PATH.
func DaemonExtensionDirs() []string {
	var dirs []string
	if executable, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(executable), filepath.Dir(osutil.CanonicalizePath(executable)))
	}
	return append(dirs, filepath.SplitList(os.Getenv("PATH"))...)
}

// ResolveDaemonExtension finds an operator's choice of extension: an absolute
// path, or a name that is looked up in dirs. It never searches a workspace.
func ResolveDaemonExtension(entry string, dirs []string) (Extension, error) {
	path := entry
	if !filepath.IsAbs(entry) {
		if entry == "" || entry != filepath.Base(entry) {
			return Extension{}, errors.Errorf("extension %q must be a name or an absolute path", entry)
		}
		file := extensionExecutablePrefix + entry
		i := slices.IndexFunc(dirs, func(dir string) bool { return filepath.IsAbs(dir) && isExecutable(filepath.Join(dir, file)) })
		if i < 0 {
			return Extension{}, errors.Wrapf(os.ErrNotExist, "extension %q", entry)
		}
		path = filepath.Join(dirs[i], file)
	}
	dir, file := filepath.Split(path)
	name, ok := strings.CutPrefix(file, extensionExecutablePrefix)
	if !ok || name == "" {
		return Extension{}, errors.Errorf("extension file name must start with %s", extensionExecutablePrefix)
	}
	if !isExecutable(path) {
		return Extension{}, errors.Wrapf(os.ErrNotExist, "extension %q", entry)
	}
	return buildExtension(Root{Kind: SourceKindPath}, dir, dir, path, name), nil
}

// NewDaemonRuntime starts the extensions an operator chose for the daemon.
// Unlike a runner's, they serve every conversation and are kept running.
func NewDaemonRuntime(ctx context.Context, config Config, query ConversationQuerier, chosen []Extension) (*Runtime, error) {
	r := emptyRuntimeWithContext(ctx)
	r.config, r.host, r.queryConversations = config, HostDaemon, query
	deny := newMatcher(config.Deny, "")
	chosen = slices.DeleteFunc(slices.Clone(chosen), func(ext Extension) bool { return !config.Enabled || deny.matches(ext) })
	if err := r.initializeExtensions(ctx, chosen); err != nil {
		_ = r.Close()
		return nil, err
	}
	go r.keepRunning(daemonRestartInterval)
	return r, nil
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
