package tools

import (
	"context"

	"github.com/invopop/jsonschema"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

// ClockNowToolName reads the runner's UTC clock.
const ClockNowToolName = "clock_now"

type clockNowTool struct{ clockTool }

func (clockNowTool) Name() string { return ClockNowToolName }

func (clockNowTool) Short() string { return "Return the current UTC time." }

func (clockNowTool) Description() string { return "Return the current UTC time in RFC 3339 format." }

func (clockNowTool) GenerateSchema() *jsonschema.Schema {
	return GenerateSchema[struct{}]()
}

func (clockNowTool) ValidateInput(_ tooltypes.State, parameters string) error {
	input, err := clockInput(parameters)
	if err != nil {
		return err
	}
	if len(input) != 0 {
		return errors.New("clock_now takes no arguments")
	}
	return nil
}

func (t clockNowTool) Execute(ctx context.Context, state tooltypes.State, parameters string) tooltypes.ToolResult {
	if err := t.ValidateInput(state, parameters); err != nil {
		return invalidClockInput(err)
	}
	return clockReading(ctx, t.Name(), "")
}
