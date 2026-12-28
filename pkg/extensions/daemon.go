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

const (
	daemonSuperviseInterval = 5 * time.Second
	daemonReviveInterval    = time.Minute
)

// ErrInvalidConversationQuery marks a query that the extension should fix.
var ErrInvalidConversationQuery = errors.New("invalid conversation query")

// DaemonServices is what the daemon offers its own extensions.
type DaemonServices interface {
	QueryConversations(ctx context.Context, request convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error)
}

func (h Host) valid() bool { return h == HostRunner || h == HostDaemon }

// checkHost rejects registrations that this runtime's host cannot honour.
func (r *Runtime) checkHost(result *InitializeResult) error {
	declared := result.Host
	if declared == "" {
		declared = HostRunner
	}
	if !declared.valid() {
		return errors.Errorf("unknown extension host %q; use %q or %q", result.Host, HostRunner, HostDaemon)
	}
	if declared != r.host {
		return errors.Errorf("this extension runs on the %s, not the %s", declared, r.host)
	}
	if r.host != HostDaemon {
		return nil
	}
	var unsupported []string
	for name, count := range map[string]int{
		"commands":        len(result.Commands),
		"event handlers":  len(result.Subscriptions),
		"panel templates": len(result.PanelTemplates),
		"profiles":        len(result.Profiles),
		"shortcuts":       len(result.Shortcuts),
	} {
		if count > 0 {
			unsupported = append(unsupported, name)
		}
	}
	if len(unsupported) > 0 {
		slices.Sort(unsupported)
		return errors.Errorf("daemon extensions can provide only tools; this one also registers %s", strings.Join(unsupported, ", "))
	}
	return nil
}

// checkToolConflicts keeps one daemon extension from stopping the others.
func (r *Runtime) checkToolConflicts(result *InitializeResult) error {
	if r.host != HostDaemon {
		return nil
	}
	for _, tool := range result.Tools {
		if other, exists := r.tools[tool.Name]; exists {
			return errors.Errorf("tool %s is already provided by daemon extension %s", tool.Name, other.extensionID)
		}
	}
	return nil
}

// ResolveDaemonExtension finds an operator's choice of extension: an absolute
// path, or a name that is looked up in dirs. It never searches a workspace.
func ResolveDaemonExtension(entry string, dirs []string) (Extension, error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return Extension{}, errors.New("extension name is required")
	}
	paths := []string{entry}
	if !filepath.IsAbs(entry) {
		if entry != filepath.Base(entry) {
			return Extension{}, errors.Errorf("extension %q must be a name or an absolute path", entry)
		}
		paths = nil
		for _, dir := range dirs {
			if filepath.IsAbs(dir) {
				paths = append(paths, filepath.Join(dir, extensionExecutablePrefix+strings.TrimPrefix(entry, extensionExecutablePrefix)))
			}
		}
	}
	for _, path := range paths {
		name := strings.TrimPrefix(filepath.Base(path), extensionExecutablePrefix)
		if name == "" || name == filepath.Base(path) {
			return Extension{}, errors.Errorf("extension file name must start with %s", extensionExecutablePrefix)
		}
		if isExecutable(path) {
			dir := filepath.Dir(path)
			return buildExtension(Root{Kind: SourceKindDaemon}, dir, dir, path, name), nil
		}
	}
	return Extension{}, errors.Wrapf(os.ErrNotExist, "extension %q", entry)
}

// NewDaemonRuntime starts the extensions an operator chose for the daemon.
// Unlike a runner's, they serve every conversation and are kept running.
func NewDaemonRuntime(ctx context.Context, config Config, services DaemonServices, chosen []Extension) (*Runtime, error) {
	r := emptyRuntimeWithContext(ctx)
	r.config, r.host, r.services = config, HostDaemon, services
	deny := newMatcher(config.Deny, "")
	chosen = slices.DeleteFunc(slices.Clone(chosen), func(ext Extension) bool { return deny.matches(ext) })
	if !config.Enabled {
		chosen = nil
	}
	if err := r.initializeExtensions(ctx, chosen); err != nil {
		_ = r.Close()
		return nil, err
	}
	go r.supervise()
	return r, nil
}

// supervise restarts extensions that exit, since a daemon extension may have
// work to do when no tool is called.
func (r *Runtime) supervise() {
	ticker := time.NewTicker(daemonSuperviseInterval)
	defer ticker.Stop()
	revived := map[*Process]time.Time{}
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
			if process.isDisabled() {
				if time.Since(revived[process]) < daemonReviveInterval {
					continue
				}
				revived[process] = time.Now()
				process.enable()
			}
			if err := process.ensureRunning(r.runtimeCtx); err != nil && r.runtimeCtx.Err() == nil {
				logger.G(r.runtimeCtx).WithError(err).WithField("extension", process.Extension.ID).Warn("failed to restart daemon extension")
			}
		}
	}
}

func (p *Process) isDisabled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.disabled && !p.shutdown
}

func (p *Process) enable() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.disabled, p.failures = false, 0
}

// handleDaemonRequest answers a daemon extension during one of its tool calls.
func (p *Process) handleDaemonRequest(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	if method != ConversationQueryMethod || p.services == nil {
		return nil, &rpcError{Code: -32601, Message: "this request is not available to daemon extensions"}
	}
	var request convtypes.EventQueryRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &rpcError{Code: -32602, Message: err.Error()}
	}
	response, err := p.services.QueryConversations(ctx, request)
	switch {
	case errors.Is(err, ErrInvalidConversationQuery):
		return nil, &rpcError{Code: -32602, Message: strings.TrimSuffix(err.Error(), ": "+ErrInvalidConversationQuery.Error())}
	case err != nil:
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

// DaemonExtensionDirs are where a named daemon extension is looked up: beside
// the Kodelet executable, then on the daemon's own PATH.
func DaemonExtensionDirs() []string {
	var dirs []string
	if executable, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(executable), filepath.Dir(osutil.CanonicalizePath(executable)))
	}
	return append(dirs, filepath.SplitList(os.Getenv("PATH"))...)
}
