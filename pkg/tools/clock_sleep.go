package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/invopop/jsonschema"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

const (
	// ClockSleepToolName waits on the runner's clock, subject to cancellation.
	ClockSleepToolName   = "clock_sleep"
	maxClockSleepSeconds = 600
)

type clockSleepTool struct{ clockTool }

func (clockSleepTool) Name() string { return ClockSleepToolName }

// ModelOnly lets the model see steering before deciding what to do after a wait.
func (clockSleepTool) ModelOnly() bool { return true }

func (clockSleepTool) Short() string {
	return fmt.Sprintf("Wait 1-%d seconds or until user steering arrives, then return the UTC time.", maxClockSleepSeconds)
}

func (t clockSleepTool) Description() string {
	return t.Short() + " The timestamp is in RFC 3339 format. Prefer this to shell sleep so the user can interrupt the wait."
}

func (clockSleepTool) GenerateSchema() *jsonschema.Schema {
	return GenerateSchema[struct {
		Seconds int `json:"seconds" jsonschema:"minimum=1,maximum=600,description=Whole seconds to wait."`
	}]()
}

func clockSleepDuration(parameters string) (time.Duration, error) {
	input, err := clockInput(parameters)
	if err != nil {
		return 0, err
	}
	var seconds int
	if len(input) != 1 || json.Unmarshal(input["seconds"], &seconds) != nil || seconds < 1 || seconds > maxClockSleepSeconds {
		return 0, errors.Errorf("clock_sleep requires only seconds, an integer between 1 and %d", maxClockSleepSeconds)
	}
	return time.Duration(seconds) * time.Second, nil
}

func (clockSleepTool) ValidateInput(_ tooltypes.State, parameters string) error {
	_, err := clockSleepDuration(parameters)
	return err
}

func (t clockSleepTool) Execute(ctx context.Context, _ tooltypes.State, parameters string) tooltypes.ToolResult {
	delay, err := clockSleepDuration(parameters)
	if err != nil {
		return invalidClockInput(err)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	var outcome tooltypes.ToolOutcome
	select {
	case <-ctx.Done():
	case <-tooltypes.ClockWakeFromContext(ctx):
		outcome = tooltypes.OutcomeInterruptedByUser
	case <-timer.C:
	}
	return clockReading(ctx, t.Name(), outcome)
}
