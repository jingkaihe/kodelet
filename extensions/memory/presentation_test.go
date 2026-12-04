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

func TestQueryPresentsShortRowsAsAMarkdownTable(t *testing.T) {
	fake := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{
			Columns: []string{"conversation_id", "entry_index", "tool_name", "snippet"},
			Rows: [][]any{
				{"eval-c01-flaky", float64(3), "bash", "--- FAIL: **TestCartTotals** | x_y"},
				{"eval-c09", int64(9007199254740993), nil, "<b>nil</b> pointer"},
			},
			IndexPending: 1,
		}, nil
	}}
	sql := "SELECT e.conversation_id, e.entry_index, e.tool_name, snippet(events_fts, 0, '**', '**', '…', 8) AS snippet\nFROM events_fts JOIN events e ON e.id = events_fts.rowid WHERE events_fts MATCH 'TestCartTotals'"
	result, err := harness(t, fake, noRecall).ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": sql}, currentCall)
	require.NoError(t, err)
	require.Empty(t, result.Error)
	assert.True(t, strings.HasPrefix(result.Content, "Current conversation:"), "the model-facing content is unchanged")

	presentation := presentationOf(t, result)
	assert.Equal(t, "Queried memory (events_fts, events) · 2 rows", presentation.Summary)
	assert.Equal(t, "markdown", presentation.Format)
	assert.Equal(t, "```sql\n"+sql+"\n```\n\n"+
		"| conversation\\_id | entry\\_index | tool\\_name | snippet |\n"+
		"| --- | ---: | --- | --- |\n"+
		"| eval-c01-flaky | 3 | bash | --- FAIL: \\*\\*TestCartTotals\\*\\* \\| x\\_y |\n"+
		"| eval-c09 | 9007199254740993 | _null_ | \\<b\\>nil\\</b\\> pointer |\n\n"+
		"_1 conversation not indexed yet._", presentation.Body)
}

func TestQueryPresentsEventsAsTranscriptEntries(t *testing.T) {
	output := "panic: nil pointer dereference\n\tledger.go:212\n```go\nnested fence\n```"
	fake := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{
			Columns: []string{"conversation_id", "entry_index", "role", "kind", "tool_name", "is_error", "content"},
			Rows: [][]any{
				{"eval-c09", float64(2), "assistant", "tool-use", "code_execute", float64(0), "code: const r = await tools.bash({command: \"go test ./...\"});\nreturn r.text;"},
				{"eval-c09", float64(3), "user", "tool-result", "code_execute", float64(1), output},
				{"eval-c09", float64(4), "assistant", "text", nil, float64(0), "Guard added in `ledger.go`.\n\nTests pass."},
			},
			TruncatedCells: 1,
			Truncated:      true,
		}, nil
	}}
	sql := "SELECT conversation_id, entry_index, role, kind, tool_name, is_error, content FROM events WHERE conversation_id = 'eval-c09' LIMIT 3"
	result, err := harness(t, fake, noRecall).ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": sql}, currentCall)
	require.NoError(t, err)
	presentation := presentationOf(t, result)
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
	fake := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{
			Columns: []string{"id", "parent_id", "title", "summary"},
			Rows:    [][]any{{"eval-c01", nil, "Fix *flaky* cart_test", summary}},
		}, nil
	}}
	sql := "SELECT id, parent_id, title, summary FROM conversations LIMIT 1"
	result, err := harness(t, fake, noRecall).ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": sql}, currentCall)
	require.NoError(t, err)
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
	fake := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{Columns: []string{"entry_index", "content"}, Rows: rows}, nil
	}}
	result, err := harness(t, fake, noRecall).ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": "SELECT 1", "max_cell_chars": 20000}, currentCall)
	require.NoError(t, err)
	presentation := presentationOf(t, result)
	assert.Equal(t, "Queried memory · 40 rows", presentation.Summary)
	assert.LessOrEqual(t, len(presentation.Body), maxPresentationBytes+512)
	assert.Contains(t, presentation.Body, "… 2004 more characters")
	assert.Regexp(t, `_Showing \d+ of 40 rows here; the agent received all of them\._$`, presentation.Body)
	assert.Equal(t, 0, strings.Count(presentation.Body, "```")%2, "every fence is closed")
	assert.Contains(t, result.Content, strings.Repeat("x", 6000), "the agent still gets the full values")

	empty := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{Columns: []string{"id"}, Rows: [][]any{}}, nil
	}}
	result, err = harness(t, empty, noRecall).ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": "SELECT id FROM conversations WHERE 0"}, currentCall)
	require.NoError(t, err)
	presentation = presentationOf(t, result)
	assert.Equal(t, "Queried memory (conversations) · no rows", presentation.Summary)
	assert.True(t, strings.HasSuffix(presentation.Body, "_No rows._"))
}

func TestFailedQueryPresentsTheSQL(t *testing.T) {
	fake := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{}, &agent.RPCError{Code: -32602, Message: "SQL logic error: no such column: nope (1)"}
	}}
	h := harness(t, fake, noRecall)
	result, err := h.ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": "SELECT nope FROM events"}, currentCall)
	require.NoError(t, err)
	assert.Contains(t, result.Error, "no such column: nope")
	presentation := presentationOf(t, result)
	assert.Equal(t, "Memory query (events)", presentation.Summary, "hosts add the failed status")
	assert.Equal(t, "```sql\nSELECT nope FROM events\n```", presentation.Body)

	result, err = h.ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": "SELECT 1", "max_rows": 501}, currentCall)
	require.NoError(t, err)
	assert.Equal(t, "Memory query", presentationOf(t, result).Summary)
}

func TestFenceKeepsTextLiteral(t *testing.T) {
	assert.Equal(t, "```text\nplain\n```\n", fencedBlock("text", "plain\n"))
	assert.Equal(t, "`````text\n````x\n`````\n", fencedBlock("text", "````x"))
}
