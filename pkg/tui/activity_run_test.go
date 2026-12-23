package tui

import (
	"encoding/json"
	"strings"
	"testing"

	xansi "github.com/charmbracelet/x/ansi"
	chat "github.com/jingkaihe/kodelet/pkg/chat"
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
	assert.Equal(t, "✓ Ran 1 command · 1 thought ▸\n", renderPlainTranscript(&m))

	think("Now run the tests")
	content = renderPlainTranscript(&m)
	assert.True(t, strings.HasPrefix(content, "✓ Ran 1 command · 1 thought ▸\n\n"))
	assert.Contains(t, content, "Thinking… ▾")
	assert.Contains(t, content, "Now run the tests", "live progress stays visible")

	m.applyChatEvent(chat.ChatEvent{Kind: "thinking-end"})
	m.applyChatEvent(chat.ChatEvent{Kind: "text-delta", Delta: "\n\n"})
	start, finish = bashEvents("two", "go test", "ok")
	m.applyChatEvent(start)
	m.applyChatEvent(finish)
	assert.Equal(t, "✓ Ran 2 commands · 2 thoughts ▸\n", renderPlainTranscript(&m), "blank text does not split a run")

	m.applyChatEvent(chat.ChatEvent{Kind: "text-delta", Delta: "All good."})
	start, finish = bashEvents("three", "git push", "done")
	m.applyChatEvent(start)
	m.applyChatEvent(finish)
	assert.Equal(t,
		"✓ Ran 2 commands · 2 thoughts ▸\n\nAll good.\n\n✓ Ran 1 command ▸\n",
		renderPlainTranscript(&m), "agent text separates runs",
	)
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
	assert.Contains(t, content, "✓ Ran 1 command · 1 thought ▾")
	assert.Contains(t, content, "Reading this", "folding must not hide a step the user opened")

	clickTranscript(t, &m, "Had 1 Thought")
	content = renderPlainTranscript(&m)
	assert.NotContains(t, content, "Reading this")
	assert.Contains(t, content, "  ✓ Ran 1 command ▸", "closing one step leaves its run open")

	clickTranscript(t, &m, "1 thought")
	assert.Equal(t, "✓ Ran 1 command · 1 thought ▸\n", renderPlainTranscript(&m))
	start, finish = bashEvents("two", "ls", "file.go")
	m.applyChatEvent(start)
	m.applyChatEvent(finish)
	assert.Equal(t, "✓ Ran 2 commands · 1 thought ▸\n", renderPlainTranscript(&m))

	m.toggleAllDetails()
	content = renderPlainTranscript(&m)
	assert.Contains(t, content, "Reading this")
	assert.Contains(t, content, "    $ pwd")
	assert.Contains(t, content, "    /workspace")
	clickTranscript(t, &m, "Had 1 Thought")
	assert.Contains(t, renderPlainTranscript(&m), "$ pwd", "closing the first step keeps an expanded run open")
	m.toggleAllDetails()
	m.toggleAllDetails()
	assert.Equal(t, "✓ Ran 2 commands · 1 thought ▸\n", renderPlainTranscript(&m), "collapse-all folds runs again")
}

func TestActivityRunSummaryCountsCodeModeCalls(t *testing.T) {
	m := newSizedTestModel(t, Config{}, 100, 60)
	edit := func(path string) *tooltypes.StructuredToolResult {
		return &tooltypes.StructuredToolResult{
			ToolName: "file_edit", Success: true,
			Metadata: tooltypes.FileEditMetadata{FilePath: path, UnifiedDiff: "@@ -1 +1,2 @@\n-old\n+new\n+more\n"},
		}
	}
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
			tooltypes.CodeExecutionCall{ToolName: "file_edit", Status: "completed", Result: edit("a.go")},
			tooltypes.CodeExecutionCall{ToolName: "file_edit", Status: "completed", Result: edit("a.go")},
			tooltypes.CodeExecutionCall{ToolName: "web_search", Status: "completed"},
		),
		thought,
		script(true,
			tooltypes.CodeExecutionCall{ToolName: "bash", Status: "failed"},
			tooltypes.CodeExecutionCall{
				ToolName: "file_edit", Status: "failed", Input: json.RawMessage(`{"file_path":"b.go"}`),
			},
			tooltypes.CodeExecutionCall{ToolName: "bash", Status: "blocked"},
		),
		thought,
		script(true),
	}}}
	assert.Equal(t,
		"✓ Edited 1 file · ran 2 commands · used 1 tool · 1 code execution · 3 thoughts ▸  +4 -2 · 3\nfailed · 1 blocked\n",
		renderPlainTranscript(&m), "long summaries wrap between words",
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
