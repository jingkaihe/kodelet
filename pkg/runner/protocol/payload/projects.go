package payload

import (
	"encoding/json"

	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/jingkaihe/kodelet/pkg/tools"
)

// MethodProjectCall lets an active project tool read or change its project's
// data. The daemon answers with a tooltypes.ProjectReply.
const MethodProjectCall = "project.call"

// ProjectCallParams identifies the tool call that a request belongs to. The
// daemon takes the tool's name and project from it, never from the runner.
type ProjectCallParams struct {
	RunID      string          `json:"runId"`
	ToolCallID string          `json:"toolCallId"`
	Input      json.RawMessage `json:"input"`
}

// WorkspacePanelTemplatesParams selects a workspace, and optionally one of its
// templates to copy.
type WorkspacePanelTemplatesParams struct {
	protocol.WorkspaceInventoryParams
	ID string `json:"id,omitempty"`
}

// WorkspacePanelTemplatesResult has every template, or the panel that a copy of
// the selected one makes.
type WorkspacePanelTemplatesResult struct {
	Templates []tools.PanelTemplate       `json:"templates,omitempty"`
	Panel     *projects.PanelApplyRequest `json:"panel,omitempty"`
}
