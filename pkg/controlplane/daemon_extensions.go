package controlplane

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jingkaihe/kodelet/pkg/conversations/eventlog"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

// DefaultExtensions ship with Kodelet and choose for themselves, from their
// settings, whether to run in the daemon or on a runner.
var DefaultExtensions = []string{"memory", "schedule"}

const daemonExtensionsWait = 10 * time.Second

// daemonExtensions are the operator's extensions that run in this process's
// care. ready closes once they have started or failed to.
type daemonExtensions struct {
	chosen  []string
	started atomic.Bool
	ready   chan struct{}
	runtime *extensions.Runtime
}

func newDaemonExtensions(chosen []string) *daemonExtensions {
	if len(chosen) == 0 {
		return nil
	}
	return &daemonExtensions{chosen: chosen, ready: make(chan struct{})}
}

// startDaemonExtensions runs after the server accepts connections, because an
// extension may use its API as soon as it starts.
func (s *Server) startDaemonExtensions() {
	hosted, ctx := s.daemonExtensions, s.runCtx
	if hosted == nil || hosted.started.Swap(true) {
		return
	}
	go func() {
		defer close(hosted.ready)
		runtime, err := extensions.NewDaemonRuntime(ctx, extensions.LoadConfigFromViper(), s, chosenDaemonExtensions(ctx, hosted.chosen))
		if err != nil {
			logger.G(ctx).WithError(err).Error("failed to start daemon extensions")
			return
		}
		hosted.runtime = runtime
		for _, status := range runtime.ExtensionStatuses() {
			entry := logger.G(ctx).WithField("extension", status.Extension.ID).WithField("path", status.Extension.ExecPath)
			switch {
			case status.Err != nil:
				entry.WithError(status.Err).Warn("daemon extension did not start")
			case status.Host != extensions.HostDaemon:
				entry.WithField("host", status.Host).Info("extension is set to run on runners")
			default:
				entry.WithField("tools", len(status.Tools)).Info("started daemon extension")
			}
		}
	}()
}

func chosenDaemonExtensions(ctx context.Context, entries []string) []extensions.Extension {
	dirs := extensions.DaemonExtensionDirs()
	var chosen []extensions.Extension
	for _, entry := range entries {
		ext, err := extensions.ResolveDaemonExtension(entry, dirs)
		switch {
		case err == nil && slices.ContainsFunc(chosen, func(other extensions.Extension) bool { return other.ID == ext.ID }):
			logger.G(ctx).WithField("extension", entry).Warn("daemon extension is listed more than once")
		case err == nil:
			chosen = append(chosen, ext)
		case errors.Is(err, os.ErrNotExist) && slices.Contains(DefaultExtensions, entry):
			logger.G(ctx).WithField("extension", entry).Debug("daemon extension is not installed")
		default:
			logger.G(ctx).WithError(err).WithField("extension", entry).Warn("daemon extension was not found")
		}
	}
	return chosen
}

// daemonExtensionRuntime waits briefly for startup, so a conversation opened
// right after the server starts has the same tools as a later one.
func (s *Server) daemonExtensionRuntime(ctx context.Context) *extensions.Runtime {
	if s.daemonExtensions == nil || !s.daemonExtensions.started.Load() {
		return nil
	}
	select {
	case <-s.daemonExtensions.ready:
		return s.daemonExtensions.runtime
	case <-ctx.Done():
	case <-time.After(daemonExtensionsWait):
		logger.G(ctx).Warn("daemon extensions are still starting; continuing without them")
	}
	return nil
}

func (s *Server) daemonExtensionTools(ctx context.Context) []tooltypes.Tool {
	if runtime := s.daemonExtensionRuntime(ctx); runtime != nil {
		return runtime.Tools()
	}
	return nil
}

func (s *Server) stopDaemonExtensions() {
	hosted := s.daemonExtensions
	if hosted == nil || !hosted.started.Load() {
		return
	}
	select {
	case <-hosted.ready:
		_ = hosted.runtime.Close()
	case <-time.After(s.httpShutdownTimeout()):
		// Still starting. Cancelling the server's context stops them.
	}
}

// QueryConversations answers a daemon extension from the event log.
func (s *Server) QueryConversations(ctx context.Context, request convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error) {
	response, err := s.queryConversationEvents(ctx, request)
	if errors.Is(err, eventlog.ErrInvalidQuery) {
		return response, errors.Wrap(extensions.ErrInvalidConversationQuery, err.Error())
	}
	return response, err
}

// addDaemonExtensions lists the daemon's extensions beside the runner's.
func (s *Server) addDaemonExtensions(ctx context.Context, inventory *protocol.WorkspaceInventoryResult) {
	runtime := s.daemonExtensionRuntime(ctx)
	if runtime == nil {
		return
	}
	for _, status := range runtime.ExtensionStatuses() {
		if status.Err == nil && status.Host != extensions.HostDaemon {
			continue
		}
		item := protocol.InventoryExtension{
			ID:      status.Extension.ID,
			Name:    status.Extension.Name,
			Version: status.Version,
			Scope:   protocol.InventoryScopeDaemon,
			Path:    status.Extension.ExecPath,
			Status:  protocol.InventoryStatusReady,
			Tools:   []protocol.InventoryTool{},
		}
		if status.Err != nil {
			item.Status, item.Error = protocol.InventoryStatusFailed, status.Err.Error()
		}
		for _, tool := range status.Tools {
			item.Tools = append(item.Tools, protocol.InventoryTool{Name: tool.Name, Description: tool.Description, Enabled: tool.Enabled})
		}
		inventory.Extensions = append(inventory.Extensions, item)
	}
	slices.SortStableFunc(inventory.Extensions, func(a, b protocol.InventoryExtension) int { return strings.Compare(a.Name, b.Name) })
}
