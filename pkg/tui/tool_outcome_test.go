package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	xansi "github.com/charmbracelet/x/ansi"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeadlineIsShownOnceForSubmittedTurn(t *testing.T) {
	m := *newThemeTestModel(t, Config{})
	m.running, m.activeRunID = true, 1
	m.runs[1] = &conversationRun{conversationKey: m.key}
	deadline := llmtypes.ErrPersistentDeadline
	updated, _ := m.Update(chatEventMsg{runID: 1, event: chat.ChatEvent{
		Kind: "error", Error: deadline.Error(), ErrorCode: "persistent_deadline",
	}})
	updated, _ = updated.Update(chatDoneMsg{runID: 1, err: deadline})
	m = updated.(model)
	content, _ := m.renderTranscript()
	assert.Equal(t, 1, strings.Count(xansi.Strip(content), "Persistent reasoning reached"))
	assert.Equal(t, "error", m.status)
	assert.False(t, m.running)
}

func TestCancellingRunStillReportsUncertainToolResult(t *testing.T) {
	m := *newThemeTestModel(t, Config{})
	m.running, m.activeRunID = true, 1
	m.runs[1] = &conversationRun{conversationKey: m.key}
	m.applyChatEvent(chat.ChatEvent{Kind: "tool-use", ToolName: "bash", ToolCallID: "one"})
	m.cancelActiveRun()
	updated, _ := m.Update(chatEventMsg{runID: 1, event: chat.ChatEvent{
		Kind: "tool-result", ToolCallID: "one",
		ToolResult: &tooltypes.StructuredToolResult{ToolName: "bash", Outcome: tooltypes.OutcomeUnknown},
	}})
	m = updated.(model)
	content, _ := m.renderTranscript()
	assert.Contains(t, xansi.Strip(content), "Bash · Outcome unknown")
	assert.NotContains(t, content, "Check for side effects before retrying.")
}

func TestToolOutcomesFromHistory(t *testing.T) {
	m := newThemeTestModel(t, Config{})
	m.entries = entriesFromHistory([]conversations.StreamableMessage{
		{Kind: "tool-result", ToolCallID: "one", ToolName: "bash", Content: "ok"},
		{Kind: "tool-use", ToolCallID: "two", ToolName: "bash", Input: `{"command":"echo test"}`},
		{Kind: "tool-result", ToolCallID: "two", Content: `{"success":false,"outcome":"cancelled_before_execution","error":"technical detail"}`},
		{Kind: "tool-result", ToolCallID: "three", ToolName: "lookup", Content: "ok"},
		{Kind: "tool-result", ToolCallID: "four", Content: `{
			"toolName":"file_read","success":false,"metadataType":"blocked",
			"metadata":{"tool_name":"file_read","reason":"restricted"},"error":"blocked by extension: restricted"
		}`},
		{Kind: "tool-result", ToolCallID: "five", Content: `{"toolName":"file_edit","success":false,"outcome":"blocked_by_recipe"}`},
		{Kind: "tool-result", ToolCallID: "six", Content: `{"toolName":"clock_now","success":true,"data":"2026-03-02T20:00:00Z"}`},
	})
	content, regions := m.renderTranscript()
	plain := xansi.Strip(content)
	require.Len(t, regions, 6)
	assert.Contains(t, plain, "Ran 1 command")
	assert.Contains(t, plain, "– Bash · Cancelled before execution ▸")
	assert.Contains(t, plain, "Ran 1 tool")
	assert.Contains(t, plain, "– Read file · Not permitted for this turn ▸")
	assert.Contains(t, plain, "– Edit file · Blocked by recipe ▸")
	assert.Contains(t, plain, "✓ Check time ▸")
	assert.NotContains(t, plain, "extension")
	assert.NotContains(t, plain, "echo test")
	assert.NotContains(t, plain, "technical detail")
	assert.NotContains(t, plain, "2026-")
	m.detailRegions = regions
	require.True(t, m.toggleDetailAt(regions[1].line))
	content, _ = m.renderTranscript()
	assert.Contains(t, content, "echo test")
	assert.Contains(t, content, "technical detail")
	assert.NotContains(t, content, "restricted")
	m.toggleAllDetails()
	content, _ = m.renderTranscript()
	assert.Contains(t, content, "2026-03-02T20:00:00Z")
}

func TestStreamToolOutcomeHeaders(t *testing.T) {
	m := newThemeTestModel(t, Config{})
	for _, test := range []struct {
		name    string
		outcome tooltypes.ToolOutcome
		header  string
	}{
		{"file_write", tooltypes.OutcomeBlockedByExtension, "– Write file · Blocked by extension"},
		{"apply_patch", tooltypes.OutcomeInvalidInput, "✗ Apply patch · Invalid input"},
		{"code_execute", tooltypes.OutcomeCancelled, "– Run code · Cancelled"},
		{"run_task", tooltypes.OutcomeUnknown, "! Run task · Outcome unknown"},
		{"MyPlugin.query", tooltypes.OutcomeBlocked, "– MyPlugin.query · Not permitted for this turn"},
		{"mcp__server__tool", tooltypes.OutcomeCancelled, "– mcp__server__tool · Cancelled"},
	} {
		m.applyChatEvent(chat.ChatEvent{Kind: "tool-use", ToolCallID: test.name, ToolName: test.name, Input: `{"hidden":true}`})
		m.applyChatEvent(chat.ChatEvent{
			Kind: "tool-result", ToolCallID: test.name,
			ToolResult: &tooltypes.StructuredToolResult{ToolName: test.name, Outcome: test.outcome, Error: "raw diagnostic"},
		})
		content, _ := m.renderTranscript()
		assert.Contains(t, xansi.Strip(content), test.header+" ▸")
		assert.NotContains(t, content, "hidden")
		assert.NotContains(t, content, "raw diagnostic")
	}
	content, _ := m.renderTranscript()
	warning, _ := styleSequences(uiNotificationWarningTitleStyle)
	failure, _ := styleSequences(steeringErrorStyle)
	assert.Contains(t, content, warning+"! Run task")
	assert.Contains(t, content, failure+"✗ Apply patch")
	m.toggleAllDetails()
	content, _ = m.renderTranscript()
	assert.Equal(t, 6, strings.Count(content, "raw diagnostic"))
	assert.Equal(t, 6, strings.Count(content, "hidden"))
}

func TestClockSleepStream(t *testing.T) {
	m := newThemeTestModel(t, Config{})
	for _, test := range []struct {
		input, active, complete string
		outcome                 tooltypes.ToolOutcome
	}{
		{`{"seconds":1}`, "Waiting up to 1 second", "Wait complete", ""},
		{`{"seconds":60}`, "Waiting up to 60 seconds", "Wait interrupted by user message", tooltypes.OutcomeInterruptedByUser},
	} {
		m.applyChatEvent(chat.ChatEvent{Kind: "tool-use", ToolCallID: test.input, ToolName: "clock_sleep", Input: test.input})
		content, _ := m.renderTranscript()
		assert.Contains(t, xansi.Strip(content), test.active+"… ▸")
		assert.NotContains(t, content, test.input)
		m.applyChatEvent(chat.ChatEvent{
			Kind: "tool-update", ToolCallID: test.input,
			ToolResult: &tooltypes.StructuredToolResult{ToolName: "clock_sleep", Success: true, Timestamp: time.Unix(0, 0)},
		})
		m.toggleAllDetails()
		content, _ = m.renderTranscript()
		assert.Contains(t, content, test.input)
		assert.NotContains(t, content, "1970-", "a progress snapshot is not the final clock time")
		m.toggleAllDetails()
		m.applyChatEvent(chat.ChatEvent{
			Kind: "tool-result", ToolCallID: test.input,
			ToolResult: &tooltypes.StructuredToolResult{
				ToolName: "clock_sleep", Success: true, Data: "2026-01-01T00:00:00Z", Outcome: test.outcome,
			},
		})
		content, _ = m.renderTranscript()
		assert.Contains(t, xansi.Strip(content), "✓ "+test.complete+" ▸")
		assert.NotContains(t, content, "2026-")
	}
	m.toggleAllDetails()
	content, _ := m.renderTranscript()
	assert.Equal(t, 2, strings.Count(content, "2026-01-01T00:00:00Z"))
}

func TestCodeExecutionOutcomeFolds(t *testing.T) {
	m := newThemeTestModel(t, Config{})
	m.width, m.height = 150, 60
	m.resize()
	calls := []tooltypes.CodeExecutionCall{
		{
			ToolName: "bash", Status: "blocked", Input: json.RawMessage(`{"description":"Hidden command","command":"pwd"}`),
			Result: &tooltypes.StructuredToolResult{Outcome: tooltypes.OutcomeBlockedByRecipe, Error: "technical reason"},
		},
		{ToolName: "file_read", Status: "blocked"},
		{ToolName: "file_write", Status: "unknown", ErrorKind: "cancelled"},
		{ToolName: "file_edit", Status: "failed", ErrorKind: "cancelled"},
		{ToolName: "apply_patch", Status: "cancelled", DisplayOutcome: tooltypes.OutcomeCancelledBeforeExecution, DetailsOmitted: true},
		{ToolName: "web_fetch", Status: "failed", ErrorKind: "invalid_input"},
		{ToolName: "clock_sleep", Status: "running", Input: json.RawMessage(`{"seconds":60}`)},
	}
	result := &tooltypes.StructuredToolResult{
		ToolName: "code_execute", Success: true, Metadata: tooltypes.CodeExecutionMetadata{Calls: calls},
	}
	m.applyChatEvent(chat.ChatEvent{Kind: "tool-update", ToolCallID: "parent", ToolResult: result})
	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)
	assert.Contains(t, plain, "! Code execution ▾")
	assert.Contains(t, plain, "7 tool calls · 1 failed · 2 blocked · 2 cancelled · 1 unknown · 1 running")
	assert.Contains(t, plain, "– Bash · Blocked by recipe ▸")
	assert.Contains(t, plain, "– Read file · Not permitted for this turn ▸")
	assert.Contains(t, plain, "! Write file · Outcome unknown ▸")
	assert.Contains(t, plain, "– Edit file · Cancelled ▸")
	assert.Contains(t, plain, "– Apply patch · Cancelled before execution ▸")
	assert.Contains(t, plain, "✗ Web fetch · Invalid input ▸")
	assert.Contains(t, plain, "Waiting up to 60 seconds… ▸")
	assert.NotContains(t, plain, "Hidden command")
	assert.NotContains(t, plain, "technical reason")

	calls[6].Status = "completed"
	calls[6].Result = &tooltypes.StructuredToolResult{
		ToolName: "clock_sleep", Success: true, Outcome: tooltypes.OutcomeInterruptedByUser,
		Timestamp: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	result.Success, result.Outcome = false, tooltypes.OutcomeCancelled
	m.applyChatEvent(chat.ChatEvent{Kind: "tool-result", ToolCallID: "parent", ToolResult: result})
	content, regions := m.renderTranscript()
	require.Len(t, regions, 1)
	assert.Contains(t, xansi.Strip(content), "! Run code · Cancelled ▸")
	m.detailRegions = regions
	require.True(t, m.toggleDetailAt(regions[0].line))
	content, _ = m.renderTranscript()
	assert.Contains(t, content, "Wait interrupted by user message ▸")
	assert.NotContains(t, content, "2026-")
	m.toggleAllDetails()
	content, _ = m.renderTranscript()
	assert.Contains(t, content, "2026-01-01T00:00:00Z")
	assert.Contains(t, content, "exceeded the storage limit")
	assert.Contains(t, content, "technical reason")
	assert.Contains(t, content, "pwd")
}
