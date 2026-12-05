package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/sdk/go/agent"
	"github.com/jingkaihe/kodelet/sdk/go/extension"
)

func presentationOf(t *testing.T, result extension.ToolResult) extension.Presentation {
	t.Helper()
	// Round-trip through JSON like the host does.
	raw, err := json.Marshal(result.Data["presentation"])
	require.NoError(t, err)
	var presentation extension.Presentation
	require.NoError(t, json.Unmarshal(raw, &presentation))
	return presentation
}

func TestQueryPresentsEventsAsTranscriptEntries(t *testing.T) {
	output := "panic: nil pointer dereference\n\tledger.go:212\n```go\nnested fence\n```"
	fake := returning(agent.ConversationQueryResult{
		Columns: []string{"conversation_id", "entry_index", "role", "kind", "tool_name", "is_error", "content"},
		Rows: [][]any{
			{"eval-c09", float64(2), "assistant", "tool-use", "code_execute", float64(0), "code: const r = await tools.bash({command: \"go test ./...\"});\nreturn r.text;"},
			{"eval-c09", float64(3), "user", "tool-result", "code_execute", float64(1), output},
			{"eval-c09", float64(4), "assistant", "text", nil, float64(0), "Guard added in `ledger.go`.\n\nTests pass."},
		},
		TruncatedCells: 1,
		Truncated:      true,
	})
	sql := "SELECT conversation_id, entry_index, role, kind, tool_name, is_error, content FROM events WHERE conversation_id = 'eval-c09' LIMIT 3"
	presentation := presentationOf(t, run(t, harness(t, fake), queryToolName, map[string]any{"sql": sql}))
	assert.Equal(t, "Queried memory (events) · first 3 rows", presentation.Summary)
	assert.Equal(t, "```sql\n"+sql+"\n```\n\n"+
		"**#2 · assistant · tool-use · code\\_execute** · conversation\\_id: eval-c09\n\n"+
		"```javascript\nconst r = await tools.bash({command: \"go test ./...\"});\nreturn r.text;\n```\n\n"+
		"**#3 · user · tool-result · code\\_execute · failed** · conversation\\_id: eval-c09\n\n"+
		"````text\n"+output+"\n````\n\n"+
		"**#4 · assistant · text** · conversation\\_id: eval-c09\n\n"+
		"> Guard added in `ledger.go`.\n>\n> Tests pass.\n\n"+
		"_The query matched more rows than it returned. 1 long value was shortened for the agent._", presentation.Body,
		"a longer fence keeps backticks in tool output literal")
}

func TestQueryPresentsOtherLongValuesAsRecords(t *testing.T) {
	summary := "Fixed the flaky cart test.\nThe totals now round once."
	fake := returning(agent.ConversationQueryResult{
		Columns: []string{"id", "parent_id", "title", "summary"},
		Rows:    [][]any{{"eval-c01", nil, "Fix *flaky* cart_test", summary}},
	})
	sql := "SELECT id, parent_id, title, summary FROM conversations LIMIT 1"
	result := run(t, harness(t, fake), queryToolName, map[string]any{"sql": sql})
	assert.Equal(t, "```sql\n"+sql+"\n```\n\n"+
		"**Row 1** · id: eval-c01 · title: Fix \\*flaky\\* cart\\_test\n\n"+
		"summary:\n\n```text\n"+summary+"\n```", presentationOf(t, result).Body, "records skip NULLs")
}

func TestQueryPresentationStaysWithinTheHostLimit(t *testing.T) {
	long := strings.Repeat("x", 6000) + "\nend"
	rows := make([][]any, 40)
	for i := range rows {
		rows[i] = []any{float64(i), long}
	}
	fake := returning(agent.ConversationQueryResult{Columns: []string{"entry_index", "content"}, Rows: rows})
	result := run(t, harness(t, fake), queryToolName, map[string]any{"sql": "SELECT 1", "max_cell_chars": 20000})
	presentation := presentationOf(t, result)
	assert.Equal(t, "Queried memory · 40 rows", presentation.Summary)
	assert.LessOrEqual(t, len(presentation.Body), maxPresentationBytes+512)
	assert.Contains(t, presentation.Body, "… 2004 more characters")
	assert.Regexp(t, `_Showing \d+ of 40 rows here; the agent received all of them\._$`, presentation.Body)
	assert.Equal(t, 0, strings.Count(presentation.Body, "```")%2, "every fence is closed")
	assert.Contains(t, result.Content, strings.Repeat("x", 6000), "the agent still gets the full values")

	empty := returning(agent.ConversationQueryResult{Columns: []string{"id"}, Rows: [][]any{}})
	result = run(t, harness(t, empty), queryToolName, map[string]any{"sql": "SELECT id FROM conversations WHERE 0"})
	presentation = presentationOf(t, result)
	assert.Equal(t, "Queried memory (conversations) · no rows", presentation.Summary)
	assert.True(t, strings.HasSuffix(presentation.Body, "_No rows._"))
	requireMatchesSchema(t, queryOutputSchema, result.StructuredContent)
}
