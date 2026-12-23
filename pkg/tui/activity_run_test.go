package tui

import (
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
	oneStart, oneFinish := bashEvents("one", "git status", "clean tree")
	twoStart, twoFinish := bashEvents("two", "go test", "ok")
	threeStart, threeFinish := bashEvents("three", "git push", "done")

	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-start"})
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-delta", Delta: "Check the tree"})
	content := renderPlainTranscript(&m)
	assert.Contains(t, content, "Thinking… ▾")
	assert.Contains(t, content, "Check the tree", "live progress stays visible")

	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-end"})
	m.applyChatEvent(chat.ChatEvent{Kind: "text-delta", Delta: "\n\n"})
	m.applyChatEvent(oneStart)
	content = renderPlainTranscript(&m)
	assert.Contains(t, content, "✓ Had 1 Thought ▸")
	assert.Contains(t, content, "Running 1 command… ▾")

	m.applyChatEvent(oneFinish)
	assert.Equal(t, "✓ Used 1 tool · had 1 thought ▸\n", renderPlainTranscript(&m), "blank text does not split a run")

	m.applyChatEvent(twoStart)
	content = renderPlainTranscript(&m)
	assert.True(t, strings.HasPrefix(content, "✓ Used 1 tool · had 1 thought ▸\n\n"), "the next call leaves finished steps folded")
	assert.Contains(t, content, "Running 1 command… ▾")

	m.applyChatEvent(twoFinish)
	m.applyChatEvent(chat.ChatEvent{Kind: "text-delta", Delta: "All good."})
	m.applyChatEvent(threeStart)
	m.applyChatEvent(threeFinish)
	assert.Equal(t,
		"✓ Used 2 tools · had 1 thought ▸\n\nAll good.\n\n✓ Used 1 tool ▸\n",
		renderPlainTranscript(&m), "agent text separates runs",
	)
}

func TestActivityRunKeepsFoldChoices(t *testing.T) {
	m := newSizedTestModel(t, Config{}, 100, 60)
	run := func(id, command string) {
		start, finish := bashEvents(id, command, command+" output")
		m.applyChatEvent(start)
		m.applyChatEvent(finish)
	}
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-start"})
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-delta", Delta: "Reading this"})
	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-end"})
	clickTranscript(t, &m, "Had 1 Thought")
	run("one", "pwd")
	content := renderPlainTranscript(&m)
	assert.Contains(t, content, "✓ Used 1 tool · had 1 thought ▾")
	assert.Contains(t, content, "Reading this", "folding must not hide a step the user opened")

	clickTranscript(t, &m, "Had 1 Thought")
	content = renderPlainTranscript(&m)
	assert.NotContains(t, content, "Reading this")
	assert.Contains(t, content, "  ✓ Ran 1 command ▸", "closing one step leaves its run open")

	clickTranscript(t, &m, "had 1 thought")
	run("two", "ls")
	assert.Equal(t, "✓ Used 2 tools · had 1 thought ▸\n", renderPlainTranscript(&m))

	m.toggleAllDetails()
	clickTranscript(t, &m, "Had 1 Thought")
	assert.Contains(t, renderPlainTranscript(&m), "pwd output", "closing the first step keeps an expanded run open")
	m.toggleAllDetails()
	m.toggleAllDetails()
	assert.Equal(t, "✓ Used 2 tools · had 1 thought ▸\n", renderPlainTranscript(&m), "collapse-all folds runs again")
}

func TestFoldChoicesSurviveHistoryReload(t *testing.T) {
	saved := []conversations.StreamableMessage{
		{Kind: "thinking", Role: "assistant", Content: "Plan the change"},
		{Kind: "tool-use", ToolCallID: "one", ToolName: "bash", Input: `{"command":"git status"}`},
		{Kind: "tool-result", ToolCallID: "one", ToolName: "bash", Content: "clean tree"},
		{Kind: "text", Role: "assistant", Content: "Now the checks."},
		{Kind: "tool-use", ToolCallID: "two", ToolName: "bash", Input: `{"command":"go test"}`},
		{Kind: "tool-result", ToolCallID: "two", ToolName: "bash", Content: "all passed"},
	}
	m := newSizedTestModel(t, Config{ConversationID: "conversation"}, 100, 60)
	m.entries = entriesFromHistory(saved)
	// Providers can stream a thought without its text, which is not saved.
	blank := assistantBlock{kind: blockThoughts, thoughts: []thoughtBlock{{done: true}}}
	m.entries[0].blocks = slices.Insert(m.entries[0].blocks, 0, blank)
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

	clickTranscript(t, &m, "had 2 thoughts")
	clickTranscript(t, &m, "Ran 1 command")
	content := reload()
	assert.Contains(t, content, "✓ Used 1 tool · had 1 thought ▾")
	assert.Contains(t, content, "clean tree")
	assert.NotContains(t, content, "Plan the change")
	assert.True(t, strings.HasSuffix(content, "✓ Used 1 tool ▸\n"), "runs the user left folded stay folded")

	m.toggleAllDetails()
	expanded := renderPlainTranscript(&m)
	assert.Contains(t, expanded, "all passed")
	assert.Equal(t, expanded, reload(), "expand-all survives a reload")

	start, finish := bashEvents("three", "git push", "done")
	m.applyChatEvent(start)
	m.applyChatEvent(finish)
	assert.Contains(t, renderPlainTranscript(&m), "✓ Used 2 tools ▾", "the turn continues the reloaded run")
}

func TestJoiningRunningTurnContinuesItsActivityRun(t *testing.T) {
	saved := []conversations.StreamableMessage{
		{Kind: "text", Role: "assistant", Content: "Looking."},
		{Kind: "tool-use", Role: "assistant", ToolCallID: "one", ToolName: "bash", Input: `{"command":"ls"}`},
		{Kind: "tool-result", ToolCallID: "one", ToolName: "bash", Content: "main.go"},
		{Kind: "thinking", Role: "assistant", Content: "Run the tests next"},
	}
	join := func(saved []conversations.StreamableMessage, events ...chat.ChatEvent) string {
		m := newSizedTestModel(t, Config{ConversationID: "conversation"}, 100, 60)
		m.step(initialHistoryMsg{
			conversationKey: m.activeConversationKey, conversationID: m.conversationID,
			loaded: true, entries: entriesFromHistory(saved),
		})
		for _, event := range events {
			m.applyChatEvent(event)
		}
		return renderPlainTranscript(&m)
	}
	start, finish := bashEvents("two", "go test", "ok")
	assert.Equal(t, "Looking.\n\n✓ Used 2 tools · had 1 thought ▸\n", join(saved, start, finish))
	assert.Equal(t, "Looking.\n\nNext reply.\n",
		join(saved[:1], chat.ChatEvent{Kind: "text-delta", Delta: "Next reply."}), "a finished reply stays separate",
	)
}

func TestActivityRunSummaryCountsCodeModeCalls(t *testing.T) {
	m := newSizedTestModel(t, Config{}, 100, 60)
	script := func(calls ...tooltypes.CodeExecutionCall) toolCall {
		return toolCall{name: "code_execute", done: true, structured: &tooltypes.StructuredToolResult{
			ToolName: "code_execute", Success: true,
			Metadata: tooltypes.CodeExecutionMetadata{Calls: calls},
		}}
	}
	m.entries = toolTranscript(
		script(
			tooltypes.CodeExecutionCall{ToolName: "bash", Status: "completed"},
			tooltypes.CodeExecutionCall{
				ToolName: "file_edit", Status: "completed",
				Result: &tooltypes.StructuredToolResult{
					ToolName: "file_edit", Success: true,
					Metadata: tooltypes.FileEditMetadata{FilePath: "a.go", UnifiedDiff: "@@ -1 +1,2 @@\n-old\n+new\n+more\n"},
				},
			},
			tooltypes.CodeExecutionCall{ToolName: "bash", Status: "failed"},
			tooltypes.CodeExecutionCall{ToolName: "bash", Status: "blocked"},
		),
		script(),
	)
	assert.Equal(t,
		"✓ Used 5 tools ▸  +2 -1 · 1 failed · 1 blocked\n",
		renderPlainTranscript(&m), "a script without calls counts as one tool",
	)
}

func TestActivityRunFitsNarrowTranscript(t *testing.T) {
	m := newSizedTestModel(t, Config{}, 40, 60)
	m.entries = toolTranscript(
		toolCall{name: "bash", input: `{"command":"printf '%s' a-long-command-that-must-wrap-somewhere"}`, done: true, result: strings.Repeat("output ", 20)},
		toolCall{name: "grep_tool", done: true, result: strings.Repeat("match ", 20)},
	)
	m.toggleAllDetails()
	for _, line := range strings.Split(renderPlainTranscript(&m), "\n") {
		assert.LessOrEqual(t, xansi.StringWidth(line), m.transcriptTextWidth(), line)
	}
}

func TestActivityRunSummaryColorsThoughtsLikeTheirRows(t *testing.T) {
	m := newSizedTestModel(t, Config{}, 100, 60)
	thoughts := assistantBlock{kind: blockThoughts, thoughts: []thoughtBlock{{text: "Plan", done: true}}}
	bash := func(outcome tooltypes.ToolOutcome) assistantBlock {
		return assistantBlock{kind: blockTools, tools: []toolCall{{
			name: "bash", done: true,
			structured: &tooltypes.StructuredToolResult{ToolName: "bash", Success: outcome == "", Outcome: outcome},
		}}}
	}
	summary := func(blocks ...assistantBlock) string {
		return m.renderToolGroupHeader(activityRunSummary(blocks, m.activitySteps(blocks, 0, len(blocks)), false))
	}
	tool, _ := styleSequences(toolHeaderStyle)
	thought, _ := styleSequences(thoughtHeaderStyle)
	warning, _ := styleSequences(uiNotificationWarningTitleStyle)

	mixed := summary(thoughts, bash(""))
	assert.Contains(t, mixed, tool+"✓ Used 1 tool")
	assert.Contains(t, mixed, thought+" · had 1 thought")
	assert.Contains(t, summary(thoughts), thought+"✓ ")
	assert.Contains(t, summary(thoughts, bash(tooltypes.OutcomeUnknown)), warning+" · had 1 thought", "a warning keeps one color")
}
