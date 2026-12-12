package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

var outcomeLabels = map[tooltypes.ToolOutcome]string{
	tooltypes.OutcomeBlockedByRecipe:          "Blocked by recipe",
	tooltypes.OutcomeBlockedByExtension:       "Blocked by extension",
	tooltypes.OutcomeBlocked:                  "Not permitted for this turn",
	tooltypes.OutcomeCancelledBeforeExecution: "Cancelled before execution",
	tooltypes.OutcomeCancelled:                "Cancelled",
	tooltypes.OutcomeUnknown:                  "Outcome unknown",
	tooltypes.OutcomeInvalidInput:             "Invalid input",
}

func toolOutcome(tool toolCall) tooltypes.ToolOutcome {
	if tool.structured == nil {
		return ""
	}
	return tool.structured.EffectiveOutcome()
}

// The metadata type can be "blocked" or "extension_tool" instead of the
// invoked tool's name. Prefer the invocation when naming an outcome.
func outcomeToolName(tool toolCall) string {
	name := strings.TrimSpace(tool.name)
	if name == "" && tool.structured != nil {
		name = strings.TrimSpace(tool.structured.ToolName)
		var blocked tooltypes.BlockedMetadata
		if name == "" && tooltypes.ExtractMetadata(tool.structured.Metadata, &blocked) {
			name = blocked.ToolName
		}
	}
	name = sanitizeExtensionUIText(name)
	switch name {
	case "":
		return "Tool"
	case "file_read":
		return "Read file"
	case "file_write":
		return "Write file"
	case "file_edit":
		return "Edit file"
	case "code_execute":
		return "Run code"
	case "clock_sleep":
		return "Wait"
	case "clock_now":
		return "Check time"
	}
	// Keep qualified extension names (including mcp__server__tool) intact.
	if strings.Contains(name, "__") || strings.ContainsAny(name, ".-:/") || name != strings.ToLower(name) {
		return name
	}
	words := []rune(strings.ReplaceAll(name, "_", " "))
	words[0] = unicode.ToUpper(words[0])
	return string(words)
}

func isClockTool(tool toolCall) bool {
	name := normalizedToolName(tool)
	return name == "clock_sleep" || name == "clock_now"
}

func clockLabel(tool toolCall, outcome tooltypes.ToolOutcome) string {
	if normalizedToolName(tool) == "clock_now" {
		return "Check time"
	}
	if !tool.done {
		var input struct {
			Seconds int `json:"seconds"`
		}
		if json.Unmarshal([]byte(tool.input), &input) == nil && input.Seconds > 0 {
			return fmt.Sprintf("Waiting up to %d %s", input.Seconds, pluralize(input.Seconds, "second", "seconds"))
		}
		return "Waiting"
	}
	if tool.failed || (tool.structured != nil && !tool.structured.Success) {
		return "Wait"
	}
	if outcome == tooltypes.OutcomeInterruptedByUser {
		return "Wait interrupted by user message"
	}
	return "Wait complete"
}

func buildOutcomeGroup(tool toolCall, outcome tooltypes.ToolOutcome) toolRenderGroup {
	group := toolRenderGroup{
		changeIndex: -1, wrapBody: true, clock: isClockTool(tool),
	}
	if label := outcomeLabels[outcome]; label != "" {
		group.outcome = outcome
		group.label = outcomeToolName(tool) + " · " + label
		group.failed = outcome == tooltypes.OutcomeInvalidInput
	} else {
		group.label = clockLabel(tool, outcome)
		group.active = !tool.done
		group.failed = tool.failed
	}
	group.runningLabel = group.label
	group.body = outcomeDetails(tool, group.clock && group.outcome == "")
	return group
}

func outcomeDetails(tool toolCall, showTime bool) string {
	var details []string
	if input := strings.TrimSpace(tool.input); input != "" && input != "{}" {
		details = append(details, "Input: "+compactJSON(input))
	}
	if result := tool.structured; result != nil {
		if showTime && tool.done && result.Success {
			// Child snapshots can omit Data, but the clock also stamps the result.
			stamp, _ := result.Data.(string)
			if stamp == "" && !result.Timestamp.IsZero() {
				stamp = result.Timestamp.UTC().Format(time.RFC3339)
			}
			if stamp != "" {
				details = append(details, "Time: "+stamp)
			}
		}
		message := strings.TrimSpace(result.Error)
		var blocked tooltypes.BlockedMetadata
		if message == "" && tooltypes.ExtractMetadata(result.Metadata, &blocked) {
			message = strings.TrimSpace(blocked.Reason)
		}
		if message != "" {
			details = append(details, message)
		}
	} else if tool.done && tool.result != "" {
		details = append(details, tool.result)
	}
	return sanitizeExtensionTranscriptText(strings.Join(details, "\n"))
}
