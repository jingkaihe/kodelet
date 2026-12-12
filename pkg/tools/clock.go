package tools

import (
	"context"
	"encoding/json"
	"time"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
)

// ClockToolsEnabled resolves the grant on the host, before model settings
// are stripped from the runner request. Tool policies can only narrow it.
func ClockToolsEnabled(config llmtypes.Config) bool {
	if config.ReasoningEffort != llmtypes.ReasoningEffortPersistent || !llmtypes.SupportsPersistentReasoning(config) {
		return false
	}
	if opt := config.ExecutionOptions; opt != nil && opt.UseWeakModel != nil && *opt.UseWeakModel {
		return false
	}
	policy := config.EnvironmentOptions()
	return policy.ToolAllowed(ClockNowToolName) || policy.ToolAllowed(ClockSleepToolName)
}

type clockTool struct{}

func (clockTool) RawOutputSchema() map[string]any {
	return map[string]any{"type": "string", "format": "date-time"}
}

func (clockTool) TracingKVs(string) ([]attribute.KeyValue, error) { return nil, nil }

func clockInput(parameters string) (map[string]json.RawMessage, error) {
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(parameters), &input); err != nil || input == nil {
		return nil, errors.New("clock input must be a JSON object")
	}
	return input, nil
}

func invalidClockInput(err error) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{Error: err.Error(), FailureKind: "invalid_input", FailureOutcome: "not_started"}
}

func clockReading(ctx context.Context, name string, outcome tooltypes.ToolOutcome) tooltypes.ToolResult {
	if err := ctx.Err(); err != nil {
		// A cancelled clock operation has no uncertain side effects.
		return tooltypes.BaseToolResult{Error: err.Error(), FailureKind: "cancelled", FailureOutcome: "completed"}
	}
	now := time.Now().UTC()
	return clockResult{
		BaseToolResult: tooltypes.BaseToolResult{Result: now.Format(time.RFC3339)},
		tool:           name,
		now:            now,
		outcome:        outcome,
	}
}

type clockResult struct {
	tooltypes.BaseToolResult
	tool    string
	now     time.Time
	outcome tooltypes.ToolOutcome
}

func (r clockResult) StructuredData() tooltypes.StructuredToolResult {
	return tooltypes.StructuredToolResult{
		ToolName:  r.tool,
		Success:   true,
		Timestamp: r.now,
		Data:      r.Result,
		Outcome:   r.outcome,
	}
}
