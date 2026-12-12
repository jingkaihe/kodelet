package tools

// ToolOutcome distinguishes actionable UI states without interpreting model-facing
// diagnostics. Ordinary successes and execution errors need no extra label.
type ToolOutcome string

const (
	OutcomeBlockedByRecipe          ToolOutcome = "blocked_by_recipe"
	OutcomeBlockedByExtension       ToolOutcome = "blocked_by_extension"
	OutcomeBlocked                  ToolOutcome = "blocked"
	OutcomeCancelledBeforeExecution ToolOutcome = "cancelled_before_execution"
	OutcomeCancelled                ToolOutcome = "cancelled"
	OutcomeUnknown                  ToolOutcome = "unknown"
	OutcomeInvalidInput             ToolOutcome = "invalid_input"
	OutcomeInterruptedByUser        ToolOutcome = "interrupted_by_user"
)

// FailureDisplayOutcome maps host failure provenance to a safe display label.
// A lost reply is not evidence that a cancelled operation never ran.
func FailureDisplayOutcome(kind, outcome string) ToolOutcome {
	if outcome == "unknown" {
		return OutcomeUnknown
	}
	switch kind {
	case "blocked":
		return OutcomeBlocked
	case "invalid_input":
		return OutcomeInvalidInput
	case "cancelled":
		if outcome == "not_started" {
			return OutcomeCancelledBeforeExecution
		}
		return OutcomeCancelled
	}
	return ""
}

// EffectiveOutcome falls back to a generic restriction for older blocked records.
// Historically even recipe and turn denials were described as extension errors.
func (s StructuredToolResult) EffectiveOutcome() ToolOutcome {
	if s.Outcome == "" && s.Metadata != nil && s.Metadata.ToolType() == "blocked" {
		return OutcomeBlocked
	}
	return s.Outcome
}

// Outcome includes children without details, such as calls denied before dispatch.
func (c CodeExecutionCall) Outcome() ToolOutcome {
	if c.Status == "unknown" {
		return OutcomeUnknown
	}
	if c.DisplayOutcome != "" {
		return c.DisplayOutcome
	}
	if c.Result != nil {
		if outcome := c.Result.EffectiveOutcome(); outcome != "" {
			return outcome
		}
	}
	if c.Status == "blocked" || c.Status == "cancelled" {
		return ToolOutcome(c.Status)
	}
	return FailureDisplayOutcome(c.ErrorKind, "")
}
