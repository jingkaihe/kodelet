package llm

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderConversationRecordMarkdownTools(t *testing.T) {
	output := strings.Repeat("long output ", 30)
	record := convtypes.ConversationRecord{
		Provider: "openai",
		RawMessages: json.RawMessage(`[
			{"type":"message","role":"user","content":"Check the file"},
			{"type":"function_call","call_id":"read","name":"bash","arguments":"{\"command\":\"cat hello.txt\"}"},
			{"type":"function_call_output","call_id":"read","output":"raw result"},
			{"type":"function_call","call_id":"patch","name":"apply_patch","arguments":"{\"input\":\"*** Begin Patch\\n*** Add File: hello.txt\\n+hello\\n*** End Patch\"}"},
			{"type":"function_call_output","call_id":"patch","output":"raw result"}
		]`),
		ToolResults: map[string]tooltypes.StructuredToolResult{
			"read": {
				ToolName: "bash", Success: true,
				Metadata: &tooltypes.BashMetadata{Command: "cat hello.txt", Output: output},
			},
			"patch": {
				ToolName: "apply_patch", Success: true,
				Metadata: &tooltypes.ApplyPatchMetadata{Changes: []tooltypes.ApplyPatchChange{{
					Path: "hello.txt", Operation: tooltypes.ApplyPatchOperationAdd,
					NewContent: "hello\n", UnifiedDiff: "--- /dev/null\n+++ hello.txt\n@@ -0,0 +1,1 @@\n+hello\n",
				}}},
			},
		},
	}
	markdown, err := RenderConversationRecordMarkdown(record, ConversationMarkdownOptions{})
	require.NoError(t, err)
	assert.Contains(t, markdown, "### User")
	assert.Contains(t, markdown, "Check the file")
	assert.Equal(t, 2, strings.Count(markdown, "### Assistant · Tool"))
	assert.NotContains(t, markdown, "raw result")
	assert.Equal(t, 1, strings.Count(markdown, "```bash\ncat hello.txt\n```"))
	assert.Contains(t, markdown, "- **Exit code:** 0")
	assert.Contains(t, markdown, strings.TrimSpace(output))
	assert.Contains(t, markdown, "- **Patch operations:** 1")
	assert.Contains(t, markdown, "Success. Updated files (+1 -0).")
	assert.Contains(t, markdown, "- **Write hello.txt (+1 -0)**")
	assert.Contains(t, markdown, "  1 │ +hello")

	markdown, err = RenderConversationRecordMarkdown(record, ConversationMarkdownOptions{
		TruncateToolResults: true, MaxToolResultChars: 120,
	})
	require.NoError(t, err)
	assert.Contains(t, markdown, strings.TrimSpace(conversations.ToolResultTruncationMarker))
	assert.NotContains(t, markdown, strings.TrimSpace(output))
}

func TestRenderConversationRecordMarkdownRawOutputs(t *testing.T) {
	for _, tt := range []struct {
		output, want string
		truncate     bool
	}{
		{"plain text output", "```text\nplain text output\n```", false},
		{"before\n```\ninside\n```\nafter", "````text\nbefore\n```\ninside\n```\nafter\n````", false},
		{`{"output":"truncate this output","content":"keep this content"}`, "keep this content", true},
	} {
		raw, err := json.Marshal([]map[string]string{{"type": "function_call_output", "call_id": "id", "output": tt.output}})
		require.NoError(t, err)
		record := convtypes.ConversationRecord{Provider: "openai", RawMessages: raw}
		markdown, err := RenderConversationRecordMarkdown(record, ConversationMarkdownOptions{
			TruncateToolResults: tt.truncate,
			MaxToolResultChars:  10,
		})
		require.NoError(t, err)
		assert.Contains(t, markdown, tt.want)
		if tt.truncate {
			assert.Contains(t, markdown, strings.TrimSpace(conversations.ToolResultTruncationMarker))
			assert.NotContains(t, markdown, "truncate this output")
		}
	}
}

func TestRenderConversationRecordMarkdownImageOnly(t *testing.T) {
	record := convtypes.ConversationRecord{
		Provider: "openai",
		RawMessages: json.RawMessage(`[{
			"type":"message","role":"user",
			"raw_item":{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]}
		}]`),
	}
	markdown, err := RenderConversationRecordMarkdown(record, ConversationMarkdownOptions{})
	require.NoError(t, err)
	assert.Contains(t, markdown, "### User")
	assert.Contains(t, markdown, "_Inline image input (image/png)._")
	assert.NotContains(t, markdown, "_Empty message._")
}

func TestRenderConversationRecordMarkdownPreservesRepeatedCommands(t *testing.T) {
	prompt := "Inspect project dependencies"
	metadata := conversations.AddSlashCommandDisplay(nil, prompt, "/review dependencies", "review")
	rawMessages := []byte(`[
		{"role":"user","content":[{"type":"text","text":"Inspect project dependencies"}]},
		{"role":"user","content":[{"type":"text","text":"Inspect project dependencies"}]}
	]`)

	markdown, err := RenderConversationRecordMarkdown(convtypes.ConversationRecord{
		Provider: "anthropic", RawMessages: rawMessages, Metadata: metadata,
	}, ConversationMarkdownOptions{})

	assert.NoError(t, err)
	assert.Equal(t, 2, strings.Count(markdown, "/review dependencies"))
	assert.NotContains(t, markdown, "_Empty message._")
	assert.Equal(t, 2, strings.Count(markdown, "### User"))
}
