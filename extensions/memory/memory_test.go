package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/sdk/go/agent"
	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/jingkaihe/kodelet/sdk/go/extension/extensiontest"
)

type fakeQuerier struct {
	mu      sync.Mutex
	calls   []string
	options []agent.QueryConversationsOptions
	respond func(call int, sql string) (agent.ConversationQueryResult, error)
}

func (f *fakeQuerier) QueryConversations(_ context.Context, sql string, opts agent.QueryConversationsOptions) (agent.ConversationQueryResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, sql)
	f.options = append(f.options, opts)
	call := len(f.calls)
	f.mu.Unlock()
	return f.respond(call, sql)
}

// returning answers every query with result.
func returning(result agent.ConversationQueryResult) *fakeQuerier {
	return &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) { return result, nil }}
}

var currentCall = extensiontest.WithCall(extension.CallInfo{ConversationID: "conv-current", CWD: "/work"})

// initializeParams describes a runner-hosted extension whose host accepts
// extension profiles. The runner ID comes from initialization.
func initializeParams(config map[string]any) *extension.InitializeParams {
	params := extensiontest.DefaultInitializeParams()
	params.Extension.RunnerID = "runner-1"
	params.Extension.Config = config
	params.Capabilities["profiles"] = map[string]any{"remote": true}
	return &params
}

// newHarness initializes the extension with config.
func newHarness(t *testing.T, querier querier, recall recaller, config map[string]any) (*extensiontest.Harness, extension.InitializeResult, error) {
	t.Helper()
	h := extensiontest.New(newExtension(querier, recall), nil)
	t.Cleanup(h.Close)
	initialized, err := h.Initialize(t.Context(), initializeParams(config))
	return h, initialized, err
}

// harness serves querier with the default config.
func harness(t *testing.T, querier querier) *extensiontest.Harness {
	t.Helper()
	h, _, err := newHarness(t, querier, noRecall, map[string]any{})
	require.NoError(t, err)
	return h
}

// run executes a tool in the current conversation.
func run(t *testing.T, h *extensiontest.Harness, tool string, input map[string]any) extension.ToolResult {
	t.Helper()
	result, err := h.ExecuteTool(t.Context(), tool, input, currentCall)
	require.NoError(t, err)
	return result
}

func noRecall(context.Context, recallRequest) (string, error) {
	return "", errors.New("unexpected recall")
}

// requireMatchesSchema checks structured content after a JSON round trip, as
// code mode validates it against the declared output schema.
func requireMatchesSchema(t *testing.T, schema map[string]any, content any) {
	t.Helper()
	raw, err := json.Marshal(schema)
	require.NoError(t, err)
	var parsed jsonschema.Schema
	require.NoError(t, json.Unmarshal(raw, &parsed))
	resolved, err := parsed.Resolve(nil)
	require.NoError(t, err)
	data, err := json.Marshal(content)
	require.NoError(t, err)
	var instance any
	require.NoError(t, json.Unmarshal(data, &instance))
	require.NoError(t, resolved.Validate(instance), string(data))
}

func TestRecallIsOptIn(t *testing.T) {
	h, initialized, err := newHarness(t, &fakeQuerier{}, noRecall, map[string]any{})
	require.NoError(t, err)
	schemas := map[string]any{}
	for _, tool := range initialized.Tools {
		schemas[tool.Name] = tool.OutputSchema
	}
	want, err := json.Marshal(map[string]any{searchToolName: searchOutputSchema, queryToolName: queryOutputSchema})
	require.NoError(t, err)
	got, err := json.Marshal(schemas)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got), "only search and query are registered, with their output schemas")
	_, err = h.ExecuteTool(t.Context(), recallToolName, map[string]any{"goal": "x"}, currentCall)
	assert.Error(t, err, "memory_recall is not registered by default")

	_, initialized, err = newHarness(t, &fakeQuerier{}, noRecall, map[string]any{"recall": true})
	require.NoError(t, err)
	var names []string
	for _, tool := range initialized.Tools {
		names = append(names, tool.Name)
	}
	assert.Equal(t, []string{searchToolName, queryToolName, recallToolName}, names)
	assert.Empty(t, initialized.Profiles, "without a profile the daemon's default is used")
}

func TestInvalidConfigFailsInitialization(t *testing.T) {
	for message, config := range map[string]map[string]any{
		"memory config.recall must be true or false": {"recall": "yes"},
		"set memory config.recall to true":           {"profile": map[string]any{"provider": "openai", "model": "x"}},
		"must be a mapping":                          {"recall": true, "profile": "fast"},
		"needs provider and model":                   {"recall": true, "profile": map[string]any{"provider": "openai"}},
		"is not configurable": {"recall": true, "profile": map[string]any{
			"provider": "openai", "model": "x", "allowed_tools": []any{"bash"},
		}},
	} {
		_, _, err := newHarness(t, &fakeQuerier{}, noRecall, config)
		assert.ErrorContains(t, err, message)
	}
}

func TestQueryShowsShortRowsAsTables(t *testing.T) {
	fake := returning(agent.ConversationQueryResult{
		Columns: []string{"conversation_id", "entry_index", "tool_name", "snippet"},
		Rows: [][]any{
			{"eval-c01-flaky", float64(3), "bash", "--- FAIL: **TestCartTotals** | x_y"},
			{"eval-c09", float64(12), nil, "<b>nil</b> pointer"},
		},
		Truncated: true, IndexPending: 1, ElapsedMs: 7,
	})
	sql := "SELECT e.conversation_id, e.entry_index, e.tool_name, snippet(events_fts, 0, '**', '**', '…', 8) AS snippet\n" +
		"FROM events_fts JOIN events e ON e.id = events_fts.rowid WHERE events_fts MATCH 'TestCartTotals'"
	result := run(t, harness(t, fake), queryToolName, map[string]any{"sql": " " + sql + " ", "max_rows": 2})
	require.Empty(t, result.Error)
	assert.Equal(t, []string{sql}, fake.calls)
	assert.Equal(t, []agent.QueryConversationsOptions{{MaxRows: 2, MaxCellChars: defaultQueryCellChars}}, fake.options)

	assert.Equal(t, "Current conversation: `conv-current` · 2 rows · 7 ms\n\n"+
		"| conversation_id | entry_index | tool_name | snippet |\n"+
		"| --- | --- | --- | --- |\n"+
		"| eval-c01-flaky | 3 | bash | --- FAIL: **TestCartTotals** \\| x_y |\n"+
		"| eval-c09 | 12 | NULL | <b>nil</b> pointer |\n\n"+
		"Note: More rows are available than max_rows (2); narrow the WHERE clause, add LIMIT/OFFSET, or aggregate.\n"+
		"Note: 1 conversation not indexed yet, so recent activity may be missing.", result.Content)
	requireMatchesSchema(t, queryOutputSchema, result.StructuredContent)
	assert.Equal(t, "conv-current", result.StructuredContent.(map[string]any)["current_conversation_id"])

	presentation := presentationOf(t, result)
	assert.Equal(t, "Queried memory (events_fts, events) · first 2 rows", presentation.Summary)
	assert.Equal(t, "markdown", presentation.Format)
	assert.Equal(t, "```sql\n"+sql+"\n```\n\n"+
		"| conversation\\_id | entry\\_index | tool\\_name | snippet |\n"+
		"| --- | ---: | --- | --- |\n"+
		"| eval-c01-flaky | 3 | bash | --- FAIL: \\*\\*TestCartTotals\\*\\* \\| x\\_y |\n"+
		"| eval-c09 | 12 | _null_ | \\<b\\>nil\\</b\\> pointer |\n\n"+
		"_The query matched more rows than it returned. 1 conversation not indexed yet._", presentation.Body)
}

func TestQueryPrintsMultilineRowsAsRecords(t *testing.T) {
	fake := returning(agent.ConversationQueryResult{
		Columns:        []string{"entry_index", "kind", "tool_name", "content"},
		Rows:           [][]any{{float64(5), "tool-use", "bash", "command: go test ./...\ndescription: Run tests"}, {float64(6), "text", nil, "Done | ok"}},
		TruncatedCells: 2,
	})
	result := run(t, harness(t, fake), queryToolName, map[string]any{"sql": "SELECT 1", "max_cell_chars": 300})
	assert.Equal(t, "Current conversation: `conv-current` · 2 rows · 0 ms\n\n"+
		"--- row 1 ---\nentry_index: 5\nkind: tool-use\ntool_name: bash\ncontent:\ncommand: go test ./...\ndescription: Run tests\n\n"+
		"--- row 2 ---\nentry_index: 6\nkind: text\ncontent: Done | ok\n\n"+
		"Note: 2 values were cut at max_cell_chars (300); select substr(column, start, length) to read the rest.", result.Content)
}

func TestQueryExplainsFailuresSoTheAgentCanRetry(t *testing.T) {
	failures := []struct {
		sql, message, summary string
		err                   error
	}{
		{
			"SELECT nope FROM events", "The query failed: SQL logic error: no such column: nope (1)\nFix the SQL and retry", "Memory query (events)",
			&agent.RPCError{Code: -32602, Message: "SQL logic error: no such column: nope (1)"},
		},
		{"SELECT old", "This Kodelet daemon cannot query conversations", "Memory query", agent.ErrConversationQueryUnsupported},
		{"SELECT unreachable", "The query failed: dial tcp: connection refused", "Memory query", errors.New("dial tcp: connection refused")},
	}
	fake := &fakeQuerier{respond: func(call int, _ string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{}, failures[call-1].err
	}}
	h := harness(t, fake)
	for _, failure := range failures {
		result := run(t, h, queryToolName, map[string]any{"sql": failure.sql})
		assert.Contains(t, result.Error, failure.message)
		presentation := presentationOf(t, result)
		assert.Equal(t, failure.summary, presentation.Summary, "hosts add the failed status")
		assert.Equal(t, "```sql\n"+failure.sql+"\n```", presentation.Body)
	}
	for _, input := range []map[string]any{
		{"sql": "  "},
		{"sql": "SELECT 1", "max_rows": 501},
		{"sql": "SELECT 1", "max_cell_chars": 20001},
	} {
		assert.NotEmpty(t, run(t, h, queryToolName, input).Error, input)
	}
	assert.Len(t, fake.calls, len(failures), "invalid input never reaches the daemon")
}

func searchRows(rows ...[]any) agent.ConversationQueryResult {
	return agent.ConversationQueryResult{
		Columns: []string{"conversation_id", "title", "cwd", "updated_at", "hit_count", "entry_index", "role", "kind", "tool_name", "snippet", "total"},
		Rows:    rows,
	}
}

func TestSearchRetriesWithAnyTermAndPointsAtTheEvents(t *testing.T) {
	fake := &fakeQuerier{respond: func(call int, _ string) (agent.ConversationQueryResult, error) {
		if call == 1 {
			return searchRows(), nil
		}
		return searchRows(
			[]any{"conv-a", "Deploy pipeline", "/srv/app", "2026-12-01 14:03:00", float64(4), float64(40), "user", "tool-result", "bash", "region: **eu-central-1**\nok", float64(2)},
			[]any{"conv-a", "Deploy pipeline", "/srv/app", "2026-12-01 14:03:00", float64(4), float64(12), "user", "text", nil, "move the **staging** region", float64(2)},
			[]any{"conv-b", "", nil, "2026-11-20 09:00:00", float64(1), float64(3), "assistant", "text", nil, "**staging** is down", float64(2)},
		), nil
	}}
	result := run(t, harness(t, fake), searchToolName, map[string]any{"query": "staging eu-central-1"})
	require.Empty(t, result.Error)
	require.Len(t, fake.calls, 2)
	assert.Contains(t, fake.calls[0], `MATCH '"staging"* AND "eu-central-1"*'`)
	assert.Contains(t, fake.calls[1], `MATCH '"staging"* OR "eu-central-1"*'`)
	for _, sql := range fake.calls {
		assert.Contains(t, sql, "e.kind <> 'thinking'")
		assert.Contains(t, sql, "LIMIT 8")
	}
	assert.Equal(t, "No single event contained every term, so these events match any of them.\n"+
		"Found 2 conversations with events matching `staging eu-central-1`. Cite hits as `<conversation_id> #<entry_index>`.\n\n"+
		"1. `conv-a` - Deploy pipeline\n"+
		"   updated 2026-12-01 14:03:00 UTC · /srv/app · 4 matching events\n"+
		"   - #40 user tool-result bash: region: **eu-central-1** ok\n"+
		"   - #12 user text: move the **staging** region\n\n"+
		"2. `conv-b` - (untitled)\n"+
		"   updated 2026-11-20 09:00:00 UTC · 1 matching event\n"+
		"   - #3 assistant text: **staging** is down\n\n"+
		"Read the events around a hit with memory_query, for example:\n"+
		"SELECT entry_index, role, kind, tool_name, content FROM events WHERE conversation_id = 'conv-a' AND entry_index BETWEEN 37 AND 46 ORDER BY entry_index",
		result.Content)
	requireMatchesSchema(t, searchOutputSchema, result.StructuredContent)
	structured := result.StructuredContent.(map[string]any)
	assert.Equal(t, true, structured["any_term"])
	assert.Equal(t, float64(2), structured["total"])
}

func TestSearchQuotesUserInputAndFilters(t *testing.T) {
	fake := returning(searchRows())
	h := harness(t, fake)
	result := run(t, h, searchToolName, map[string]any{
		"query":           `O'Brien "drop table"`,
		"cwd":             "/srv/it's",
		"kinds":           []string{"tool-result", "thinking", "tool-result"},
		"include_current": true,
		"limit":           3,
	})
	assert.Contains(t, result.Content, "No events in `/srv/it's` match")
	requireMatchesSchema(t, searchOutputSchema, result.StructuredContent)
	require.Len(t, fake.calls, 2)
	sql := fake.calls[0]
	assert.Contains(t, sql, `MATCH '"O''Brien"* AND "drop table"'`, "terms are quoted for FTS5 and SQL")
	assert.Contains(t, sql, "e.kind IN ('tool-result', 'thinking')")
	assert.Contains(t, sql, "cwd = '/srv/it''s'")
	assert.Less(t, strings.Index(sql, "cwd = '/srv/it''s'"), strings.Index(sql, "LIMIT 2000"),
		"filters apply before the match limit, so out-of-scope matches cannot crowd out in-scope ones")
	assert.NotContains(t, sql, "conv-current", "include_current searches all of this conversation and its agents")
	assert.Contains(t, sql, "LIMIT 3")

	for _, input := range []map[string]any{
		{"query": `" ; -- "`},
		{"query": "x", "kinds": []string{"secrets"}},
		{"query": "x", "limit": 26},
	} {
		assert.NotEmpty(t, run(t, h, searchToolName, input).Error, input)
	}
	assert.Len(t, fake.calls, 2)
}

func TestSearchSkipsOnlyWhatThisConversationCanSee(t *testing.T) {
	fake := returning(searchRows(
		[]any{"conv-current", "Admin API", "/work", "2026-11-30 11:00:00", float64(1), float64(0), "user", "text", nil, "admin API on port **6101**", float64(2)},
		[]any{"eval-c12-distractor", "Admin API", "/srv/payments", "2026-11-30 11:00:00", float64(1), float64(0), "user", "text", nil, "admin API on port **3443**", float64(2)},
	))
	result := run(t, harness(t, fake), searchToolName, map[string]any{"query": "admin port"})
	assert.Contains(t, result.Content, "1. `conv-current` - Admin API (this conversation, from before compaction)")
	assert.Contains(t, fake.calls[0],
		"NOT (e.conversation_id = 'conv-current' AND e.segment >= (SELECT segment_count - 1 FROM conversations WHERE id = 'conv-current'))",
		"only the latest segment, which the agent can see, is skipped")
	assert.Contains(t, fake.calls[0], "NOT IN (SELECT id FROM conversations WHERE parent_id = 'conv-current')",
		"and so are its child agents")
}

func TestParseSearchTerms(t *testing.T) {
	assert.Equal(t, []searchTerm{{Text: "deploy"}, {Text: "eu-central-1", Phrase: true}, {Text: "go"}}, parseSearchTerms(`deploy "eu-central-1" go -- `))
	assert.Equal(t, []searchTerm{{Text: "unbalanced"}, {Text: "quote"}}, parseSearchTerms(`unbalanced "quote`))
	assert.Empty(t, parseSearchTerms(`"" -- ;`))
}

func TestRecallReturnsTheAgentsCitedAnswer(t *testing.T) {
	var got recallRequest
	h, _, err := newHarness(t, &fakeQuerier{}, func(_ context.Context, request recallRequest) (string, error) {
		got = request
		return "  The region is eu-central-1 (conv-a #40).  ", nil
	}, map[string]any{"recall": true})
	require.NoError(t, err)
	result := run(t, h, recallToolName, map[string]any{"goal": " Which region does staging use? "})
	require.Empty(t, result.Error)
	assert.Equal(t, "The region is eu-central-1 (conv-a #40).", result.Content)
	assert.Equal(t, "Which region does staging use?", got.Goal)
	assert.Equal(t, defaultRecallTurn, got.MaxTurns)
	assert.Empty(t, got.Profile, "without config the daemon's default profile is used")
	assert.Equal(t, "conv-current", got.Call.ConversationID)
	assert.Equal(t, "runner-1", got.Call.RunnerID)
	require.NotNil(t, result.Data["taskRun"])

	failing, _, err := newHarness(t, &fakeQuerier{}, func(context.Context, recallRequest) (string, error) {
		return "", context.DeadlineExceeded
	}, map[string]any{"recall": true})
	require.NoError(t, err)
	assert.Contains(t, run(t, failing, recallToolName, map[string]any{"goal": "x"}).Error, "timed out")

	local := extensiontest.New(newExtension(&fakeQuerier{}, noRecall), nil)
	defer local.Close()
	params := extensiontest.DefaultInitializeParams()
	params.Extension.Config = map[string]any{"recall": true}
	_, err = local.Initialize(t.Context(), &params)
	require.NoError(t, err)
	assert.Contains(t, run(t, local, recallToolName, map[string]any{"goal": "x"}).Error, "requires a runner-backed conversation")
}

func TestConfiguredProfileSelectsTheRecallModel(t *testing.T) {
	var got recallRequest
	h, initialized, err := newHarness(t, &fakeQuerier{}, func(_ context.Context, request recallRequest) (string, error) {
		got = request
		return "answer", nil
	}, map[string]any{"recall": true, "profile": map[string]any{
		"provider": "openai", "model": "gpt-6-luna", "reasoning_effort": "low",
	}})
	require.NoError(t, err)
	require.Len(t, initialized.Profiles, 1)
	assert.True(t, initialized.Profiles[0].Hidden)
	run(t, h, recallToolName, map[string]any{"goal": "x"})
	assert.True(t, strings.HasSuffix(got.Profile, recallProfileName), got.Profile)
}

func TestRecallInstructionsLimitTheChildToMemoryTools(t *testing.T) {
	h := extensiontest.New(recallInstructions(7, "conv-asking"), nil)
	defer h.Close()
	result, err := h.HandleEvent(t.Context(), "agent.init", map[string]any{
		"allowedTools": []string{"bash", "memory_search", "memory_query", "memory_recall", "file_write"},
	})
	require.NoError(t, err)
	require.NotNil(t, result.Tools)
	assert.Equal(t, []string{"bash", "memory_recall", "file_write"}, result.Tools.Disable, "no recursion or side effects")
	assert.Equal(t, []string{"memory_search", "memory_query"}, result.Tools.Enable)
	require.NotNil(t, result.SystemPrompt)
	require.NotNil(t, result.SystemPrompt.Append)
	assert.Contains(t, *result.SystemPrompt.Append, "Conversation conv-asking asked this question")
	assert.Contains(t, *result.SystemPrompt.Append, "within 7 turns")
	assert.Contains(t, recallMessage("Find the region", "conv-asking"), "Goal: Find the region")
}
