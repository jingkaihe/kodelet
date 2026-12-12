package renderers

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/types/tools"
)

// CodeExecutionRenderer renders one parent card and bounded child summaries.
type CodeExecutionRenderer struct{}

// CodeOutcomeCounts keeps policy, cancellation and uncertain calls distinct from failures.
type CodeOutcomeCounts struct {
	Total, Failed, Blocked, Cancelled, Unknown, Running int
}

// Add counts the children of one execution, including omitted details, and
// reports whether any of those children had an unsuccessful outcome.
func (counts *CodeOutcomeCounts) Add(calls []tools.CodeExecutionCall) (unsuccessful bool) {
	counts.Total += len(calls)
	for _, call := range calls {
		switch call.Outcome() {
		case tools.OutcomeBlocked, tools.OutcomeBlockedByRecipe, tools.OutcomeBlockedByExtension:
			counts.Blocked++
		case tools.OutcomeCancelled, tools.OutcomeCancelledBeforeExecution:
			counts.Cancelled++
		case tools.OutcomeUnknown:
			counts.Unknown++
		default:
			switch call.Status {
			case "completed":
				continue
			case "queued", "running":
				counts.Running++
				continue
			default:
				counts.Failed++
			}
		}
		unsuccessful = true
	}
	return unsuccessful
}

// CodeExecutionSummary returns a compact label shared by CLI and TUI.
func CodeExecutionSummary(meta tools.CodeExecutionMetadata) string {
	var counts CodeOutcomeCounts
	counts.Add(meta.Calls)
	parts := []string{"Code execution"}
	if total := counts.Total; total > 0 {
		noun := "tool calls"
		if total == 1 {
			noun = "tool call"
		}
		parts = append(parts, fmt.Sprintf("%d %s", total, noun))
	}
	for _, item := range []struct {
		count int
		label string
	}{
		{counts.Failed, "failed"},
		{counts.Blocked, "blocked"},
		{counts.Cancelled, "cancelled"},
		{counts.Unknown, "unknown"},
		{counts.Running, "running"},
	} {
		if item.count > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", item.count, item.label))
		}
	}
	return strings.Join(parts, " · ")
}

// RenderCLI omits child inputs and result bodies, preserving selected output.
func (*CodeExecutionRenderer) RenderCLI(result tools.StructuredToolResult) string {
	var meta tools.CodeExecutionMetadata
	if !tools.ExtractMetadata(result.Metadata, &meta) {
		return "Code execution: " + result.Error
	}
	var output strings.Builder
	output.WriteString(CodeExecutionSummary(meta))
	fmt.Fprintf(&output, "\n%s · %d ms", meta.Status, meta.DurationMs)
	for _, call := range meta.Calls {
		fmt.Fprintf(&output, "\n  %s  %s · %d ms", call.Status, call.ToolName, call.DurationMs)
		if call.ErrorKind != "" {
			fmt.Fprintf(&output, " · %s", call.ErrorKind)
		}
	}
	if selected := CodeExecutionOutput(meta); selected != "" {
		output.WriteString("\n\n" + selected)
	}
	if result.Error != "" {
		output.WriteString("\n\nError: " + result.Error)
	}
	return output.String()
}

// CodeExecutionOutput renders selected values without duplicating the call summary.
func CodeExecutionOutput(meta tools.CodeExecutionMetadata) string {
	var output strings.Builder
	items := meta.Items
	if items == nil {
		for _, value := range meta.Outputs {
			items = append(items, tools.CodeExecutionOutput{Type: "json", Value: value})
		}
	}
	for _, item := range items {
		switch item.Type {
		case "json":
			var decoded any
			if json.Unmarshal(item.Value, &decoded) == nil {
				if text, ok := decoded.(string); ok {
					output.WriteString("\n\n" + text)
					continue
				}
			}
			output.WriteString("\n\n" + string(item.Value))
		case "image":
			fmt.Fprintf(&output, "\n\nImage sent to model: %s", item.ArtifactID)
			if item.Detail == "original" {
				output.WriteString(" (original detail)")
			}
		case "artifact":
			fmt.Fprintf(&output, "\n\nRetained artifact (not sent to model): %s", item.ArtifactID)
		}
	}
	return strings.TrimPrefix(output.String(), "\n\n")
}
