package controlplane

import (
	"slices"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
)

// startDaemonExtensions starts the installed extensions that belong to the
// daemon. The listener is already bound, so they may use the server's API.
func (s *Server) startDaemonExtensions() {
	if s.config.Extensions == nil {
		return
	}
	var err error
	if s.daemonExtensions, err = extensions.NewDaemonExtensions(s.runCtx, s.queryConversationEvents, s.config.Extensions); err != nil {
		logger.G(s.runCtx).WithError(err).Error("failed to find daemon extensions")
	}
}

// addDaemonExtensions lists the daemon's extensions beside the runner's.
func (s *Server) addDaemonExtensions(inventory *protocol.WorkspaceInventoryResult) {
	for _, status := range s.daemonExtensions.ExtensionStatuses() {
		if status.Host != extensions.HostDaemon {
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
