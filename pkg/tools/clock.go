package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/invopop/jsonschema"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
)

const (
	// ClockNowToolName reads the runner's UTC clock.
	ClockNowToolName = "clock_now"
	// ClockSleepToolName waits on the runner's clock, subject to cancellation.
	ClockSleepToolName   = "clock_sleep"
	maxClockSleepSeconds = 600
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

type clockTool string

func (t clockTool) Name() string { return string(t) }

func (t clockTool) Short() string {
	if t == ClockSleepToolName {
		return fmt.Sprintf("Wait 1-%d seconds or until user steering arrives, then return the UTC time.", maxClockSleepSeconds)
	}
	return "Return the current UTC time."
}

func (t clockTool) Description() string { return t.Short() + " The timestamp is in RFC 3339 format." }

func (t clockTool) GenerateSchema() *jsonschema.Schema {
	if t == ClockSleepToolName {
		return GenerateSchema[struct {
			Seconds int `json:"seconds" jsonschema:"minimum=1,maximum=600,description=Whole seconds to wait."`
		}]()
	}
	return GenerateSchema[struct{}]()
}

func (clockTool) RawOutputSchema() map[string]any {
	return map[string]any{"type": "string", "format": "date-time"}
}

func (clockTool) TracingKVs(string) ([]attribute.KeyValue, error) { return nil, nil }

func (t clockTool) duration(parameters string) (time.Duration, error) {
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(parameters), &input); err != nil || input == nil {
		return 0, errors.New("clock input must be a JSON object")
	}
	if t == ClockNowToolName {
		if len(input) != 0 {
			return 0, errors.New("clock_now takes no arguments")
		}
		return 0, nil
	}
	var seconds int
	if len(input) != 1 || json.Unmarshal(input["seconds"], &seconds) != nil || seconds < 1 || seconds > maxClockSleepSeconds {
		return 0, errors.Errorf("clock_sleep requires only seconds, an integer between 1 and %d", maxClockSleepSeconds)
	}
	return time.Duration(seconds) * time.Second, nil
}

func (t clockTool) ValidateInput(_ tooltypes.State, parameters string) error {
	_, err := t.duration(parameters)
	return err
}

func (t clockTool) Execute(ctx context.Context, _ tooltypes.State, parameters string) tooltypes.ToolResult {
	return t.ExecuteStreaming(ctx, nil, parameters, nil)
}

func (t clockTool) ExecuteStreaming(ctx context.Context, _ tooltypes.State, parameters string, update tooltypes.ToolUpdateCallback) tooltypes.ToolResult {
	delay, err := t.duration(parameters)
	if err != nil {
		return tooltypes.BaseToolResult{Error: err.Error(), FailureKind: "invalid_input", FailureOutcome: "not_started"}
	}
	var outcome tooltypes.ToolOutcome
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		// Top-level calls already publish their input at launch. Nested waits
		// need a post-policy update before the parent can show the duration.
		if _, nested := ctx.Value(codeExecutionContextKey{}).(CodeExecutionContext); nested && update != nil && ctx.Err() == nil {
			update(tooltypes.BaseToolResult{})
		}
		select {
		case <-ctx.Done():
		case <-tooltypes.ClockWakeFromContext(ctx):
			outcome = tooltypes.OutcomeInterruptedByUser
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		// Acknowledged cancellation of a read-only wait has no uncertain effects.
		return tooltypes.BaseToolResult{Error: err.Error(), FailureKind: "cancelled", FailureOutcome: "completed"}
	}
	now := time.Now().UTC()
	return clockResult{
		BaseToolResult: tooltypes.BaseToolResult{Result: now.Format(time.RFC3339)},
		tool:           t.Name(),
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
