package eventlog

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/pkg/conversations/searchindex"
	"github.com/jingkaihe/kodelet/pkg/conversations/sqlite"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

const anthropicTranscript = `[
	{"role": "user", "content": [{"type": "text", "text": "Please inspect the price columns"}]},
	{"role": "assistant", "content": [
		{"type": "thinking", "thinking": "private reasoning words", "signature": "sig"},
		{"type": "text", "text": "I will describe the table."},
		{"type": "tool_use", "id": "toolu_1", "name": "bash", "input": {"command": "sqlite3 shop.db .schema", "description": "Describe tables", "timeout": 10}}
	]},
	{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": [{"type": "text", "text": "CREATE TABLE items_g2 (prc_v2 INTEGER) -- migrated price column"}]}]},
	{"role": "assistant", "content": [{"type": "text", "text": "The schema is described."}]}
]`

const appendedTranscript = `[
	{"role": "user", "content": [{"type": "text", "text": "Please inspect the price columns"}]},
	{"role": "assistant", "content": [
		{"type": "thinking", "thinking": "private reasoning words", "signature": "sig"},
		{"type": "text", "text": "I will describe the table."},
		{"type": "tool_use", "id": "toolu_1", "name": "bash", "input": {"command": "sqlite3 shop.db .schema", "description": "Describe tables", "timeout": 10}}
	]},
	{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": [{"type": "text", "text": "CREATE TABLE items_g2 (prc_v2 INTEGER) -- migrated price column"}]}]},
	{"role": "assistant", "content": [{"type": "text", "text": "The schema is described."}]},
	{"role": "user", "content": [{"type": "text", "text": "Thanks, remember the zebra marker"}]}
]`

func testRecord(id string) convtypes.ConversationRecord {
	record := convtypes.NewConversationRecord(id)
	record.Provider = "anthropic"
	record.CWD = "/workspace/shop"
	record.Summary = "Price columns"
	record.RawMessages = json.RawMessage(anthropicTranscript)
	record.CompactionHistory = &convtypes.CompactionHistory{Segments: []convtypes.CompactedSegment{{
		RawMessages: json.RawMessage(`[{"role": "user", "content": [{"type": "text", "text": "Archived question about kumquats"}]}]`),
		Marker: llmtypes.CompactionMarker{
			ID: "marker", Method: "summary", Summary: "Earlier we fixed the parser.",
			CreatedAt: time.Date(2026, 11, 1, 9, 30, 0, 0, time.UTC),
		},
	}}}
	return record
}

func openEventLog(t *testing.T) *Store {
	t.Helper()
	database, err := db.Open(t.Context(), filepath.Join(t.TempDir(), FileName))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	store, err := NewStore(t.Context(), database)
	require.NoError(t, err)
	return store
}

func query(t *testing.T, store *Store, sql string) convtypes.EventQueryResponse {
	t.Helper()
	response, err := store.Query(t.Context(), convtypes.EventQueryRequest{SQL: sql})
	require.NoError(t, err)
	return response
}

func TestBuildDocumentProjectsEveryEntryAtSearchPositions(t *testing.T) {
	record := testRecord("conv-1")
	resultTime := time.Date(2026, 12, 1, 14, 3, 0, 0, time.UTC)
	record.ToolResults = map[string]tooltypes.StructuredToolResult{
		"toolu_1": {ToolName: "bash", Success: false, Error: "exit status 1", Timestamp: resultTime},
	}

	document, err := BuildDocument(record)
	require.NoError(t, err)
	assert.Equal(t, 2, document.Conversation.SegmentCount)
	assert.Equal(t, "Price columns", document.Conversation.Title)

	type row struct {
		Index   int
		Segment int
		Role    string
		Kind    string
		Tool    string
		IsError bool
		Content string
	}
	var rows []row
	for _, event := range document.Events {
		rows = append(rows, row{event.EntryIndex, event.Segment, event.Role, event.Kind, event.ToolName, event.IsError, event.Content})
	}
	assert.Equal(t, []row{
		{0, 0, "user", "text", "", false, "Archived question about kumquats"},
		{1, 0, "assistant", "compaction", "", false, "Earlier we fixed the parser."},
		{2, 1, "user", "text", "", false, "Please inspect the price columns"},
		{3, 1, "assistant", "thinking", "", false, "private reasoning words"},
		{4, 1, "assistant", "text", "", false, "I will describe the table."},
		{5, 1, "assistant", "tool-use", "bash", false, "command: sqlite3 shop.db .schema\ndescription: Describe tables\ntimeout: 10"},
		{6, 1, "user", "tool-result", "bash", true, "CREATE TABLE items_g2 (prc_v2 INTEGER) -- migrated price column"},
		{7, 1, "assistant", "text", "", false, "The schema is described."},
	}, rows, "thinking and tool output are projected, unlike the search index")
	require.NotNil(t, document.Events[6].CreatedAt)
	assert.Equal(t, resultTime, *document.Events[6].CreatedAt)
	require.NotNil(t, document.Events[1].CreatedAt)

	// Every search entry points at the event holding the same text, so search
	// hits, citations, and event log reads share one numbering.
	search, err := searchindex.BuildDocument(record)
	require.NoError(t, err)
	checked := 0
	for _, entry := range search.Entries {
		if entry.EntryIndex < 0 {
			continue
		}
		event := document.Events[entry.EntryIndex]
		assert.Equal(t, entry.Kind, event.Kind, "entry %d", entry.EntryIndex)
		if entry.Kind == convtypes.SearchEntryKindToolUse {
			assert.Equal(t, entry.Payload, event.ToolName+"\n"+event.Content)
		} else {
			assert.Equal(t, entry.Payload, event.Content)
		}
		checked++
	}
	assert.Equal(t, 6, checked)
}

func TestBuildDocumentUsesRegisteredToolNames(t *testing.T) {
	record := convtypes.NewConversationRecord("conv-subscription")
	record.Provider = "anthropic"
	// Anthropic subscription mode saves capitalized tool names.
	record.RawMessages = json.RawMessage(`[
		{"role": "user", "content": [{"type": "text", "text": "List files"}]},
		{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": {"command": "ls"}},
			{"type": "tool_use", "id": "toolu_2", "name": "Memory_query", "input": {"sql": "SELECT 1"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_1", "content": [{"type": "text", "text": "README.md"}]}
		]}
	]`)
	record.ToolResults = map[string]tooltypes.StructuredToolResult{"toolu_1": {ToolName: "bash", Success: true}}

	document, err := BuildDocument(record)
	require.NoError(t, err)
	var names []string
	for _, event := range document.Events {
		names = append(names, event.Kind+":"+event.ToolName)
	}
	assert.Equal(t, []string{"text:", "tool-use:bash", "tool-use:Memory_query", "tool-result:bash"}, names,
		"calls with a saved result use its registered name; others keep the stored name")
}

func TestBuildDocumentReturnsMetadataForUnreadableTranscript(t *testing.T) {
	record := convtypes.NewConversationRecord("broken")
	record.Provider = "anthropic"
	record.RawMessages = json.RawMessage(`{"not": "a transcript"}`)
	document, err := BuildDocument(record)
	require.Error(t, err)
	assert.Equal(t, "broken", document.Conversation.ID)
	assert.Empty(t, document.Events)
}

func TestBuildDocumentKeepsLongContentWhole(t *testing.T) {
	long := strings.Repeat("é", 100_000) + "MIDDLE" + strings.Repeat("ü", 100_000)
	raw, err := json.Marshal([]any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": long}}}})
	require.NoError(t, err)
	record := testRecord("long")
	record.RawMessages = raw
	record.CompactionHistory = nil
	document, err := BuildDocument(record)
	require.NoError(t, err)
	require.Len(t, document.Events, 1)
	assert.Equal(t, long, document.Events[0].Content, "the event log is lossless")
	assert.Equal(t, len(long), document.Events[0].ContentBytes)
}

func TestIndexerProjectsAppendsAndPrunesSavedConversations(t *testing.T) {
	conversationStore := sqlite.NewStore(dbtest.OpenTemp(t))
	first := testRecord("conv-1")
	require.NoError(t, conversationStore.Save(t.Context(), first))
	second := testRecord("conv-2")
	second.RawMessages = json.RawMessage(`[{"role": "user", "content": [{"type": "text", "text": "Unrelated question"}]}]`)
	second.CompactionHistory = nil
	second.Metadata = map[string]any{convtypes.ParentConversationIDMetadataKey: "conv-1"}
	second.Summary = ""
	require.NoError(t, conversationStore.Save(t.Context(), second))

	store := openEventLog(t)
	indexer := NewIndexer(store, conversationStore, WithRefreshBudget(5*time.Second))
	pending, err := indexer.Refresh(t.Context())
	require.NoError(t, err)
	assert.Zero(t, pending)

	// Tool output is searchable in the event log but not in conversation search.
	hits := query(t, store, `
		SELECT e.conversation_id, e.entry_index, e.kind, e.tool_name
		FROM events_fts JOIN events e ON e.id = events_fts.rowid
		WHERE events_fts MATCH 'prc_v2' ORDER BY bm25(events_fts)`)
	assert.Equal(t, [][]any{{"conv-1", int64(6), "tool-result", "bash"}}, hits.Rows)
	searchResult, err := conversationStore.Query(t.Context(), convtypes.QueryOptions{SearchTerm: "prc_v2"})
	require.NoError(t, err)
	assert.Empty(t, searchResult.ConversationSummaries, "conversation search does not index tool output")

	conversations := query(t, store, `SELECT id, parent_id, title, event_count, segment_count, cwd FROM conversations ORDER BY id`)
	assert.Equal(t, [][]any{
		{"conv-1", nil, "Price columns", int64(8), int64(2), "/workspace/shop"},
		{"conv-2", "conv-1", "Unrelated question", int64(1), int64(1), "/workspace/shop"},
	}, conversations.Rows, "unnamed conversations are titled by their first message")
	recent := query(t, store, `SELECT count(*) FROM conversations WHERE updated_at >= datetime('now', '-1 day')`)
	assert.Equal(t, [][]any{{int64(2)}}, recent.Rows, "times compare with SQLite datetime()")

	before := query(t, store, `SELECT id FROM events WHERE conversation_id = 'conv-1' ORDER BY entry_index`)
	first.RawMessages = json.RawMessage(appendedTranscript)
	first.UpdatedAt = first.UpdatedAt.Add(time.Minute)
	require.NoError(t, conversationStore.Save(t.Context(), first))
	pending, err = indexer.Refresh(t.Context())
	require.NoError(t, err)
	assert.Zero(t, pending)
	after := query(t, store, `SELECT id FROM events WHERE conversation_id = 'conv-1' ORDER BY entry_index`)
	require.Len(t, after.Rows, 9)
	assert.Equal(t, before.Rows, after.Rows[:8], "appending keeps existing event rows")
	zebra := query(t, store, `SELECT entry_index FROM events_fts JOIN events ON events.id = events_fts.rowid WHERE events_fts MATCH 'zebra'`)
	assert.Equal(t, [][]any{{int64(8)}}, zebra.Rows)

	require.NoError(t, conversationStore.Delete(t.Context(), "conv-2"))
	_, err = indexer.Refresh(t.Context())
	require.NoError(t, err)
	remaining := query(t, store, `SELECT (SELECT group_concat(id) FROM conversations), (SELECT count(*) FROM events WHERE conversation_id = 'conv-2')`)
	assert.Equal(t, [][]any{{"conv-1", int64(0)}}, remaining.Rows)
}

func TestIndexerProjectsLikeAFullyLoadedRecord(t *testing.T) {
	conversationStore := sqlite.NewStore(dbtest.OpenTemp(t))
	record := testRecord("conv-results")
	record.RawMessages = json.RawMessage(`[
		{"role": "user", "content": [{"type": "text", "text": "Render the diagram"}]},
		{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": {"command": "ls"}},
			{"type": "tool_use", "id": "toolu_2", "name": "image", "input": {"path": "diagram.png"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_1", "content": [{"type": "text", "text": "diagram.png"}]},
			{"type": "tool_result", "tool_use_id": "toolu_2", "content": []}
		]}
	]`)
	timestamp := time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)
	record.ToolResults = map[string]tooltypes.StructuredToolResult{
		"toolu_1": {
			ToolName: "bash", Success: true, Timestamp: timestamp,
			Metadata: tooltypes.BashMetadata{Command: "ls", Output: "diagram.png"},
		},
		"toolu_2": {ToolName: "image", Error: "unreadable image", Timestamp: timestamp},
	}
	require.NoError(t, conversationStore.Save(t.Context(), record))

	store := openEventLog(t)
	indexer := NewIndexer(store, conversationStore, WithRefreshBudget(5*time.Second))
	pending, err := indexer.Refresh(t.Context())
	require.NoError(t, err)
	require.Zero(t, pending)

	loaded, err := conversationStore.Load(t.Context(), record.ID)
	require.NoError(t, err)
	want, err := BuildDocument(loaded)
	require.NoError(t, err)
	var wantRows [][]any
	for _, event := range want.Events {
		createdAt := any(nil)
		if event.CreatedAt != nil {
			createdAt = formatTime(*event.CreatedAt)
		}
		isError := int64(0)
		if event.IsError {
			isError = 1
		}
		wantRows = append(wantRows, []any{
			int64(event.EntryIndex), event.Kind, nullable(event.ToolName), isError, event.Content, createdAt,
		})
	}
	got := query(t, store, `SELECT entry_index, kind, tool_name, is_error, content, created_at
		FROM events WHERE conversation_id = 'conv-results' ORDER BY entry_index`)
	assert.Equal(t, wantRows, got.Rows, "summaries of tool results project like whole ones")

	blank := query(t, store, `SELECT content FROM events WHERE tool_call_id = 'toolu_2' AND kind = 'tool-result'`)
	require.Len(t, blank.Rows, 1)
	assert.Contains(t, blank.Rows[0][0], `"error":"unreadable image"`,
		"a blank output is replaced by the whole serialized result")
}

func TestReplaceKeepsFullTextSearchInStep(t *testing.T) {
	store := openEventLog(t)
	document := func(texts ...string) Document {
		now := time.Now()
		document := Document{Conversation: Conversation{ID: "conv", Title: "Search", CreatedAt: now, UpdatedAt: now}}
		for i, text := range texts {
			document.Events = append(document.Events, Event{
				EntryIndex: i, Role: "user", Kind: convtypes.EventKindText, Content: text, ContentBytes: len(text),
			})
		}
		return document
	}
	matches := func(term string) [][]any {
		return query(t, store, `SELECT e.entry_index FROM events_fts JOIN events e ON e.id = events_fts.rowid
			WHERE events_fts MATCH '`+term+`' ORDER BY e.entry_index`).Rows
	}

	texts := make([]string, 200)
	for i := range texts {
		texts[i] = fmt.Sprintf("filler%d words", i)
	}
	texts[1] = "bravo kept"
	texts[199] = "charlie replaced"
	require.NoError(t, store.Replace(t.Context(), document(texts...)))
	var dataRows int
	require.NoError(t, store.db.Reader.GetContext(t.Context(), &dataRows, `SELECT COUNT(*) FROM events_fts_data`))
	// Averages, structure and one leaf: indexing event by event would write,
	// then merge, a segment per event.
	assert.LessOrEqual(t, dataRows, 3, "a conversation's events are indexed as one segment")
	assert.Equal(t, [][]any{{int64(1)}}, matches("bravo"))
	assert.Equal(t, [][]any{{int64(199)}}, matches("charlie"))

	require.NoError(t, store.Replace(t.Context(), document("filler0 words", "bravo kept", "delta appended")))
	assert.Equal(t, [][]any{{int64(1)}}, matches("bravo"))
	assert.Empty(t, matches("charlie"), "deleted events leave the index")
	assert.Empty(t, matches("filler5"))
	assert.Equal(t, [][]any{{int64(2)}}, matches("delta"))
	_, err := store.db.Writer.ExecContext(t.Context(), `INSERT INTO events_fts(events_fts, rank) VALUES ('integrity-check', 1)`)
	assert.NoError(t, err, "the index matches the events table")
}

func TestRefreshReportsPendingWhenBudgetExpires(t *testing.T) {
	conversationStore := sqlite.NewStore(dbtest.OpenTemp(t))
	for _, id := range []string{"a", "b", "c"} {
		require.NoError(t, conversationStore.Save(t.Context(), testRecord(id)))
	}
	indexer := NewIndexer(openEventLog(t), conversationStore, WithRefreshBudget(time.Nanosecond))
	pending, err := indexer.Refresh(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 3, pending)
}

func TestRefreshPrunesDeletedConversationsWhileAnotherPassIndexes(t *testing.T) {
	conversationStore := sqlite.NewStore(dbtest.OpenTemp(t))
	kept := testRecord("kept")
	require.NoError(t, conversationStore.Save(t.Context(), kept))
	require.NoError(t, conversationStore.Save(t.Context(), testRecord("deleted")))
	store := openEventLog(t)
	indexer := NewIndexer(store, conversationStore, WithRefreshBudget(5*time.Second))
	_, err := indexer.Refresh(t.Context())
	require.NoError(t, err)

	require.NoError(t, conversationStore.Delete(t.Context(), "deleted"))
	kept.UpdatedAt = kept.UpdatedAt.Add(time.Minute)
	require.NoError(t, conversationStore.Save(t.Context(), kept))
	indexer.refreshBudget = 50 * time.Millisecond
	indexer.lock <- struct{}{} // another pass is indexing a large conversation
	pending, err := indexer.Refresh(t.Context())
	<-indexer.lock
	require.NoError(t, err)
	assert.Equal(t, 1, pending, "the changed conversation waits for the lock")
	remaining := query(t, store, `SELECT (SELECT group_concat(id) FROM conversations), (SELECT count(*) FROM events WHERE conversation_id = 'deleted')`)
	assert.Equal(t, [][]any{{"kept", int64(0)}}, remaining.Rows)
}

func TestIndexerFollowsAMovedConversation(t *testing.T) {
	database := dbtest.OpenTemp(t)
	conversationStore := sqlite.NewStore(database)
	record := testRecord("moved")
	record.Metadata = map[string]any{convtypes.RunnerIDMetadataKey: "runner-a"}
	require.NoError(t, conversationStore.Save(t.Context(), record))
	store := openEventLog(t)
	indexer := NewIndexer(store, conversationStore, WithRefreshBudget(5*time.Second))
	_, err := indexer.Refresh(t.Context())
	require.NoError(t, err)

	// Like conversation move, change the directory and runner but keep
	// updated_at.
	for _, table := range []string{"conversations", "conversation_summaries"} {
		_, err := database.Writer.ExecContext(t.Context(), `UPDATE `+table+` SET cwd = ?,
			metadata = json_set(metadata, '$.runner_id', ?) WHERE id = ?`, "/workspace/other", "runner-b", "moved")
		require.NoError(t, err)
	}
	pending, err := indexer.Refresh(t.Context())
	require.NoError(t, err)
	assert.Zero(t, pending)
	assert.Equal(t, [][]any{{"/workspace/other", "runner-b"}}, query(t, store, `SELECT cwd, runner_id FROM conversations`).Rows)

	pending, err = indexer.Refresh(t.Context())
	require.NoError(t, err)
	assert.Zero(t, pending, "the moved conversation stays current")
}

// failingSource fails to load one conversation.
type failingSource struct {
	Source
	fail string
}

func (s *failingSource) LoadEventSource(ctx context.Context, id string) (convtypes.ConversationRecord, error) {
	if id == s.fail {
		return convtypes.ConversationRecord{}, errors.New("corrupt record")
	}
	return s.Source.LoadEventSource(ctx, id)
}

func TestIndexerSkipsAnUnreadableConversation(t *testing.T) {
	conversationStore := sqlite.NewStore(dbtest.OpenTemp(t))
	older := testRecord("older")
	require.NoError(t, conversationStore.Save(t.Context(), older))
	newer := testRecord("newer")
	newer.UpdatedAt = older.UpdatedAt.Add(time.Minute)
	require.NoError(t, conversationStore.Save(t.Context(), newer))
	source := &failingSource{Source: conversationStore, fail: "newer"}
	store := openEventLog(t)
	indexer := NewIndexer(store, source, WithRefreshBudget(5*time.Second))

	for range 2 {
		pending, err := indexer.Refresh(t.Context())
		require.NoError(t, err)
		assert.Equal(t, 1, pending, "the unreadable conversation stays pending")
		assert.Equal(t, [][]any{{"older"}}, query(t, store, `SELECT id FROM conversations`).Rows,
			"the newest conversation failing does not block older ones")
	}

	source.fail = ""
	pending, err := indexer.Refresh(t.Context())
	require.NoError(t, err)
	assert.Zero(t, pending)
	assert.Equal(t, [][]any{{"newer"}, {"older"}}, query(t, store, `SELECT id FROM conversations ORDER BY id`).Rows)
	assert.Empty(t, indexer.loadFailures)
}

func TestQueryAcceptsOnlyOneReadStatement(t *testing.T) {
	store := openEventLog(t)
	for _, sql := range []string{
		"SELECT 1",
		"  -- leading comment\n/* block */ select 1;",
		"SELECT ';' AS semicolon; -- trailing comment",
		"VALUES (1)",
		"WITH t(x) AS (SELECT 1) SELECT x FROM t",
		"SELECT name FROM pragma_table_info('events')",
	} {
		_, err := store.Query(t.Context(), convtypes.EventQueryRequest{SQL: sql})
		assert.NoError(t, err, sql)
	}
	for sql, message := range map[string]string{
		"ATTACH DATABASE '/tmp/other.db' AS other":   "only SELECT, WITH, or VALUES statements are allowed, not ATTACH",
		"/* hide */ attach '/tmp/other.db' as other": "not ATTACH",
		"PRAGMA query_only = 0":                      "not PRAGMA",
		"DELETE FROM events":                         "not DELETE",
		"SELECT 1; DROP TABLE events":                "only one statement is allowed",
		"SELECT 1; ATTACH '/tmp/x' AS x":             "only one statement is allowed",
		"WITH t(x) AS (SELECT 1) DELETE FROM events": "readonly",
		"WITH t(x) AS (SELECT 1) INSERT INTO events_fts(events_fts) VALUES ('delete-all')": "readonly",
		"SELECT load_extension('/tmp/evil.so')":                                            "not authorized",
		"SELECT * FROM user_access_tokens":                                                 "no such table: user_access_tokens",
		"   ":                                                                              "the query is empty",
	} {
		_, err := store.Query(t.Context(), convtypes.EventQueryRequest{SQL: sql})
		require.Error(t, err, sql)
		assert.ErrorIs(t, err, ErrInvalidQuery, sql)
		assert.Contains(t, err.Error(), message, sql)
	}
}

func TestEventLogHoldsOnlyItsOwnTables(t *testing.T) {
	store := openEventLog(t)
	tables := query(t, store, `
		SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'events_fts_%' AND name NOT LIKE 'sqlite_%'
		ORDER BY name`)
	assert.Equal(t, [][]any{{"conversations"}, {"events"}, {"events_fts"}, {"index_state"}}, tables.Rows)
}

func TestQueryCapsRowsCellsAndTime(t *testing.T) {
	store := openEventLog(t)
	counted, err := store.Query(t.Context(), convtypes.EventQueryRequest{
		SQL:     "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 50) SELECT x FROM c",
		MaxRows: 10,
	})
	require.NoError(t, err)
	assert.Len(t, counted.Rows, 10)
	assert.True(t, counted.Truncated)
	assert.Equal(t, []string{"x"}, counted.Columns)

	long, err := store.Query(t.Context(), convtypes.EventQueryRequest{
		SQL:          "SELECT printf('%.*c', 5000, 'x') AS long, 1e999 AS inf, NULL AS missing, 2.5 AS half",
		MaxCellChars: 100,
	})
	require.NoError(t, err)
	require.Len(t, long.Rows, 1)
	assert.Equal(t, strings.Repeat("x", 100)+"… [+4900 chars]", long.Rows[0][0])
	assert.Equal(t, "+Inf", long.Rows[0][1], "non-finite numbers stay JSON-encodable")
	assert.Nil(t, long.Rows[0][2])
	assert.Equal(t, 2.5, long.Rows[0][3])
	assert.Equal(t, 1, long.TruncatedCells)
	_, err = json.Marshal(long)
	require.NoError(t, err)

	for _, request := range []convtypes.EventQueryRequest{{SQL: "SELECT 1", MaxRows: 1001}, {SQL: "SELECT 1", MaxCellChars: -1}} {
		_, err := store.Query(t.Context(), request)
		assert.ErrorIs(t, err, ErrInvalidQuery)
	}

	store.queryTimeout = 50 * time.Millisecond
	start := time.Now()
	_, err = store.Query(t.Context(), convtypes.EventQueryRequest{
		SQL: "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT count(*) FROM c",
	})
	require.ErrorIs(t, err, ErrInvalidQuery)
	assert.Contains(t, err.Error(), "time limit")
	assert.Less(t, time.Since(start), 5*time.Second)

	// The first row arrives at once; counting the rest takes many seconds.
	start = time.Now()
	_, err = store.Query(t.Context(), convtypes.EventQueryRequest{
		SQL: "SELECT 1 UNION ALL SELECT count(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 100000000) SELECT x FROM c)",
	})
	require.ErrorIs(t, err, ErrInvalidQuery)
	assert.Contains(t, err.Error(), "time limit")
	assert.Less(t, time.Since(start), 5*time.Second, "the limit still applies after the first row")
	store.queryTimeout = QueryTimeout
	for range 8 {
		assert.Equal(t, [][]any{{int64(1)}}, query(t, store, "SELECT 1").Rows, "an interrupt never reaches a later query")
	}
}

func TestQuerySendsIntegersADoubleCannotHoldAsText(t *testing.T) {
	store := openEventLog(t)
	response := query(t, store, "SELECT 9007199254740991 AS safe, 9007199254740993 AS big, -9007199254740993 AS negative, CAST(1 << 60 AS REAL) AS real")
	assert.Equal(t, [][]any{{int64(9007199254740991), "9007199254740993", "-9007199254740993", float64(1 << 60)}}, response.Rows)

	// Clients decode numbers as doubles, as Go's any and JavaScript do.
	encoded, err := json.Marshal(response)
	require.NoError(t, err)
	var decoded convtypes.EventQueryResponse
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, [][]any{{float64(9007199254740991), "9007199254740993", "-9007199254740993", float64(1 << 60)}}, decoded.Rows,
		"every value survives the round trip, including a large REAL")
}

func TestQueryBoundsTheEncodedResult(t *testing.T) {
	store := openEventLog(t)
	// JSON encodes each '<' as \u003c, so a 100,000-character value takes
	// 600,000 bytes and only one such row fits.
	escaped, err := store.Query(t.Context(), convtypes.EventQueryRequest{
		SQL:          "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 20) SELECT printf('%.*c', 100000, '<') AS c FROM c",
		MaxCellChars: convtypes.MaxEventQueryCellChars,
	})
	require.NoError(t, err)
	assert.Len(t, escaped.Rows, 1)
	assert.True(t, escaped.Truncated)
	encoded, err := json.Marshal(escaped)
	require.NoError(t, err)
	assert.Less(t, len(encoded), 1<<20)

	_, err = store.Query(t.Context(), convtypes.EventQueryRequest{
		SQL:          "SELECT printf('%.*c', 100000, '<') AS a, printf('%.*c', 100000, '<') AS b",
		MaxCellChars: convtypes.MaxEventQueryCellChars,
	})
	require.ErrorIs(t, err, ErrInvalidQuery)
	assert.Contains(t, err.Error(), "the first row is larger than the 1008 KiB result limit")
}

func TestNewStoreRebuildsAnotherSchemaVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	database, err := db.Open(t.Context(), path)
	require.NoError(t, err)
	defer database.Close()
	store, err := NewStore(t.Context(), database)
	require.NoError(t, err)
	require.NoError(t, store.Replace(t.Context(), Document{Conversation: Conversation{ID: "old", Title: "Old"}}))
	_, err = database.Writer.ExecContext(t.Context(), `CREATE TABLE stray (x); PRAGMA user_version = 99`)
	require.NoError(t, err)

	store, err = NewStore(t.Context(), database)
	require.NoError(t, err)
	assert.Equal(t, [][]any{{int64(0), int64(0)}}, query(t, store, `SELECT (SELECT count(*) FROM conversations), (SELECT count(*) FROM sqlite_master WHERE name = 'stray')`).Rows)
	var version int
	require.NoError(t, database.Reader.GetContext(t.Context(), &version, `PRAGMA user_version`))
	assert.Equal(t, schemaVersion, version)
}
