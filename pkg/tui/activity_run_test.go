package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	xansi "github.com/charmbracelet/x/ansi"
	chat "github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openActivityRuns unfolds every run so a test can read its individual steps.
func openActivityRuns(m *model) {
	for _, entry := range m.entries {
		for index := range entry.blocks {
			entry.blocks[index].setRunExpanded(true)
		}
	}
}

// renderSteps renders with every run unfolded and returns the steps' regions.
func renderSteps(m *model) (string, []detailRegion) {
	openActivityRuns(m)
	m.refreshViewport(true)
	content, regions := m.renderTranscript()
	return content, slices.DeleteFunc(regions, func(region detailRegion) bool {
		return region.kind == detailActivityRun
	})
}

func renderPlainTranscript(m *model) string {
	m.refreshViewport(false)
	content, _ := m.renderTranscript()
	return xansi.Strip(content)
}

func clickTranscript(t *testing.T, m *model, header string) {
	t.Helper()
	lines := strings.Split(renderPlainTranscript(m), "\n")
	for _, region := range m.detailRegions {
		if strings.Contains(lines[region.line], header) {
			require.True(t, m.toggleDetailAt(region.line-m.viewport.YOffset()))
			return
		}
	}
	require.FailNow(t, "missing detail header", "%s in\n%s", header, strings.Join(lines, "\n"))
}

func bashEvents(id, command, output string) (chat.ChatEvent, chat.ChatEvent) {
	return chat.ChatEvent{
		Kind: "tool-use", ToolCallID: id, ToolName: "bash", Input: `{"command":"` + command + `"}`,
	}, chat.ChatEvent{
		Kind: "tool-result", ToolCallID: id,
		ToolResult: &tooltypes.StructuredToolResult{
			ToolName: "bash", Success: true,
			Metadata: tooltypes.BashMetadata{Command: command, Output: output},
		},
	}
}

func TestActivityRunFoldsFinishedStepsWhileStreaming(t *testing.T) {
	m := newSizedTestModel(t, Config{}, 100, 60)
	think := func(text string) {
		m.applyChatEvent(chat.ChatEvent{Kind: "thinking-start"})
		m.applyChatEvent(chat.ChatEvent{Kind: "thinking-delta", Delta: text})
	}
	start, finish := bashEvents("one", "git status", "clean tree")

	think("Check the tree")
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-end"})
	m.applyChatEvent(start)
	content := renderPlainTranscript(&m)
	assert.Contains(t, content, "✓ Had 1 Thought ▸", "a single finished step needs no summary")
	assert.Contains(t, content, "Running 1 command… ▾")
	assert.Contains(t, content, "$ git status")

	m.applyChatEvent(finish)
	assert.Equal(t, "✓ Used 1 tool · had 1 thought ▸\n", renderPlainTranscript(&m))

	think("Now run the tests")
	content = renderPlainTranscript(&m)
	assert.True(t, strings.HasPrefix(content, "✓ Used 1 tool · had 1 thought ▸\n\n"))
	assert.Contains(t, content, "Thinking… ▾")
	assert.Contains(t, content, "Now run the tests", "live progress stays visible")

	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-end"})
	m.applyChatEvent(chat.ChatEvent{Kind: "text-delta", Delta: "\n\n"})
	start, finish = bashEvents("two", "go test", "ok")
	m.applyChatEvent(start)
	m.applyChatEvent(finish)
	assert.Equal(t, "✓ Used 2 tools · had 2 thoughts ▸\n", renderPlainTranscript(&m), "blank text does not split a run")

	m.applyChatEvent(chat.ChatEvent{Kind: "text-delta", Delta: "All good."})
	start, finish = bashEvents("three", "git push", "done")
	m.applyChatEvent(start)
	m.applyChatEvent(finish)
	assert.Equal(t,
		"✓ Used 2 tools · had 2 thoughts ▸\n\nAll good.\n\n✓ Used 1 tool ▸\n",
		renderPlainTranscript(&m), "agent text separates runs",
	)
}

func TestRunningCallDoesNotHoldFinishedNeighborsOpen(t *testing.T) {
	for _, tool := range []struct{ name, running, folded string }{
		{"code_execute", "Code execution ▾", "✓ Used 2 tools · had 1 thought ▸\n"},
		{"bash", "Running 1 command… ▾", "✓ Used 2 tools · had 1 thought ▸\n"},
		{"grep_tool", "Running 1 tool… ▾", "✓ Used 2 tools · had 1 thought ▸\n"},
	} {
		t.Run(tool.name, func(t *testing.T) {
			m := newSizedTestModel(t, Config{}, 100, 60)
			start := func(id string) {
				m.applyChatEvent(chat.ChatEvent{Kind: "tool-use", ToolCallID: id, ToolName: tool.name, Input: "{}"})
			}
			finish := func(id string) {
				result := &tooltypes.StructuredToolResult{ToolName: tool.name, Success: true}
				if tool.name == "code_execute" {
					result.Metadata = tooltypes.CodeExecutionMetadata{
						Calls: []tooltypes.CodeExecutionCall{{CallID: id, ToolName: "bash", Status: "completed"}},
					}
				}
				m.applyChatEvent(chat.ChatEvent{Kind: "tool-result", ToolCallID: id, ToolResult: result})
			}
			m.applyChatEvent(chat.ChatEvent{Kind: "thinking-start"})
			m.applyChatEvent(chat.ChatEvent{Kind: "thinking-delta", Delta: "Plan"})
			m.applyChatEvent(chat.ChatEvent{Kind: "thinking-end"})
			start("one")
			finish("one")
			folded := renderPlainTranscript(&m)
			assert.Contains(t, folded, " · had 1 thought ▸\n")

			start("two")
			content := renderPlainTranscript(&m)
			assert.True(t, strings.HasPrefix(content, folded+"\n"), "the next call leaves finished steps folded:\n%s", content)
			assert.Contains(t, content, tool.running)

			finish("two")
			assert.Equal(t, tool.folded, renderPlainTranscript(&m))
		})
	}
}

func TestActivityRunKeepsFoldChoices(t *testing.T) {
	m := newSizedTestModel(t, Config{}, 100, 60)
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-start"})
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-delta", Delta: "Reading this"})
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-end"})
	clickTranscript(t, &m, "Had 1 Thought")
	start, finish := bashEvents("one", "pwd", "/workspace")
	m.applyChatEvent(start)
	m.applyChatEvent(finish)
	content := renderPlainTranscript(&m)
	assert.Contains(t, content, "✓ Used 1 tool · had 1 thought ▾")
	assert.Contains(t, content, "Reading this", "folding must not hide a step the user opened")

	clickTranscript(t, &m, "Had 1 Thought")
	content = renderPlainTranscript(&m)
	assert.NotContains(t, content, "Reading this")
	assert.Contains(t, content, "  ✓ Ran 1 command ▸", "closing one step leaves its run open")

	clickTranscript(t, &m, "had 1 thought")
	assert.Equal(t, "✓ Used 1 tool · had 1 thought ▸\n", renderPlainTranscript(&m))
	start, finish = bashEvents("two", "ls", "file.go")
	m.applyChatEvent(start)
	m.applyChatEvent(finish)
	assert.Equal(t, "✓ Used 2 tools · had 1 thought ▸\n", renderPlainTranscript(&m))

	m.toggleAllDetails()
	content = renderPlainTranscript(&m)
	assert.Contains(t, content, "Reading this")
	assert.Contains(t, content, "    $ pwd")
	assert.Contains(t, content, "    /workspace")
	clickTranscript(t, &m, "Had 1 Thought")
	assert.Contains(t, renderPlainTranscript(&m), "$ pwd", "closing the first step keeps an expanded run open")
	m.toggleAllDetails()
	m.toggleAllDetails()
	assert.Equal(t, "✓ Used 2 tools · had 1 thought ▸\n", renderPlainTranscript(&m), "collapse-all folds runs again")
}

func TestFoldChoicesSurviveHistoryReload(t *testing.T) {
	m := newSizedTestModel(t, Config{ConversationID: "conversation"}, 100, 80)
	patch := &tooltypes.StructuredToolResult{
		ToolName: "apply_patch", Success: true,
		Metadata: tooltypes.ApplyPatchMetadata{Changes: []tooltypes.ApplyPatchChange{
			{Path: "first.go", Operation: "update", UnifiedDiff: "@@ -1 +1 @@\n-old-first\n+new-first\n"},
			{Path: "second.go", Operation: "update", UnifiedDiff: "@@ -1 +1 @@\n-old-second\n+new-second\n"},
		}},
	}
	script := &tooltypes.StructuredToolResult{
		ToolName: "code_execute", Success: true,
		Metadata: tooltypes.CodeExecutionMetadata{Calls: []tooltypes.CodeExecutionCall{
			{CallID: "child", ToolName: "file_read", Status: "completed"},
		}},
	}
	oneStart, oneFinish := bashEvents("one", "git status", "clean tree")
	twoStart, twoFinish := bashEvents("two", "go test", "all passed")
	var saved []conversations.StreamableMessage
	apply := func(events ...chat.ChatEvent) {
		for _, event := range events {
			m.applyChatEvent(event)
			message := conversations.StreamableMessage{
				Kind: event.Kind, Role: "assistant", Content: event.Delta,
				ToolCallID: event.ToolCallID, ToolName: event.ToolName, Input: event.Input,
			}
			switch event.Kind {
			case "thinking-delta":
				message.Kind = "thinking"
			case "text-delta":
				message.Kind = "text"
			case "tool-result":
				payload, err := json.Marshal(event.ToolResult)
				require.NoError(t, err)
				message.Content = string(payload)
			case "tool-use":
			default:
				continue
			}
			if message.Kind != "thinking" || strings.TrimSpace(message.Content) != "" {
				saved = append(saved, message)
			}
		}
	}
	think := func(text string) {
		apply(
			chat.ChatEvent{Kind: "thinking-start"},
			chat.ChatEvent{Kind: "thinking-delta", Delta: text},
			chat.ChatEvent{Kind: "thinking-end"},
		)
	}
	think("") // Providers can stream a thought without its text.
	apply(oneStart, oneFinish)
	think("Plan the change\n")
	apply(
		chat.ChatEvent{Kind: "tool-use", ToolCallID: "patch", ToolName: "apply_patch"},
		chat.ChatEvent{Kind: "tool-result", ToolCallID: "patch", ToolResult: patch},
		chat.ChatEvent{Kind: "text-delta", Delta: "Now the checks."},
		twoStart, twoFinish,
		chat.ChatEvent{Kind: "tool-use", ToolCallID: "script", ToolName: "code_execute", Input: `{"code":"return 42;"}`},
		chat.ChatEvent{Kind: "tool-result", ToolCallID: "script", ToolResult: script},
		chat.ChatEvent{Kind: "text-delta", Delta: "Once more."},
	)
	think("Plan the change")
	apply(chat.ChatEvent{Kind: "tool-use", ToolCallID: "three", ToolName: "bash"})
	apply(chat.ChatEvent{Kind: "tool-result", ToolCallID: "three", ToolResult: oneFinish.ToolResult})

	reload := func() string {
		m.streamRunID, m.streamTurn = 1, m.streamTurn+1
		m.step(conversationHistoryRefreshMsg{
			runID: 1, turn: m.streamTurn,
			history: initialHistoryMsg{
				conversationKey: m.activeConversationKey, conversationID: m.conversationID,
				loaded: true, entries: entriesFromHistory(saved),
			},
		})
		return renderPlainTranscript(&m)
	}

	clickTranscript(t, &m, "Used 2 tools · had 2 thoughts")
	clickTranscript(t, &m, "second.go")
	content := reload()
	assert.Contains(t, content, "✓ Used 2 tools · had 1 thought ▾")
	assert.Contains(t, content, "new-second")
	assert.NotContains(t, content, "new-first")
	assert.Contains(t, content, "✓ Used 2 tools ▸", "runs the user left folded stay folded")

	clickTranscript(t, &m, "Had 1 Thought")
	clickTranscript(t, &m, "Used 2 tools ▸")
	clickTranscript(t, &m, "Code execution ▸")
	clickTranscript(t, &m, "Code ▸")
	content = reload()
	assert.Equal(t, 1, strings.Count(content, "Plan the change"), "a repeated thought keeps its own state")
	assert.Contains(t, content, "return 42;")

	clickTranscript(t, &m, "Used 2 tools · had 1 thought")
	assert.Contains(t, reload(), "✓ Used 2 tools · had 1 thought ▸")
	m.toggleAllDetails()
	expanded := renderPlainTranscript(&m)
	assert.Contains(t, expanded, "all passed")
	assert.Equal(t, expanded, reload(), "expand-all survives a reload")
}

func TestJoiningRunningTurnContinuesItsActivityRun(t *testing.T) {
	saved := []conversations.StreamableMessage{
		{Kind: "text", Role: "user", Content: "Fix the tests"},
		{Kind: "text", Role: "assistant", Content: "Looking."},
		{Kind: "tool-use", Role: "assistant", ToolCallID: "one", ToolName: "bash", Input: `{"command":"ls"}`},
		{Kind: "tool-result", ToolCallID: "one", ToolName: "bash", Content: "main.go"},
		{Kind: "thinking", Role: "assistant", Content: "Run the tests next"},
	}
	start, finish := bashEvents("two", "go test", "ok")
	for _, test := range []struct {
		name string
		load func(*model, initialHistoryMsg)
	}{
		{"opened mid-turn", func(m *model, history initialHistoryMsg) { m.step(history) }},
		{"reconnected mid-turn", func(m *model, history initialHistoryMsg) {
			m.streamRunID = 1
			m.step(conversationHistoryRefreshMsg{runID: 1, turn: m.streamTurn, history: history})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := newSizedTestModel(t, Config{ConversationID: "conversation"}, 100, 60)
			test.load(&m, initialHistoryMsg{
				conversationKey: m.activeConversationKey, conversationID: m.conversationID,
				loaded: true, entries: entriesFromHistory(saved),
			})
			m.applyChatEvent(start)
			content := renderPlainTranscript(&m)
			assert.Contains(t, content, "✓ Used 1 tool · had 1 thought ▸")
			assert.Contains(t, content, "Running 1 command… ▾")
			m.applyChatEvent(finish)
			content = renderPlainTranscript(&m)
			assert.True(t, strings.HasSuffix(content, "Looking.\n\n✓ Used 2 tools · had 1 thought ▸\n"), content)

			m.applyChatEvent(chat.ChatEvent{Kind: "text-delta", Delta: "Fixed."})
			m.applyChatEvent(chat.ChatEvent{Kind: "user-message", Content: "Thanks"})
			m.applyChatEvent(chat.ChatEvent{Kind: "text-delta", Delta: "Any time."})
			assert.Contains(t, renderPlainTranscript(&m), "Fixed.\n\n┃ Thanks\n\nAny time.")
		})
	}

	m := newSizedTestModel(t, Config{ConversationID: "conversation"}, 100, 60)
	m.step(initialHistoryMsg{
		conversationKey: m.activeConversationKey, conversationID: m.conversationID,
		loaded: true, entries: entriesFromHistory(saved[:2]),
	})
	m.applyChatEvent(chat.ChatEvent{Kind: "text-delta", Delta: "Next reply."})
	assert.Contains(t, renderPlainTranscript(&m), "Looking.\n\nNext reply.", "a finished reply stays separate")
}

func TestActivityRunSummaryCountsCodeModeCalls(t *testing.T) {
	m := newSizedTestModel(t, Config{}, 100, 60)
	script := func(failed bool, calls ...tooltypes.CodeExecutionCall) assistantBlock {
		return assistantBlock{kind: blockTools, tools: []toolCall{{
			name: "code_execute", done: true, failed: failed,
			structured: &tooltypes.StructuredToolResult{
				ToolName: "code_execute", Success: !failed,
				Metadata: tooltypes.CodeExecutionMetadata{Calls: calls},
			},
		}}}
	}
	thought := assistantBlock{kind: blockThoughts, thoughts: []thoughtBlock{{text: "Plan", done: true}}}
	m.entries = []chatEntry{{kind: entryAssistant, blocks: []assistantBlock{
		thought,
		script(false,
			tooltypes.CodeExecutionCall{ToolName: "bash", Status: "completed"},
			tooltypes.CodeExecutionCall{
				ToolName: "file_edit", Status: "completed",
				Result: &tooltypes.StructuredToolResult{
					ToolName: "file_edit", Success: true,
					Metadata: tooltypes.FileEditMetadata{FilePath: "a.go", UnifiedDiff: "@@ -1 +1,2 @@\n-old\n+new\n+more\n"},
				},
			},
			tooltypes.CodeExecutionCall{ToolName: "web_search", Status: "completed"},
		),
		thought,
		script(true,
			tooltypes.CodeExecutionCall{ToolName: "bash", Status: "failed"},
			tooltypes.CodeExecutionCall{ToolName: "file_edit", Status: "failed"},
			tooltypes.CodeExecutionCall{ToolName: "bash", Status: "blocked"},
		),
		thought,
		script(true),
	}}}
	assert.Equal(t,
		"✓ Used 7 tools · had 3 thoughts ▸  +2 -1 · 3 failed · 1 blocked\n",
		renderPlainTranscript(&m), "a script without calls counts as one tool",
	)
}

func TestActivityRunFitsNarrowTranscript(t *testing.T) {
	m := newSizedTestModel(t, Config{}, 40, 60)
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-start"})
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-delta", Delta: strings.Repeat("plan ", 20)})
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-end"})
	for _, id := range []string{"one", "two"} {
		m.applyChatEvent(chat.ChatEvent{Kind: "tool-result", ToolCallID: id, ToolResult: &tooltypes.StructuredToolResult{
			ToolName: "bash", Outcome: tooltypes.OutcomeUnknown,
		}})
	}
	assert.Equal(t, "! Used 2 tools · had 1 thought ▸  2\nunknown\n", renderPlainTranscript(&m), "long summaries wrap between words")

	m.entries = toolTranscript(
		toolCall{name: "bash", input: `{"command":"printf '%s' a-long-command-that-must-wrap-somewhere"}`, done: true, result: strings.Repeat("output ", 20)},
		toolCall{name: "grep_tool", done: true, result: strings.Repeat("match ", 20)},
	)
	m.toggleAllDetails()
	for _, line := range strings.Split(renderPlainTranscript(&m), "\n") {
		assert.LessOrEqual(t, xansi.StringWidth(line), m.transcriptTextWidth(), line)
	}
}
