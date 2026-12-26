package payload

import "encoding/json"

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
