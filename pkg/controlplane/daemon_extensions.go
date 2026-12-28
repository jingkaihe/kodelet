package controlplane

import (
	"os"
	"slices"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/pkg/errors"
)

// DefaultExtensions ship with Kodelet and choose for themselves, from their
// settings, whether to run in the daemon or on a runner.
var DefaultExtensions = []string{"memory", "schedule"}

// startDaemonExtensions runs the operator's extensions beside the server. It is
// called once connections are accepted, because they may use its API.
func (s *Server) startDaemonExtensions() {
	if len(s.config.Extensions) == 0 {
		return
	}
	ctx := s.runCtx
	s.daemonExtensionsDone = make(chan struct{})
	go func() {
		defer close(s.daemonExtensionsDone)
		var chosen []extensions.Extension
		for _, entry := range s.config.Extensions {
			ext, err := extensions.ResolveDaemonExtension(entry, extensions.DaemonExtensionDirs())
			switch {
			case err == nil:
				chosen = append(chosen, ext)
			case !errors.Is(err, os.ErrNotExist) || !slices.Contains(DefaultExtensions, entry):
				logger.G(ctx).WithError(err).Warn("daemon extension was not found")
			}
		}
		runtime, err := extensions.NewDaemonRuntime(ctx, extensions.LoadConfigFromViper(), s.queryConversationEvents, chosen)
		if err != nil {
			logger.G(ctx).WithError(err).Error("failed to start daemon extensions")
			return
		}
		s.daemonExtensions.Store(runtime)
		for _, status := range runtime.ExtensionStatuses() {
			entry := logger.G(ctx).WithField("extension", status.Extension.ID).WithField("path", status.Extension.ExecPath)
			if status.Err != nil {
				entry.WithError(status.Err).Warn("daemon extension did not start")
			} else {
				entry.WithField("host", status.Host).WithField("tools", len(status.Tools)).Info("checked daemon extension")
			}
		}
	}()
}

// stopDaemonExtensions follows the cancellation of the server's context, which
// ends an unfinished start.
func (s *Server) stopDaemonExtensions() {
	if s.daemonExtensionsDone != nil {
		<-s.daemonExtensionsDone
		_ = s.daemonExtensions.Load().Close()
	}
}

// addDaemonExtensions lists the daemon's extensions beside the runner's.
func (s *Server) addDaemonExtensions(inventory *protocol.WorkspaceInventoryResult) {
	for _, status := range s.daemonExtensions.Load().ExtensionStatuses() {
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
