package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderTranscriptDetailsAndMouseToggle(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{
			{kind: blockThoughts, thoughts: []thoughtBlock{{text: "hidden thought", done: true}}},
			{kind: blockTools, tools: []toolCall{{name: "bash", input: "{\n  \"command\": \"pwd\"\n}", result: "ok", done: true}}},
		},
	}}

	m.refreshViewport(true)
	content, regions := m.renderTranscript()
	require.Len(t, regions, 2)
	assert.Contains(t, content, "Had 1 Thought")
	assert.Contains(t, content, "Ran 1 command")
	assert.NotContains(t, content, "hidden thought")

	assert.True(t, m.toggleDetailAt(regions[0].line))
	content, _ = m.renderTranscript()
	assert.Contains(t, content, "hidden thought")

	m.toggleAllDetails()
	content, _ = m.renderTranscript()
	assert.Contains(t, content, "$ pwd")
	assert.Contains(t, content, "ok")
}

func TestRenderCompactionDetails(t *testing.T) {
	m := newModel(t.Context(), Config{})
	t.Cleanup(m.cancel)
	m.width, m.height = 100, 40
	m.resize()
	m.entries = []chatEntry{
		compactionEntry(llmtypes.CompactionMarker{ID: "compact-1", Method: "api"}),
		compactionEntry(llmtypes.CompactionMarker{ID: "compact-2", Method: "summary", Summary: "Important summary details"}),
	}
	m.refreshViewport(true)
	content, regions := m.renderTranscript()
	plain := xansi.Strip(content)
	assert.Equal(t, 2, strings.Count(plain, "Context compacted"))
	assert.Contains(t, plain, "✓ Context compacted\n")
	assert.Contains(t, plain, "✓ Context compacted ▸")
	assert.NotContains(t, plain, "Important summary details")
	require.Len(t, regions, 1, "API compaction has no summary to expand")
	assert.Equal(t, detailCompaction, regions[0].kind)

	assert.True(t, m.toggleDetailAt(regions[0].line))
	content, _ = m.renderTranscript()
	assert.Contains(t, xansi.Strip(content), "Important summary details")
	assert.Contains(t, xansi.Strip(content), "✓ Context compacted ▾")
	m.toggleAllDetails()
	content, _ = m.renderTranscript()
	assert.NotContains(t, xansi.Strip(content), "Important summary details")
	m.toggleAllDetails()
	assert.True(t, m.entries[1].blocks[0].expanded)
	assert.False(t, m.entries[0].blocks[0].expanded)
}

func TestRenderResourceReloadMarker(t *testing.T) {
	m := newModel(t.Context(), Config{})
	t.Cleanup(m.cancel)
	m.width, m.height = 80, 24
	m.resize()
	m.entries = []chatEntry{resourceReloadEntry("reload-1", "", false)}

	content, regions := m.renderTranscript()
	assert.Contains(t, content, thoughtHeaderStyle.Render("✓ Resources reloaded"))
	assert.Equal(t, "✓ Resources reloaded\n", xansi.Strip(content))
	assert.Empty(t, regions, "reload markers have no expandable details")
	m.toggleAllDetails()
	assert.False(t, m.entries[0].blocks[0].expanded)

	m.entries = []chatEntry{resourceReloadEntry("reload-2", "Resource reload refused: cannot reload while background workers are retained; release background leases first", true)}
	content, _ = m.renderTranscript()
	plain := xansi.Strip(content)
	assert.True(t, strings.HasPrefix(plain, "✗ Resource reload refused: cannot reload"))
	assert.Contains(t, strings.Join(strings.Fields(plain), " "), "release background leases first")
	for _, line := range strings.Split(strings.TrimSuffix(plain, "\n"), "\n") {
		assert.LessOrEqual(t, xansi.StringWidth(line), m.transcriptTextWidth(), "long outcomes wrap to the transcript")
	}
}

func TestRenderTranscriptImageAttachments(t *testing.T) {
	m := newModel(context.Background(), Config{ServerURL: "https://connected.example/kodelet"})
	t.Cleanup(m.cancel)
	m.width = 140
	m.height = 40
	m.resize()
	viewed := &tooltypes.StructuredToolResult{
		ToolName: "view_image",
		Success:  true,
		Metadata: &tooltypes.ViewImageMetadata{
			Path:       "/tmp/screenshot.png",
			ArtifactID: "internal-artifact-1",
			MimeType:   "image/png",
			Detail:     "original",
			ImageSize:  tooltypes.ImageDimensions{Width: 1536, Height: 1024},
		},
		Attachments: []tooltypes.ToolAttachment{{
			Type:       "image",
			ArtifactID: "internal-artifact-1",
			ShortCode:  "inspected",
			ViewURL:    "/i/inspected",
			MimeType:   "image/png",
		}},
	}
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockTools,
			tools: []toolCall{
				{name: "grep_tool", done: true},
				{
					name:   "draw_chart",
					done:   true,
					result: "Generated a chart using 20 measurements.",
					structured: &tooltypes.StructuredToolResult{
						ToolName: "draw_chart",
						Success:  true,
						Attachments: []tooltypes.ToolAttachment{
							{
								Type:       "image",
								ArtifactID: "internal-artifact-1",
								ShortCode:  "public",
								ViewURL:    "https://images.example/i/public",
								Filename:   "chart.png",
								Width:      1536,
								Height:     1024,
							},
							{
								Type:       "image",
								ArtifactID: "internal-artifact-2",
								ShortCode:  "second",
								ViewURL:    "/i/second",
							},
						},
					},
				},
				{
					name:       "view_image",
					input:      `{"path":"/tmp/screenshot.png"}`,
					done:       true,
					result:     structuredToolResultText(viewed),
					structured: viewed,
				},
				{
					name:   "glob_tool",
					done:   true,
					result: "file list",
				},
			},
		}},
	}}

	m.refreshViewport(true)
	content, regions := m.renderTranscript()
	plain := xansi.Strip(content)
	require.Len(t, regions, 4)
	assert.Contains(t, plain,
		"\nGenerated image - https://images.example/i/public\nGenerated image - https://connected.example/kodelet/i/second\n",
	)
	assert.NotContains(t, plain, "/i/inspected")
	assert.NotContains(t, plain, "internal-artifact")
	assert.NotContains(t, plain, "Artifact ID:")
	assert.NotContains(t, plain, "chart.png")
	assert.NotContains(t, plain, "1536")
	assert.NotContains(t, plain, "20 measurements")
	assert.Equal(t, "✓ Viewed image /tmp/screenshot.png ▸", strings.Split(plain, "\n")[regions[2].line])

	assert.True(t, m.toggleDetailAt(regions[1].line))
	m.refreshViewport(false)
	content, regions = m.renderTranscript()
	assert.Contains(t, xansi.Strip(content), "20 measurements")

	assert.True(t, m.toggleDetailAt(regions[2].line))
	m.refreshViewport(false)
	content, regions = m.renderTranscript()
	lines := strings.Split(xansi.Strip(content), "\n")
	assert.Equal(t, "✓ Viewed image /tmp/screenshot.png ▾\n  https://connected.example/kodelet/i/inspected",
		strings.TrimSpace(strings.Join(lines[regions[2].line:regions[3].line], "\n")),
	)
	assert.True(t, m.toggleDetailAt(regions[2].line))
	content, _ = m.renderTranscript()
	assert.NotContains(t, xansi.Strip(content), "/i/inspected")

	m.width = 32
	m.resize()
	content, regions = m.renderTranscript()
	plain = xansi.Strip(content)
	assert.Contains(t, strings.ReplaceAll(plain, "\n", ""), "https://connected.example/kodelet/i/second")
	assert.True(t, strings.HasPrefix(strings.Split(plain, "\n")[regions[2].line], "✓ Viewed image /tmp/screenshot.png"))
}

func TestRenderTranscriptImageAttachmentErrors(t *testing.T) {
	for _, tt := range []struct {
		name, toolName, error, header string
		folded                        bool
	}{
		{"generated upload failure", "draw_chart", "", "Image unavailable - Upload interrupted", false},
		{"generation failure", "draw_chart", "Chart generation failed", "Image unavailable - Upload interrupted", false},
		{"viewed upload failure", "view_image", "", "✓ Viewed image image.png ▸", true},
		{"inspection failure", "view_image", "Image could not be inspected", "✗ Viewed image image.png ▾", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := newModel(t.Context(), Config{})
			t.Cleanup(m.cancel)
			m.width, m.height = 100, 24
			m.resize()
			result := &tooltypes.StructuredToolResult{
				ToolName: tt.toolName,
				Success:  tt.error == "",
				Error:    tt.error,
				Attachments: []tooltypes.ToolAttachment{{
					Type: "image", Filename: "image.png", Error: "Upload interrupted",
				}},
			}
			block := assistantBlock{kind: blockTools, tools: []toolCall{{
				name: tt.toolName, done: true, failed: tt.error != "",
				input: `{"artifactId":"internal-artifact"}`, result: structuredToolResultText(result), structured: result,
			}}}
			m.entries = []chatEntry{{kind: entryAssistant, blocks: []assistantBlock{block}}}
			m.refreshViewport(true)
			content, regions := m.renderTranscript()
			plain := xansi.Strip(content)
			require.Len(t, regions, 1)
			assert.Equal(t, tt.header, strings.Split(plain, "\n")[regions[0].line])
			if tt.folded {
				assert.NotContains(t, plain, "Upload interrupted")
				assert.True(t, m.toggleDetailAt(regions[0].line))
				content, _ = m.renderTranscript()
				plain = xansi.Strip(content)
			}
			if tt.error != "" {
				assert.Contains(t, plain, tt.error)
			}
			assert.Contains(t, plain, "Image unavailable - Upload interrupted")
			assert.NotContains(t, plain, "Generated image")
			if tt.toolName == "view_image" {
				assert.NotContains(t, plain, "internal-artifact")
				assert.NotContains(t, plain, "input:")
				assert.NotContains(t, plain, "result:")
			} else if tt.error != "" {
				assert.Contains(t, plain, "draw_chart - failed")
			}
		})
	}
}

func TestRenderTranscriptAddsSpacingBetweenAssistantBlocks(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{
			{kind: blockThoughts, thoughts: []thoughtBlock{{text: "thought", done: true}}},
			{kind: blockTools, tools: []toolCall{{name: "bash", done: true}}},
			{kind: blockText, text: "final answer"},
		},
	}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)

	assert.Contains(t, plain, "Had 1 Thought ▸\n\n")
	assert.Contains(t, plain, "Ran 1 command ▸\n\n")
	assert.Contains(t, plain, "\n\nfinal answer")
}

func TestRenderTranscriptUsesHeavyUserMessageBar(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 28
	m.height = 24
	m.resize()
	m.entries = []chatEntry{{kind: entryUser, content: "please make this user message wrap"}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)

	assert.Contains(t, plain, "┃ please make this user")
	assert.Contains(t, plain, "┃ message wrap")
	assert.NotContains(t, plain, "│ please")
}

func TestRenderTranscriptInformationEntryIsNotAChatRole(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.entries = []chatEntry{{kind: entryInfo, title: "Drawing board saved", content: "./drawing.png\nCopy this path."}}

	content, regions := m.renderTranscript()
	plain := xansi.Strip(content)

	assert.Empty(t, regions)
	assert.Contains(t, plain, "◆ Drawing board saved")
	assert.Contains(t, plain, "  ./drawing.png")
	assert.NotContains(t, plain, "┃")
}

func TestRenderTranscriptGroupsToolBlocksByType(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 120
	m.height = 40
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockTools,
			tools: []toolCall{
				{name: "bash", done: true},
				{name: "bash", done: true},
				{
					name: "apply_patch",
					done: true,
					structured: &tooltypes.StructuredToolResult{
						ToolName: "apply_patch",
						Success:  true,
						Metadata: &tooltypes.ApplyPatchMetadata{Changes: []tooltypes.ApplyPatchChange{
							{Path: "edit.go", Operation: tooltypes.ApplyPatchOperationUpdate, UnifiedDiff: "@@ -1 +1 @@\n-old\n+new\n"},
							{Path: "new.go", Operation: tooltypes.ApplyPatchOperationAdd, NewContent: "package main\n"},
							{Path: "old.go", Operation: tooltypes.ApplyPatchOperationDelete, OldContent: "package old\n"},
						}},
					},
				},
				{
					name:  "web_fetch",
					input: `{"url":"https://example.com"}`,
					done:  true,
				},
				{name: "grep_tool", done: true},
				{
					name: "file_write",
					done: true,
					structured: &tooltypes.StructuredToolResult{
						ToolName: "file_write",
						Success:  true,
						Metadata: &tooltypes.FileWriteMetadata{
							FilePath:    "written.go",
							UnifiedDiff: "@@ -0,0 +1 @@\n+package main\n",
						},
					},
				},
				{name: "glob_tool", done: true},
			},
		}},
	}}

	content, regions := m.renderTranscript()

	assert.Contains(t, content, "Ran 2 commands")
	assert.Contains(t, content, "Edit edit.go")
	assert.Contains(t, content, "Write new.go")
	assert.Contains(t, content, "Delete old.go")
	assert.Contains(t, content, "Fetched https://example.com")
	assert.Contains(t, content, "Write written.go")
	assert.Equal(t, 2, strings.Count(content, "Ran 1 tool"))
	assert.NotContains(t, content, "Ran 2 tools")
	require.Len(t, regions, 8)
}

func TestBrowserDetailsRetainJavaScriptOutputAndFailures(t *testing.T) {
	m := newModel(t.Context(), Config{})
	t.Cleanup(m.cancel)
	m.width, m.height = 120, 40
	m.resize()
	expression := "(() => {\n  const title = document.title;\n  return title;\n})()"
	input, err := json.Marshal(map[string]string{"action": "evaluate", "expression": expression})
	require.NoError(t, err)
	tool := toolCall{name: "browser", input: string(input)}
	block := assistantBlock{kind: blockTools, tools: []toolCall{tool}}
	groups := m.toolRenderGroups(block)
	require.Len(t, groups, 1)
	assert.True(t, groups[0].markdownBody)
	assert.Contains(t, groups[0].body, "```javascript\n"+expression)
	m.entries = []chatEntry{{kind: entryAssistant, blocks: []assistantBlock{block}}}
	content, _ := m.renderTranscript()
	assert.Contains(t, xansi.Strip(content), "Browser: Run code… ▾")
	assert.Contains(t, xansi.Strip(content), "  const title = document.title;")
	assert.NotContains(t, content, "```javascript")
	assert.NotContains(t, content, `"expression":`)

	tool.done = true
	tool.input = `{"action":"navigate","url":"http://stale.invalid"}`
	tool.structured = &tooltypes.StructuredToolResult{
		ToolName: "browser", Success: true,
		Metadata: tooltypes.BrowserMetadata{Action: "evaluate", Expression: expression, Output: `{"value":"Page ready"}`},
	}
	tool.result = structuredToolResultText(tool.structured)
	m.entries[0].blocks[0].tools[0] = tool
	content, _ = m.renderTranscript()
	assert.Equal(t, "✓ Browser: Run code ▸", strings.TrimSpace(xansi.Strip(content)), "completed metadata wins over input and details start collapsed")
	m.entries[0].blocks[0].tools[0].expanded = true
	content, _ = m.renderTranscript()
	plain := xansi.Strip(content)
	assert.Contains(t, plain, "const title = document.title;")
	assert.Equal(t, 1, strings.Count(plain, `{"value":"Page ready"}`))
	assert.NotContains(t, plain, "input:")
	assert.NotContains(t, plain, "Tool Result")

	tool.failed = true
	tool.structured.Success = false
	tool.structured.Error = "JavaScript evaluation failed: \x1b[2JReferenceError"
	m.entries[0].blocks[0].tools[0] = tool
	content, _ = m.renderTranscript()
	plain = xansi.Strip(content)
	assert.Contains(t, plain, "✗ Browser: Run code ▾")
	assert.Contains(t, plain, "const title = document.title;")
	assert.Contains(t, plain, "Page ready")
	assert.Contains(t, plain, "Error: JavaScript evaluation failed: ReferenceError")
	assert.NotContains(t, content, "\x1b[2J")

	m.entries[0].blocks[0].tools[0] = toolCall{
		name: "browser", input: `{"action":"stop","sessionId":"session-1"}`,
		done: true, failed: true, result: "Runner \x1b[2Jdisconnected",
	}
	content, _ = m.renderTranscript()
	plain = xansi.Strip(content)
	assert.Contains(t, plain, "✗ Browser: Stop ▾")
	assert.Contains(t, plain, "Session: session-1")
	assert.Contains(t, plain, "Error: Runner disconnected")
	assert.NotContains(t, content, "\x1b[2J")
}

func TestBrowserScreenshotKeepsItsActionAndOneImageURL(t *testing.T) {
	m := newModel(t.Context(), Config{ServerURL: "https://connected.example/kodelet"})
	t.Cleanup(m.cancel)
	m.width, m.height = 140, 40
	m.resize()
	result := &tooltypes.StructuredToolResult{
		ToolName: "browser", Success: true,
		Metadata:    tooltypes.BrowserMetadata{Action: "screenshot", Path: "/workspace/page.png", Output: "Viewed image page.png"},
		Attachments: []tooltypes.ToolAttachment{{Type: "image", ArtifactID: "internal-artifact", ShortCode: "screenshot", ViewURL: "/i/screenshot"}},
	}
	m.entries = []chatEntry{{kind: entryAssistant, blocks: []assistantBlock{{kind: blockTools, tools: []toolCall{
		{name: "grep_tool", done: true},
		{name: "browser", input: `{"action":"screenshot","path":"page.png"}`, done: true, structured: result, result: structuredToolResultText(result)},
		{name: "browser", input: `{"action":"open"}`, done: true, structured: &tooltypes.StructuredToolResult{ToolName: "browser", Success: true, Metadata: tooltypes.BrowserMetadata{Action: "open"}}},
		{name: "glob_tool", done: true},
	}}}}}
	m.refreshViewport(true)
	content, regions := m.renderTranscript()
	plain := xansi.Strip(content)
	require.Len(t, regions, 4)
	assert.Contains(t, plain, "✓ Browser: Screenshot /workspace/page.png ▸")
	assert.Contains(t, plain, "✓ Browser: Open ▸")
	assert.Equal(t, 2, strings.Count(plain, "Ran 1 tool"))
	assert.NotContains(t, plain, "/i/screenshot")
	assert.True(t, m.toggleDetailAt(regions[1].line))
	content, _ = m.renderTranscript()
	plain = xansi.Strip(content)
	assert.Equal(t, 1, strings.Count(plain, "https://connected.example/kodelet/i/screenshot"))
	assert.NotContains(t, plain, "Viewed image")
	assert.NotContains(t, plain, "Generated image")
	assert.NotContains(t, plain, "internal-artifact")
	assert.NotContains(t, plain, "input:")
}

func TestRenderTranscriptUsesGenericExtensionPresentation(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 120
	m.height = 40
	m.resize()
	presentationTool := func(name, summary, body, output string) toolCall {
		return toolCall{
			name:   name,
			input:  `{"agent_id":"agt_123"}`,
			result: "Extension Tool: " + name + " (worker)\n\n" + output,
			done:   true,
			structured: &tooltypes.StructuredToolResult{
				ToolName: name,
				Success:  true,
				Metadata: &tooltypes.ExtensionToolMetadata{
					ToolName: name,
					Output:   output,
					Data: map[string]any{
						"presentation": map[string]any{
							"summary": summary,
							"body":    body,
							"format":  "markdown",
						},
					},
				},
			},
		}
	}
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockTools,
			tools: []toolCall{
				presentationTool(
					"launch_worker",
					"Spawn parser-reviewer",
					"Review the parser and tests",
					"Started run_456 for agt_123",
				),
				presentationTool(
					"inventory_workers",
					"List agents",
					"- **parser-reviewer** — completed",
					"Agent inventory including agt_123",
				),
				presentationTool(
					"send_instruction",
					"Follow up parser-reviewer",
					"Review **the parser**\nand tests",
					"Started run_456 for agt_123",
				),
				presentationTool(
					"redirect_worker",
					"Steer parser-reviewer",
					"Focus on error handling",
					"Queued update for agt_123",
				),
				presentationTool(
					"stop_worker",
					"Cancel parser-reviewer",
					"The agent is permanently canceled.",
					"Canceled agt_123",
				),
			},
		}},
	}}

	content, regions := m.renderTranscript()
	plain := xansi.Strip(content)

	assert.Contains(t, plain, "Spawn parser-reviewer ▸")
	assert.Contains(t, plain, "List agents ▸")
	assert.Contains(t, plain, "Follow up parser-reviewer ▸")
	assert.Contains(t, plain, "Steer parser-reviewer ▸")
	assert.Contains(t, plain, "Cancel parser-reviewer ▸")
	assert.NotContains(t, plain, "Review the parser and tests")
	assert.NotContains(t, plain, "Focus on error handling")
	assert.NotContains(t, plain, "permanently canceled")
	assert.NotContains(t, plain, "agt_123")
	assert.NotContains(t, plain, "run_456")
	assert.NotContains(t, plain, "Ran 5 tools")
	require.Len(t, regions, 5)

	m.entries[0].blocks[0].tools[2].expanded = true
	content, _ = m.renderTranscript()
	plain = xansi.Strip(content)
	assert.Contains(t, plain, "Follow up parser-reviewer ▾")
	assert.Contains(t, plain, "Review the parser")
	assert.Contains(t, plain, "and tests")
	assert.NotContains(t, plain, "Started run_456")
	assert.NotContains(t, plain, "run_456")
	assert.NotContains(t, plain, "Extension Tool: send_instruction")
	assert.NotContains(t, plain, "input: {\"agent_id\"")

	m.entries[0].blocks[0].tools[2].expanded = false
	m.entries[0].blocks[0].tools[3].expanded = true
	content, _ = m.renderTranscript()
	plain = xansi.Strip(content)
	assert.Contains(t, plain, "Steer parser-reviewer ▾")
	assert.Contains(t, plain, "Focus on error handling")
	assert.NotContains(t, plain, "Queued update for agt_123")
	assert.NotContains(t, plain, "agt_123")
}

func TestTaskRunPresentationControlsCompactLabel(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 40
	m.resize()

	tool := toolCall{
		name: "observe_worker",
		structured: &tooltypes.StructuredToolResult{
			ToolName: "observe_worker",
			Success:  true,
			Metadata: &tooltypes.ExtensionToolMetadata{
				ToolName: "observe_worker",
				Data: map[string]any{
					"presentation": map[string]any{"summary": "Wait for parser-reviewer"},
					"taskRun": map[string]any{
						"version": 1, "revision": 1, "kind": "worker", "status": "running", "phase": "working",
						"title": "Waiting for a background worker", "detail": "reviewing parser tests", "elapsedMs": 1000,
						"counts": map[string]any{"succeeded": 1, "failed": 0, "running": 1},
						"activities": []any{map[string]any{
							"id": "activity-1", "sequence": 1, "kind": "bash", "label": "Run parser tests", "status": "running",
						}},
					},
				},
			},
		},
	}
	m.entries = []chatEntry{{kind: entryAssistant, blocks: []assistantBlock{{kind: blockTools, tools: []toolCall{tool}}}}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)
	assert.Contains(t, plain, "Wait for parser-reviewer… ▾")
	assert.NotContains(t, plain, "reviewing parser tests")
	assert.Contains(t, plain, "Run parser tests")

	tool.done = true
	tool.expanded = false
	metadata := tool.structured.Metadata.(*tooltypes.ExtensionToolMetadata)
	metadata.Output = "Parser review complete."
	taskRun := metadata.Data["taskRun"].(map[string]any)
	taskRun["status"] = "completed"
	taskRun["phase"] = "completed"
	taskRun["counts"].(map[string]any)["running"] = 0
	m.entries[0].blocks[0].tools[0] = tool

	content, _ = m.renderTranscript()
	plain = xansi.Strip(content)
	assert.Contains(t, plain, "Wait for parser-reviewer ▸")
	assert.NotContains(t, plain, "2 actions")
	assert.NotContains(t, plain, "Parser review complete.")
}

func TestRenderTranscriptPreservesIndentedToolOutput(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 120
	m.height = 40
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockTools,
			tools: []toolCall{{
				name:     "bash",
				result:   "pkg/tui/model.go:\n    func indented()\n\treturn nil",
				done:     true,
				expanded: true,
			}},
		}},
	}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)

	assert.Contains(t, plain, "  pkg/tui/model.go:")
	assert.Contains(t, plain, "      func indented()")
	assert.Contains(t, plain, "      return nil")
}

func TestRenderTranscriptRendersBashGroupAsShellTranscript(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 120
	m.height = 40
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind:     blockTools,
			expanded: true,
			tools: []toolCall{
				{
					name:   "bash",
					input:  `{"command":"mise run lint","description":"lint"}`,
					done:   true,
					failed: true,
					structured: &tooltypes.StructuredToolResult{
						ToolName: "bash",
						Success:  false,
						Error:    "Command exited with status 1",
					},
				},
				{
					name:  "bash",
					input: `{"command":"mise run build","description":"build"}`,
					done:  true,
					structured: &tooltypes.StructuredToolResult{
						ToolName: "bash",
						Success:  true,
						Metadata: &tooltypes.BashMetadata{
							Command:       "mise run build",
							Output:        "build ok\n",
							WorkingDir:    "/repo",
							ExecutionTime: 13903481875,
						},
					},
				},
			},
		}},
	}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)

	assert.Contains(t, plain, "✗ Ran 2 commands")
	assert.Contains(t, plain, "$ mise run lint")
	assert.Contains(t, plain, "Command exited with status 1")
	assert.Contains(t, plain, "$ mise run build  ·  14s")
	assert.Contains(t, plain, "build ok")
	assert.NotContains(t, plain, "input: {")
	assert.NotContains(t, plain, "Exit Code:")
	assert.NotContains(t, plain, "Working Directory:")
	assert.NotContains(t, plain, "Execution Time:")
}

func TestBashToolBodyAdvancesElapsedTimeWhileRunning(t *testing.T) {
	observedAt := time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)
	tool := toolCall{
		name:  "bash",
		input: `{"command":"mise run build"}`,
		structured: &tooltypes.StructuredToolResult{
			ToolName:  "bash",
			Success:   true,
			Timestamp: observedAt,
			Metadata: &tooltypes.BashMetadata{
				Command:       "mise run build",
				Output:        "compiling…\n",
				ExecutionTime: 7 * time.Second,
			},
		},
	}

	m := model{captureTranscriptElapsed: true}
	body := m.renderBashToolBody(tool, observedAt, 120)
	plain := xansi.Strip(m.renderTranscriptPlaceholders(body, observedAt.Add(2*time.Second)))

	assert.Contains(t, plain, "$ mise run build  ·  9s")
	assert.Contains(t, plain, "compiling…")
	assert.NotContains(t, plain, "(")
}

func TestBashToolBodyUsesStartTimeBeforeFirstUpdate(t *testing.T) {
	startedAt := time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)
	tool := toolCall{name: "bash", input: `{"command":"mise run lint"}`, startedAt: startedAt}

	m := model{captureTranscriptElapsed: true}
	body := m.renderBashToolBody(tool, startedAt, 120)
	plain := xansi.Strip(m.renderTranscriptPlaceholders(body, startedAt.Add(2*time.Second)))

	assert.Contains(t, plain, "$ mise run lint  ·  2s")
}

func TestBashCommandLineUsesThemeAccentAndMutedElapsed(t *testing.T) {
	for _, themeName := range []string{DefaultThemeName, LightThemeName, "tokyo-night"} {
		t.Run(themeName, func(t *testing.T) {
			m := newModel(context.Background(), Config{Theme: themeName})
			t.Cleanup(m.cancel)

			line := bashCommandLine("mise run lint", "6s", 120)
			commandStart, _ := styleSequences(bashCommandStyle)
			elapsedStart, _ := styleSequences(mutedStyle)
			expectedCommandStart, _ := styleSequences(lipgloss.NewStyle().Foreground(themeColor(m.theme.Markdown.Code)))
			purpleStart, _ := styleSequences(lipgloss.NewStyle().Foreground(themeColor(m.theme.Markdown.HeadingPrimary)))

			assert.Equal(t, expectedCommandStart, commandStart)
			assert.NotEqual(t, purpleStart, commandStart)
			assert.Contains(t, line, commandStart+"$ mise run lint")
			assert.Contains(t, line, elapsedStart+"  ·  6s")
		})
	}
}

func TestBashCommandAccentContinuesAcrossWrappedLines(t *testing.T) {
	m := newModel(context.Background(), Config{Theme: LightThemeName})
	t.Cleanup(m.cancel)

	command := "TMP=$(mktemp -d); gh release download 0.16.0 --repo astral-sh/ruff"
	line := bashCommandLine(command, "38s", 24)
	rendered := renderPersistentStyle(toolBodyStyle, indentText(line))
	commandStart, _ := styleSequences(bashCommandStyle)
	elapsedStart, _ := styleSequences(mutedStyle)
	commandLineCount := 0

	for _, wrappedLine := range strings.Split(rendered, "\n") {
		plain := strings.TrimSpace(xansi.Strip(wrappedLine))
		if strings.HasPrefix(plain, "·") {
			assert.Contains(t, wrappedLine, elapsedStart)
			continue
		}
		commandLineCount++
		assert.Contains(t, wrappedLine, commandStart)
	}
	require.Greater(t, commandLineCount, 1)
}

func TestDedicatedBuiltinToolLabels(t *testing.T) {
	tests := []struct {
		name string
		tool toolCall
		want string
	}{
		{
			name: "web search metadata search",
			tool: toolCall{structured: &tooltypes.StructuredToolResult{Metadata: &tooltypes.OpenAIWebSearchMetadata{Action: "search", Queries: []string{"golang tui"}}}},
			want: "Searched web for \"golang tui\"",
		},
		{
			name: "web search metadata open page",
			tool: toolCall{structured: &tooltypes.StructuredToolResult{Metadata: &tooltypes.OpenAIWebSearchMetadata{Action: "open_page", URL: "https://example.com"}}},
			want: "Opened https://example.com",
		},
		{
			name: "web search input query",
			tool: toolCall{name: "web_search", input: `{"query":"fallback"}`},
			want: "Searched web for \"fallback\"",
		},
		{
			name: "web fetch metadata",
			tool: toolCall{structured: &tooltypes.StructuredToolResult{Metadata: &tooltypes.WebFetchMetadata{URL: "https://example.com"}}},
			want: "Fetched https://example.com",
		},
		{
			name: "view image metadata",
			tool: toolCall{structured: &tooltypes.StructuredToolResult{Metadata: &tooltypes.ViewImageMetadata{Path: "/tmp/image.png"}}},
			want: "Viewed image /tmp/image.png",
		},
		{
			name: "view image input path before attachment filename",
			tool: toolCall{name: "view_image", input: `{"path":"path/to/image.png"}`, structured: &tooltypes.StructuredToolResult{
				ToolName: "view_image", Attachments: []tooltypes.ToolAttachment{{Type: "image", Filename: "image.png"}},
			}},
			want: "Viewed image path/to/image.png",
		},
		{
			name: "view image artifact filename",
			tool: toolCall{name: "view_image", input: `{"artifactId":"internal-artifact"}`, structured: &tooltypes.StructuredToolResult{
				ToolName: "view_image", Attachments: []tooltypes.ToolAttachment{
					{Type: "text", Filename: "not-an-image.txt"},
					{Type: "image", Filename: "screenshot.png"},
				},
			}},
			want: "Viewed image screenshot.png",
		},
		{
			name: "view image unnamed artifact",
			tool: toolCall{name: "view_image", input: `{"artifactId":"internal-artifact"}`, structured: &tooltypes.StructuredToolResult{
				ToolName: "view_image", Attachments: []tooltypes.ToolAttachment{{Type: "image", ArtifactID: "internal-artifact"}},
			}},
			want: "Viewed image",
		},
		{
			name: "skill metadata",
			tool: toolCall{structured: &tooltypes.StructuredToolResult{Metadata: &tooltypes.SkillMetadata{SkillName: "kodelet"}}},
			want: "Loaded skill kodelet",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			label, _ := dedicatedBuiltinToolLabels(tt.tool)
			assert.Equal(t, tt.want, label)
		})
	}
}

func TestRenderTranscriptShowsTaskRunProgressAndFinalMarkdown(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 40
	m.resize()

	progress := toolCall{
		name: "code_search",
		structured: &tooltypes.StructuredToolResult{
			ToolName: "code_search",
			Success:  true,
			Metadata: &tooltypes.ExtensionToolMetadata{
				ToolName: "code_search",
				Data: map[string]any{"taskRun": map[string]any{
					"version":   1,
					"revision":  7,
					"kind":      "code_search",
					"status":    "running",
					"phase":     "working",
					"title":     "Searching code",
					"detail":    "2 actions running",
					"elapsedMs": 68000,
					"counts": map[string]any{
						"succeeded": 10,
						"failed":    0,
						"running":   2,
					},
					"activities": []any{
						map[string]any{"id": "1", "sequence": 1, "kind": "grep_tool", "label": "Search \"HandleToolUpdate\" in pkg/", "status": "succeeded"},
						map[string]any{"id": "2", "sequence": 2, "kind": "file_read", "label": "Read pkg/llm/base/tool_execution.go", "status": "running"},
					},
					"omittedSucceeded": 9,
				}},
			},
		},
	}
	m.entries = []chatEntry{{kind: entryAssistant, blocks: []assistantBlock{{kind: blockTools, tools: []toolCall{progress}}}}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)
	assert.Contains(t, plain, "⣾ Searching code - 2 actions running… ▾")
	assert.NotContains(t, plain, "⣾  Searching code - 2 actions running… ▾")
	assert.Contains(t, plain, "Searching code - 2 actions running")
	assert.Contains(t, plain, "10 done · 2 running · 1m 08s")
	assert.Contains(t, plain, "Search \"HandleToolUpdate\" in pkg/")
	assert.Contains(t, plain, "⣾ Read pkg/llm/base/tool_execution.go")
	assert.NotContains(t, plain, "⣾  Read pkg/llm/base/tool_execution.go")
	assert.Contains(t, plain, "+9 earlier completed")

	progress.done = true
	progress.expanded = true
	metadata := progress.structured.Metadata.(*tooltypes.ExtensionToolMetadata)
	metadata.Output = "## Findings\n\nThe update path starts in `tool_execution.go`."
	metadata.Data["taskRun"].(map[string]any)["status"] = "completed"
	metadata.Data["taskRun"].(map[string]any)["phase"] = "completed"
	metadata.Data["taskRun"].(map[string]any)["title"] = "Searched code"
	metadata.Data["taskRun"].(map[string]any)["detail"] = ""
	metadata.Data["taskRun"].(map[string]any)["counts"].(map[string]any)["running"] = 0
	m.entries[0].blocks[0].tools[0] = progress

	content, _ = m.renderTranscript()
	plain = xansi.Strip(content)
	assert.Contains(t, plain, "Searched code · 10 actions · 1m 08s")
	assert.Contains(t, plain, "Findings")
	assert.Contains(t, plain, "The update path starts in tool_execution.go")
}

func TestTaskRunElapsedAdvancesBetweenRunningSnapshots(t *testing.T) {
	observedAt := time.Date(2026, time.July, 22, 12, 0, 0, 0, time.UTC)
	snapshot := tooltypes.TaskRunSnapshot{Status: "running", ElapsedMS: 68000}
	tool := toolCall{structured: &tooltypes.StructuredToolResult{Timestamp: observedAt}}

	assert.Equal(t, int64(70000), taskRunElapsedMS(snapshot, tool, observedAt.Add(2*time.Second)))

	tool.done = true
	assert.Equal(t, int64(68000), taskRunElapsedMS(snapshot, tool, observedAt.Add(2*time.Second)))

	tool.done = false
	snapshot.Status = "completed"
	assert.Equal(t, int64(68000), taskRunElapsedMS(snapshot, tool, observedAt.Add(3*time.Second)))
}

func TestTaskRunActivityPreviewHidesMarkdownFences(t *testing.T) {
	assert.Empty(t, taskRunActivityPreview("```"))
	assert.Empty(t, taskRunActivityPreview("```text"))
	assert.Empty(t, taskRunActivityPreview("~~~"))
	assert.Equal(t, "TypeScript tests failed", taskRunActivityPreview("```text\nTypeScript tests failed\n```"))
	assert.Equal(t, "TypeScript tests failed", taskRunActivityPreview("TypeScript tests failed"))
}

func TestActiveToolHeaderLeavesOneThirdOfTranscriptWidthEmpty(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 120
	m.height = 24
	m.resize()

	header := m.renderToolGroupHeader(toolRenderGroup{
		active:       true,
		runningLabel: "Searching code - " + strings.Repeat("find the exact implementation ", 10),
	})
	plain := xansi.Strip(header)

	assert.LessOrEqual(t, lipgloss.Width(plain), m.transcriptTextWidth()*2/3)
	assert.Contains(t, plain, "Searching code - find the exact implementation")
	assert.True(t, strings.HasSuffix(plain, "… ▾"))
}

func TestRenderTranscriptShowsFailedTaskRun(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 40
	m.resize()

	failed := toolCall{
		name:   "code_search",
		done:   true,
		failed: true,
		result: "code_search timed out while waiting for kodelet to finish",
		structured: &tooltypes.StructuredToolResult{
			ToolName: "code_search",
			Success:  false,
			Error:    "code_search timed out while waiting for kodelet to finish",
			Metadata: &tooltypes.ExtensionToolMetadata{
				ToolName: "code_search",
				Output:   "code_search timed out while waiting for kodelet to finish",
				Data: map[string]any{"taskRun": map[string]any{
					"version":   1,
					"revision":  2,
					"kind":      "code_search",
					"status":    "failed",
					"phase":     "failed",
					"title":     "Code search failed",
					"detail":    "failed",
					"elapsedMs": 1200,
					"counts": map[string]any{
						"succeeded": 0,
						"failed":    0,
						"running":   0,
					},
					"activities": []any{},
				}},
			},
		},
	}
	m.entries = []chatEntry{{kind: entryAssistant, blocks: []assistantBlock{{kind: blockTools, tools: []toolCall{failed}}}}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)
	assert.Contains(t, plain, "✗ Code search failed · 1s")
	assert.Contains(t, plain, "code_search timed out while waiting for kodelet to finish")
}

func TestRenderTranscriptShowsDistinctFailedTaskRunErrorAndOutput(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 40
	m.resize()

	failed := toolCall{
		name: "subagent", done: true, failed: true,
		structured: &tooltypes.StructuredToolResult{
			ToolName: "subagent", Success: false, Error: "subagent exited unexpectedly",
			Metadata: &tooltypes.ExtensionToolMetadata{
				ToolName: "subagent", Output: "Partial findings were preserved.",
				Data: map[string]any{"taskRun": map[string]any{
					"version": 1, "revision": 2, "kind": "subagent", "status": "failed", "phase": "failed", "title": "Delegated task failed", "detail": "failed", "elapsedMs": 1200,
					"counts": map[string]any{"succeeded": 1, "failed": 1, "running": 0}, "activities": []any{},
				}},
			},
		},
	}
	m.entries = []chatEntry{{kind: entryAssistant, blocks: []assistantBlock{{kind: blockTools, tools: []toolCall{failed}}}}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)
	assert.Contains(t, plain, "subagent exited unexpectedly")
	assert.Contains(t, plain, "Partial findings were preserved.")
}

func TestApplyPatchGroupsRenderMoveLabelsCountsAndLineGutter(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()

	patchTool := toolCall{
		name: "apply_patch",
		done: true,
		structured: &tooltypes.StructuredToolResult{
			ToolName: "apply_patch",
			Success:  true,
			Metadata: &tooltypes.ApplyPatchMetadata{
				Changes: []tooltypes.ApplyPatchChange{{
					Path:        "old.go",
					MovePath:    "new.go",
					Operation:   tooltypes.ApplyPatchOperationUpdate,
					UnifiedDiff: "--- old.go\n+++ new.go\n@@ -1,2 +1,2 @@\n old context\n-old\n+new\n",
				}},
			},
		},
	}

	groups := m.buildApplyPatchToolGroups(assistantBlock{tools: []toolCall{patchTool}}, 0)
	require.Len(t, groups, 1)
	assert.Equal(t, "Move old.go → new.go (+1 -1)", groups[0].label)
	body := xansi.Strip(renderDiffRenderedLines(groups[0].bodyLines))
	assert.Contains(t, body, "1 1 │  old context")
	assert.Contains(t, body, "2   │ -old")
	assert.Contains(t, body, "  2 │ +new")
}

func TestApplyPatchHeaderStylesCountsWithThemeDiffColors(t *testing.T) {
	for _, themeName := range []string{DefaultThemeName, LightThemeName, "tokyo-night"} {
		t.Run(themeName, func(t *testing.T) {
			m := newModel(context.Background(), Config{Theme: themeName})
			t.Cleanup(m.cancel)
			m.width = 80
			m.height = 24
			m.resize()

			patchTool := toolCall{
				name: "apply_patch",
				done: true,
				structured: &tooltypes.StructuredToolResult{
					ToolName: "apply_patch",
					Success:  true,
					Metadata: &tooltypes.ApplyPatchMetadata{Changes: []tooltypes.ApplyPatchChange{{
						Path:        "new.go",
						Operation:   tooltypes.ApplyPatchOperationAdd,
						UnifiedDiff: "--- /dev/null\n+++ new.go\n@@ -0,0 +1,1 @@\n+package main\n",
					}}},
				},
			}

			groups := m.buildApplyPatchToolGroups(assistantBlock{tools: []toolCall{patchTool}}, 0)
			require.Len(t, groups, 1)

			header := m.renderToolGroupHeader(groups[0])
			plain := xansi.Strip(header)
			addedStart, _ := styleSequences(diffAddedStyle)
			removedStart, _ := styleSequences(diffRemovedStyle)

			assert.Contains(t, plain, "Write new.go (+1 -0) ▸")
			assert.Contains(t, header, addedStart+"+1")
			assert.Contains(t, header, removedStart+"-0")
		})
	}
}

func TestApplyPatchGroupsRenderPartialDiffAndErrorOnFailure(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()

	patchTool := toolCall{
		name:   "apply_patch",
		done:   true,
		failed: true,
		result: "Patch failed (+1 -1):\nEdit edit.go (+1 -1)\n@@ -1 +1 @@\n-old\n+new\n\nError: could not apply hunk",
		structured: &tooltypes.StructuredToolResult{
			ToolName: "apply_patch",
			Success:  false,
			Error:    "could not apply hunk",
			Metadata: &tooltypes.ApplyPatchMetadata{Changes: []tooltypes.ApplyPatchChange{{
				Path:        "edit.go",
				Operation:   tooltypes.ApplyPatchOperationUpdate,
				UnifiedDiff: "@@ -1 +1 @@\n-old\n+new\n",
			}}},
		},
	}

	groups := m.buildApplyPatchToolGroups(assistantBlock{tools: []toolCall{patchTool}}, 0)
	require.Len(t, groups, 1)
	assert.Equal(t, "Edit edit.go (+1 -1)", groups[0].label)
	body := xansi.Strip(renderDiffRenderedLines(groups[0].bodyLines))
	assert.Contains(t, body, "1   │ -old")
	assert.Contains(t, body, "  1 │ +new")
	assert.Contains(t, body, "could not apply hunk")
	assert.NotContains(t, body, "Patch failed (+1 -1):")
}

func TestRenderTranscriptShowsQueuedSteeringErrorOnEmptyTranscript(t *testing.T) {
	m := newModel(context.Background(), Config{WelcomeEffect: "none"})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.steerError = "could not queue"

	content, regions := m.renderTranscript()

	assert.Empty(t, regions)
	assert.Contains(t, xansi.Strip(content), "? for shortcuts")
	assert.Contains(t, content, "could not queue")
}

func TestRenderTranscriptApplyPatchDiffToggle(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 30
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockTools,
			tools: []toolCall{{
				name: "apply_patch",
				done: true,
				structured: &tooltypes.StructuredToolResult{
					ToolName: "apply_patch",
					Success:  true,
					Metadata: &tooltypes.ApplyPatchMetadata{Changes: []tooltypes.ApplyPatchChange{{
						Path:        "edit.go",
						Operation:   tooltypes.ApplyPatchOperationUpdate,
						UnifiedDiff: "@@ -1 +1 @@\n-old\n+new\n",
					}}},
				},
			}},
		}},
	}}

	m.refreshViewport(true)
	content, regions := m.renderTranscript()
	require.Len(t, regions, 1)
	m.detailRegions = regions
	assert.Contains(t, content, "Edit edit.go")
	assert.NotContains(t, content, "@@ -1 +1 @@")

	assert.True(t, m.toggleDetailAt(regions[0].line))
	content, _ = m.renderTranscript()
	assert.Contains(t, content, "@@ -1 +1 @@")
	assert.Contains(t, content, "-old")
	assert.Contains(t, content, "+new")
}

func TestRenderTranscriptFileEditUsesDiffHeaderAndAbsoluteLineGutter(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 30
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockTools,
			tools: []toolCall{{
				name: "file_edit",
				done: true,
				structured: &tooltypes.StructuredToolResult{
					ToolName: "file_edit",
					Success:  true,
					Metadata: &tooltypes.FileEditMetadata{
						FilePath:    "edit.go",
						UnifiedDiff: "@@ -42,3 +42,3 @@\n before\n-old\n+new\n after\n",
						Edits: []tooltypes.Edit{{
							StartLine:  42,
							EndLine:    44,
							OldContent: "before\nold\nafter",
							NewContent: "before\nnew\nafter",
						}},
					},
				},
			}},
		}},
	}}

	m.refreshViewport(true)
	content, regions := m.renderTranscript()
	plain := xansi.Strip(content)
	require.Len(t, regions, 1)
	assert.Contains(t, plain, "Edit edit.go (+1 -1)")
	assert.NotContains(t, plain, "Ran 1 tool")
	assert.NotContains(t, plain, "@@ -42,3 +42,3 @@")

	assert.True(t, m.toggleDetailAt(regions[0].line))
	content, _ = m.renderTranscript()
	plain = xansi.Strip(content)
	assert.Contains(t, plain, "@@ -42,3 +42,3 @@")
	assert.Contains(t, plain, "42 42 │  before")
	assert.Contains(t, plain, "43    │ -old")
	assert.Contains(t, plain, "   43 │ +new")
	assert.Contains(t, plain, "44 44 │  after")
}

func TestRenderTranscriptFileWriteUsesDiffStyle(t *testing.T) {
	for _, tt := range []struct {
		name   string
		diff   string
		error  string
		header string
		lines  []string
	}{
		{
			name:   "new file",
			diff:   "@@ -0,0 +1,2 @@\n+package main\n+func main() {}\n",
			header: "Write file.go (+2 -0)",
			lines:  []string{"  1 │ +package main", "  2 │ +func main() {}"},
		},
		{
			name:   "overwrite",
			diff:   "@@ -42,3 +42,3 @@\n before\n-old\n+new\n after\n",
			header: "Write file.go (+1 -1)",
			lines:  []string{"42 42 │  before", "43    │ -old", "   43 │ +new", "44 44 │  after"},
		},
		{name: "unchanged", header: "Write file.go (+0 -0)"},
		{
			name: "failed write", error: "failed to write the file",
			header: "Write file.go (+0 -0)", lines: []string{"failed to write the file"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := newModel(t.Context(), Config{})
			t.Cleanup(m.cancel)
			m.width = 100
			m.height = 30
			m.resize()
			m.entries = []chatEntry{{
				kind: entryAssistant,
				blocks: []assistantBlock{{
					kind: blockTools,
					tools: []toolCall{{
						name:   "file_write",
						input:  `{"file_path":"file.go","text":"new content"}`,
						done:   true,
						failed: tt.error != "",
						structured: &tooltypes.StructuredToolResult{
							ToolName: "file_write",
							Success:  tt.error == "",
							Error:    tt.error,
							Metadata: &tooltypes.FileWriteMetadata{FilePath: "file.go", UnifiedDiff: tt.diff},
						},
					}},
				}},
			}}

			m.refreshViewport(true)
			content, regions := m.renderTranscript()
			require.Len(t, regions, 1)
			plain := xansi.Strip(content)
			assert.Contains(t, plain, tt.header)
			assert.NotContains(t, plain, "Ran 1 tool")
			for _, line := range tt.lines {
				assert.NotContains(t, plain, line)
			}

			assert.True(t, m.toggleDetailAt(regions[0].line))
			content, _ = m.renderTranscript()
			plain = xansi.Strip(content)
			assert.NotContains(t, plain, `"file_path"`)
			for _, line := range tt.lines {
				assert.Contains(t, plain, line)
			}
			if tt.diff == "" {
				assert.NotContains(t, plain, "@@")
			}

			m.refreshViewport(true)
			_, regions = m.renderTranscript()
			assert.True(t, m.toggleDetailAt(regions[0].line))
			content, _ = m.renderTranscript()
			for _, line := range tt.lines {
				assert.NotContains(t, xansi.Strip(content), line)
			}
		})
	}
}

func TestRenderTranscriptReloadResourcesHasDedicatedRow(t *testing.T) {
	for _, test := range []struct {
		name   string
		tool   toolCall
		header string
		body   string
	}{
		{
			name:   "running",
			tool:   toolCall{name: "reload_resources", input: "{}"},
			header: "Requesting reload…",
		},
		{
			name: "requested",
			tool: toolCall{name: "reload_resources", input: "{}", done: true, structured: &tooltypes.StructuredToolResult{
				ToolName: "reload_resources", Success: true,
			}},
			header: "✓ Reload requested ▸",
			body:   "Resources reload after the current tool batch.",
		},
		{
			name: "blocked",
			tool: toolCall{name: "reload_resources", input: "{}", done: true, failed: true, structured: &tooltypes.StructuredToolResult{
				ToolName: "reload_resources", Error: "reload_resources is not allowed for this turn",
			}},
			header: "✗ Reload not requested ▸",
			body:   "reload_resources is not allowed for this turn",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := newModel(t.Context(), Config{})
			t.Cleanup(m.cancel)
			m.width, m.height = 100, 30
			m.resize()
			m.entries = []chatEntry{{
				kind:   entryAssistant,
				blocks: []assistantBlock{{kind: blockTools, tools: []toolCall{test.tool}}},
			}}

			m.refreshViewport(true)
			content, regions := m.renderTranscript()
			plain := xansi.Strip(content)
			assert.Contains(t, plain, test.header)
			assert.NotContains(t, plain, "Ran 1 tool")
			assert.NotContains(t, plain, "Running 1 tool")
			if test.body == "" {
				return
			}
			assert.NotContains(t, plain, test.body, "details stay collapsed")
			require.Len(t, regions, 1)
			assert.True(t, m.toggleDetailAt(regions[0].line))
			content, _ = m.renderTranscript()
			plain = xansi.Strip(content)
			assert.Contains(t, plain, test.body)
			assert.NotContains(t, plain, "Tool Result (reload_resources)")
			assert.NotContains(t, plain, "input: {}")
		})
	}
}

func TestRenderTranscriptRunningFileWriteHasDedicatedLabel(t *testing.T) {
	m := newModel(t.Context(), Config{})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 30
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind:  blockTools,
			tools: []toolCall{{name: "file_write", input: `{"file_path":"file.go","text":"new content"}`}},
		}},
	}}

	content, _ := m.renderTranscript()
	assert.Contains(t, xansi.Strip(content), "Writing file")
	assert.NotContains(t, xansi.Strip(content), "Running 1 tool")
}

func TestRenderTranscriptFailedFileEditCanBeCollapsed(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 30
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockTools,
			tools: []toolCall{{
				name:   "file_edit",
				done:   true,
				failed: true,
				structured: &tooltypes.StructuredToolResult{
					ToolName: "file_edit",
					Success:  false,
					Error:    "failed to write file",
					Metadata: &tooltypes.FileEditMetadata{
						FilePath:    "edit.go",
						UnifiedDiff: "@@ -7 +7 @@\n-old\n+new\n",
						Edits: []tooltypes.Edit{{
							StartLine:  7,
							EndLine:    7,
							OldContent: "old",
							NewContent: "new",
						}},
					},
				},
			}},
		}},
	}}

	m.refreshViewport(true)
	content, regions := m.renderTranscript()
	require.Len(t, regions, 1)
	assert.NotContains(t, xansi.Strip(content), "failed to write file")

	assert.True(t, m.toggleDetailAt(regions[0].line))
	content, _ = m.renderTranscript()
	assert.Contains(t, xansi.Strip(content), "failed to write file")

	m.refreshViewport(true)
	_, regions = m.renderTranscript()
	require.Len(t, regions, 1)
	assert.True(t, m.toggleDetailAt(regions[0].line))
	content, _ = m.renderTranscript()
	assert.NotContains(t, xansi.Strip(content), "failed to write file")
}

func TestRenderTranscriptRendersAssistantMarkdown(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockText,
			text: "Here is `code`:\n\n- first\n- second",
		}},
	}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)

	assert.Contains(t, plain, "Here is")
	assert.Contains(t, plain, "code")
	assert.Contains(t, plain, "• first")
	assert.Contains(t, plain, "• second")
}

func TestRenderTranscriptRendersTokyoNightCodeBlock(t *testing.T) {
	m := newModel(context.Background(), Config{Theme: "tokyo-night"})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockText,
			text: "Here is code:\n\n```go\nfmt.Println(len(items))\n```",
		}},
	}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)

	assert.Contains(t, plain, "Here is code:")
	assert.Contains(t, plain, "fmt.Println")
	assert.NotContains(t, plain, "```")
}

func TestRenderTranscriptRestylesAssistantTextAfterInlineCode(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 160
	m.height = 24
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockText,
			text: "before `styles.go` after",
		}},
	}}

	m.refreshViewport(true)
	content := m.viewport.View()
	plain := xansi.Strip(content)
	start, _ := styleSequences(assistantStyle)

	assert.Contains(t, plain, "before styles.go after")
	assert.NotContains(t, plain, "before  styles.go  after")
	assert.Contains(t, content, ansiShortResetSequence+start+" after")
}

func TestRenderTranscriptRestylesThoughtTextAfterInlineCode(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind:     blockThoughts,
			expanded: true,
			thoughts: []thoughtBlock{{text: "before `styles.go` after", done: true}},
		}},
	}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)
	start, _ := styleSequences(thoughtBodyStyle)

	assert.Contains(t, plain, "before styles.go after")
	assert.Contains(t, content, ansiShortResetSequence+start+" after")
}

func TestRenderPersistentStyleRestylesAfterForegroundReset(t *testing.T) {
	rendered := renderPersistentStyle(assistantStyle, "before \x1b[38;5;151mcode\x1b[39m after")
	start, _ := styleSequences(assistantStyle)

	assert.Contains(t, rendered, "\x1b[38;5;151mcode\x1b[39m"+start+" after")
}

func TestRenderPersistentStyleRestylesEachRenderedLine(t *testing.T) {
	rendered := renderPersistentStyle(assistantStyle, "first\nsecond \x1b[38;5;151mcode\x1b[0m after")
	start, _ := styleSequences(assistantStyle)

	assert.Contains(t, rendered, "\n"+start+"second \x1b[38;5;151mcode\x1b[0m"+start+" after")
}

func TestRenderTranscriptSeparatesThinkingMarkdownBlocks(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind:     blockThoughts,
			expanded: true,
			thoughts: []thoughtBlock{
				{text: "First thought"},
				{text: "Second thought"},
			},
		}},
	}}

	content, _ := m.renderTranscript()
	plain := xansi.Strip(content)

	assert.Contains(t, joinThoughts(m.entries[0].blocks[0].thoughts), "First thought\n\nSecond thought")
	assert.Contains(t, plain, "First thought")
	assert.Regexp(t, `First thought\s*\n\s*\n\s*Second thought`, plain)
}
