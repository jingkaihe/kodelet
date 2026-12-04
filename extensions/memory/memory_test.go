package main

import (
	"context"
	"strings"
	"sync"
	"testing"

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

func harness(t *testing.T, querier querier, recall recaller) *extensiontest.Harness {
	t.Helper()
	return harnessWithConfig(t, querier, recall, map[string]any{})
}

func harnessWithConfig(t *testing.T, querier querier, recall recaller, config map[string]any) *extensiontest.Harness {
	t.Helper()
	h := extensiontest.New(newExtension(querier, recall), nil)
	t.Cleanup(h.Close)
	_, err := h.Initialize(t.Context(), initializeParams(config))
	require.NoError(t, err)
	return h
}

func toolNames(result extension.InitializeResult) []string {
	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestRecallIsOptIn(t *testing.T) {
	h := extensiontest.New(newExtension(&fakeQuerier{}, noRecall), nil)
	defer h.Close()
	initialized, err := h.Initialize(t.Context(), initializeParams(map[string]any{}))
	require.NoError(t, err)
	assert.Equal(t, []string{searchToolName, queryToolName}, toolNames(initialized))
	_, err = h.ExecuteTool(t.Context(), recallToolName, map[string]any{"goal": "x"}, currentCall)
	assert.Error(t, err, "memory_recall is not registered by default")

	enabled := extensiontest.New(newExtension(&fakeQuerier{}, noRecall), nil)
	defer enabled.Close()
	initialized, err = enabled.Initialize(t.Context(), initializeParams(map[string]any{"recall": true}))
	require.NoError(t, err)
	assert.Equal(t, []string{searchToolName, queryToolName, recallToolName}, toolNames(initialized))
	assert.Empty(t, initialized.Profiles, "without a profile the daemon's default is used")

	for config, message := range map[string]map[string]any{
		"memory config.recall must be true or false": {"recall": "yes"},
		"set memory config.recall to true":           {"profile": map[string]any{"provider": "openai", "model": "x"}},
	} {
		bad := extensiontest.New(newExtension(&fakeQuerier{}, noRecall), nil)
		_, err := bad.Initialize(t.Context(), initializeParams(message))
		assert.ErrorContains(t, err, config)
		bad.Close()
	}
}

func noRecall(context.Context, recallRequest) (string, error) {
	return "", errors.New("unexpected recall")
}

func TestQueryPrintsShortRowsAsATable(t *testing.T) {
	fake := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{
			Columns:   []string{"conversation_id", "entry_index", "kind", "tool_name"},
			Rows:      [][]any{{"conv-a", float64(6), "tool-result", "bash"}, {"conv-b", float64(2), "text", nil}},
			Truncated: true, IndexPending: 1, ElapsedMs: 7,
		}, nil
	}}
	result, err := harness(t, fake, noRecall).ExecuteTool(t.Context(), queryToolName, map[string]any{
		"sql": " SELECT conversation_id, entry_index, kind, tool_name FROM events ", "max_rows": 2,
	}, currentCall)
	require.NoError(t, err)
	require.Empty(t, result.Error)
	assert.Equal(t, `Current conversation: `+"`conv-current`"+` · 2 rows · 7 ms

| conversation_id | entry_index | kind | tool_name |
| --- | --- | --- | --- |
| conv-a | 6 | tool-result | bash |
| conv-b | 2 | text | NULL |

Note: More rows are available than max_rows (2); narrow the WHERE clause, add LIMIT/OFFSET, or aggregate.
Note: 1 conversation not indexed yet, so recent activity may be missing.`, result.Content)
	assert.Equal(t, []string{"SELECT conversation_id, entry_index, kind, tool_name FROM events"}, fake.calls)
	assert.Equal(t, []agent.QueryConversationsOptions{{MaxRows: 2, MaxCellChars: defaultQueryCellChars}}, fake.options)
	structured := result.StructuredContent.(map[string]any)
	assert.Equal(t, "conv-current", structured["current_conversation_id"])
	assert.Equal(t, true, structured["truncated"])
}

func TestQueryPrintsMultilineRowsAsRecords(t *testing.T) {
	fake := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{
			Columns:        []string{"entry_index", "kind", "tool_name", "content"},
			Rows:           [][]any{{float64(5), "tool-use", "bash", "command: go test ./...\ndescription: Run tests"}, {float64(6), "text", nil, "Done | ok"}},
			TruncatedCells: 2,
		}, nil
	}}
	result, err := harness(t, fake, noRecall).ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": "SELECT 1", "max_cell_chars": 300}, currentCall)
	require.NoError(t, err)
	assert.Equal(t, "Current conversation: `conv-current` · 2 rows · 0 ms\n\n"+
		"--- row 1 ---\nentry_index: 5\nkind: tool-use\ntool_name: bash\ncontent:\ncommand: go test ./...\ndescription: Run tests\n\n"+
		"--- row 2 ---\nentry_index: 6\nkind: text\ncontent: Done | ok\n\n"+
		"Note: 2 values were cut at max_cell_chars (300); select substr(column, start, length) to read the rest.", result.Content)
}

func TestQueryExplainsFailuresSoTheAgentCanRetry(t *testing.T) {
	failures := map[string]error{
		"SELECT nope":        &agent.RPCError{Code: -32602, Message: "SQL logic error: no such column: nope (1)"},
		"SELECT old":         agent.ErrConversationQueryUnsupported,
		"SELECT unreachable": errors.New("dial tcp: connection refused"),
	}
	fake := &fakeQuerier{respond: func(_ int, sql string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{}, failures[sql]
	}}
	h := harness(t, fake, noRecall)
	for sql, message := range map[string]string{
		"SELECT nope":        "The query failed: SQL logic error: no such column: nope (1)\nFix the SQL and retry",
		"SELECT old":         "This Kodelet daemon cannot query conversations",
		"SELECT unreachable": "The query failed: dial tcp: connection refused",
	} {
		result, err := h.ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": sql}, currentCall)
		require.NoError(t, err)
		assert.Contains(t, result.Error, message, sql)
	}
	for _, input := range []map[string]any{
		{"sql": "  "},
		{"sql": "SELECT 1", "max_rows": 501},
		{"sql": "SELECT 1", "max_cell_chars": 20001},
	} {
		result, err := h.ExecuteTool(t.Context(), queryToolName, input, currentCall)
		require.NoError(t, err)
		assert.NotEmpty(t, result.Error, input)
	}
	assert.Len(t, fake.calls, 3, "invalid input never reaches the daemon")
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
	result, err := harness(t, fake, noRecall).ExecuteTool(t.Context(), searchToolName, map[string]any{"query": "staging eu-central-1"}, currentCall)
	require.NoError(t, err)
	require.Empty(t, result.Error)
	require.Len(t, fake.calls, 2)
	assert.Contains(t, fake.calls[0], `MATCH '"staging"* AND "eu-central-1"*'`)
	assert.Contains(t, fake.calls[1], `MATCH '"staging"* OR "eu-central-1"*'`)
	for _, sql := range fake.calls {
		assert.Contains(t, sql, "NOT (e.conversation_id = 'conv-current' AND e.segment >=", "the asking conversation's visible messages are excluded by default")
		assert.Contains(t, sql, "NOT IN (SELECT id FROM conversations WHERE parent_id = 'conv-current')", "and so are its child agents")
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
	structured := result.StructuredContent.(map[string]any)
	assert.Equal(t, true, structured["any_term"])
	assert.Equal(t, float64(2), structured["total"])
}

func TestSearchQuotesUserInputAndFilters(t *testing.T) {
	fake := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) { return searchRows(), nil }}
	h := harness(t, fake, noRecall)
	result, err := h.ExecuteTool(t.Context(), searchToolName, map[string]any{
		"query":           `O'Brien "drop table"`,
		"cwd":             "/srv/it's",
		"kinds":           []string{"tool-result", "thinking", "tool-result"},
		"include_current": true,
		"limit":           3,
	}, currentCall)
	require.NoError(t, err)
	assert.Contains(t, result.Content, "No events in `/srv/it's` match")
	require.Len(t, fake.calls, 2)
	sql := fake.calls[0]
	assert.Contains(t, sql, `MATCH '"O''Brien"* AND "drop table"'`, "terms are quoted for FTS5 and SQL")
	assert.Contains(t, sql, "e.kind IN ('tool-result', 'thinking')")
	assert.Contains(t, sql, "cwd = '/srv/it''s'")
	assert.Less(t, strings.Index(sql, "cwd = '/srv/it''s'"), strings.Index(sql, "LIMIT 2000"),
		"filters apply before the match limit, so out-of-scope matches cannot crowd out in-scope ones")
	assert.NotContains(t, sql, "conv-current", "include_current searches this conversation too")
	assert.Contains(t, sql, "LIMIT 3")

	for _, input := range []map[string]any{
		{"query": `" ; -- "`},
		{"query": "x", "kinds": []string{"secrets"}},
		{"query": "x", "limit": 26},
	} {
		result, err := h.ExecuteTool(t.Context(), searchToolName, input, currentCall)
		require.NoError(t, err)
		assert.NotEmpty(t, result.Error, input)
	}
	assert.Len(t, fake.calls, 2)
}

func TestSearchIncludesCompactedHistoryOfThisConversation(t *testing.T) {
	fake := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return searchRows(
			[]any{"conv-current", "Admin API", "/work", "2026-11-30 11:00:00", float64(1), float64(0), "user", "text", nil, "admin API on port **6101**", float64(2)},
			[]any{"eval-c12-distractor", "Admin API", "/srv/payments", "2026-11-30 11:00:00", float64(1), float64(0), "user", "text", nil, "admin API on port **3443**", float64(2)},
		), nil
	}}
	h := harness(t, fake, noRecall)
	result, err := h.ExecuteTool(t.Context(), searchToolName, map[string]any{"query": "admin port"}, currentCall)
	require.NoError(t, err)
	assert.Contains(t, result.Content, "1. `conv-current` - Admin API (this conversation, from before compaction)")
	assert.Contains(t, fake.calls[0],
		"NOT (e.conversation_id = 'conv-current' AND e.segment >= (SELECT segment_count - 1 FROM conversations WHERE id = 'conv-current'))",
		"only the latest segment, which the agent can see, is skipped")
	assert.NotContains(t, fake.calls[0], "e.conversation_id <> 'conv-current'")

	all := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) { return searchRows(), nil }}
	_, err = harness(t, all, noRecall).ExecuteTool(t.Context(), searchToolName, map[string]any{"query": "admin", "include_current": true}, currentCall)
	require.NoError(t, err)
	assert.NotContains(t, all.calls[0], "conv-current", "include_current searches all of this conversation and its agents")
}

func TestParseSearchTerms(t *testing.T) {
	assert.Equal(t, []searchTerm{{Text: "deploy"}, {Text: "eu-central-1", Phrase: true}, {Text: "go"}}, parseSearchTerms(`deploy "eu-central-1" go -- `))
	assert.Equal(t, []searchTerm{{Text: "unbalanced"}, {Text: "quote"}}, parseSearchTerms(`unbalanced "quote`))
	assert.Empty(t, parseSearchTerms(`"" -- ;`))
}

func TestRecallReturnsTheAgentsCitedAnswer(t *testing.T) {
	var got recallRequest
	h := harnessWithConfig(t, &fakeQuerier{}, func(_ context.Context, request recallRequest) (string, error) {
		got = request
		return "  The region is eu-central-1 (conv-a #40).  ", nil
	}, map[string]any{"recall": true})
	result, err := h.ExecuteTool(t.Context(), recallToolName, map[string]any{"goal": " Which region does staging use? "}, currentCall)
	require.NoError(t, err)
	require.Empty(t, result.Error)
	assert.Equal(t, "The region is eu-central-1 (conv-a #40).", result.Content)
	assert.Equal(t, "Which region does staging use?", got.Goal)
	assert.Equal(t, defaultRecallTurn, got.MaxTurns)
	assert.Empty(t, got.Profile, "without config the daemon's default profile is used")
	assert.Equal(t, "conv-current", got.Call.ConversationID)
	assert.Equal(t, "runner-1", got.Call.RunnerID)
	require.NotNil(t, result.Data["taskRun"])

	failing := harnessWithConfig(t, &fakeQuerier{}, func(context.Context, recallRequest) (string, error) {
		return "", context.DeadlineExceeded
	}, map[string]any{"recall": true})
	result, err = failing.ExecuteTool(t.Context(), recallToolName, map[string]any{"goal": "x"}, currentCall)
	require.NoError(t, err)
	assert.Contains(t, result.Error, "timed out")

	local := extensiontest.New(newExtension(&fakeQuerier{}, noRecall), nil)
	defer local.Close()
	params := extensiontest.DefaultInitializeParams()
	params.Extension.Config = map[string]any{"recall": true}
	_, err = local.Initialize(t.Context(), &params)
	require.NoError(t, err)
	result, err = local.ExecuteTool(t.Context(), recallToolName, map[string]any{"goal": "x"}, currentCall)
	require.NoError(t, err)
	assert.Contains(t, result.Error, "requires a runner-backed conversation")
}

func TestConfiguredProfileSelectsTheRecallModel(t *testing.T) {
	var got recallRequest
	h := extensiontest.New(newExtension(&fakeQuerier{}, func(_ context.Context, request recallRequest) (string, error) {
		got = request
		return "answer", nil
	}), nil)
	defer h.Close()
	initialized, err := h.Initialize(t.Context(), initializeParams(map[string]any{"recall": true, "profile": map[string]any{
		"provider": "openai", "model": "gpt-6-luna", "reasoning_effort": "low",
	}}))
	require.NoError(t, err)
	require.Len(t, initialized.Profiles, 1)
	profile := initialized.Profiles[0]
	assert.True(t, profile.Hidden)
	_, err = h.ExecuteTool(t.Context(), recallToolName, map[string]any{"goal": "x"}, currentCall)
	require.NoError(t, err)
	assert.NotEmpty(t, got.Profile)
	assert.True(t, strings.HasSuffix(got.Profile, recallProfileName), got.Profile)

	for message, profile := range map[string]any{
		"must be a mapping":        "fast",
		"needs provider and model": map[string]any{"provider": "openai"},
		"is not configurable":      map[string]any{"provider": "openai", "model": "x", "allowed_tools": []any{"bash"}},
	} {
		bad := extensiontest.New(newExtension(&fakeQuerier{}, noRecall), nil)
		_, err := bad.Initialize(t.Context(), initializeParams(map[string]any{"recall": true, "profile": profile}))
		assert.ErrorContains(t, err, message)
		bad.Close()
	}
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
