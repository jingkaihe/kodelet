package sqlite

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

func messageRowCounts(t *testing.T, store *Store, conversationID string) map[int]int {
	t.Helper()
	var rows []struct {
		Segment int `db:"segment"`
		Count   int `db:"count"`
	}
	require.NoError(t, store.db.Reader.Select(&rows, `SELECT segment, count(*) AS count
		FROM conversation_messages WHERE conversation_id = ? GROUP BY segment`, conversationID))
	counts := make(map[int]int, len(rows))
	for _, row := range rows {
		counts[row.Segment] = row.Count
	}
	return counts
}

func legacyMessages(t *testing.T, store *Store, conversationID string) (string, *string) {
	t.Helper()
	var row struct {
		Raw     string  `db:"raw"`
		History *string `db:"history"`
	}
	require.NoError(t, store.db.Reader.Get(&row, `SELECT CAST(raw_messages AS TEXT) AS raw,
		CAST(compaction_history AS TEXT) AS history FROM conversations WHERE id = ?`, conversationID))
	return row.Raw, row.History
}

func compactedRecord(id string) conversations.ConversationRecord {
	record := conversations.NewConversationRecord(id)
	record.Provider = "anthropic"
	record.RawMessages = json.RawMessage(`[{"role":"user","content":"summary"},{"role":"user","content":"brackets ] , \" and \\ escapes"},{"role":"assistant","content":[{"type":"text","text":"日本語"}]}]`)
	record.CompactionHistory = &conversations.CompactionHistory{
		ActiveDisplayStart: 1,
		Segments: []conversations.CompactedSegment{
			{RawMessages: json.RawMessage(`[{"role":"user","content":"first"},{"role":"assistant","content":"reply"}]`), Marker: llmtypes.CompactionMarker{ID: "one", Method: "api"}},
			{RawMessages: json.RawMessage(`[]`), Marker: llmtypes.CompactionMarker{ID: "two", Method: "summary", Summary: "s"}},
		},
	}
	return record
}

func TestMessagesRoundTripAsRows(t *testing.T) {
	store := testToolResultStore(t)
	record := compactedRecord("rows")
	require.NoError(t, store.Save(t.Context(), record))

	assert.Equal(t, map[int]int{0: 2, 2: 3}, messageRowCounts(t, store, record.ID))
	raw, history := legacyMessages(t, store, record.ID)
	assert.Equal(t, `[]`, raw, "the conversation row keeps no messages")
	require.NotNil(t, history)
	assert.NotContains(t, *history, "first", "the archive keeps only its markers")
	assert.Contains(t, *history, `"summary":"s"`)

	for _, load := range []func() (conversations.ConversationRecord, error){
		func() (conversations.ConversationRecord, error) { return store.Load(t.Context(), record.ID) },
		func() (conversations.ConversationRecord, error) {
			return store.LoadSearchSource(t.Context(), record.ID)
		},
	} {
		loaded, err := load()
		require.NoError(t, err)
		assert.Equal(t, string(record.RawMessages), string(loaded.RawMessages))
		assert.Equal(t, record.CompactionHistory, loaded.CompactionHistory)
	}
}

func TestLegacyMessagesMoveToRowsOnSave(t *testing.T) {
	store := testToolResultStore(t)
	original := compactedRecord("legacy")
	history, err := json.Marshal(original.CompactionHistory)
	require.NoError(t, err)
	now := time.Now().UTC()
	_, err = store.db.Writer.Exec(`INSERT INTO conversations
		(id, raw_messages, provider, usage, created_at, updated_at, compaction_history)
		VALUES ('legacy', ?, 'anthropic', '{}', ?, ?, ?)`, []byte(original.RawMessages), now, now, history)
	require.NoError(t, err)

	loaded, err := store.Load(t.Context(), "legacy")
	require.NoError(t, err)
	assert.Equal(t, string(original.RawMessages), string(loaded.RawMessages))
	assert.Equal(t, original.CompactionHistory, loaded.CompactionHistory)
	assert.Empty(t, messageRowCounts(t, store, "legacy"))

	require.NoError(t, store.Save(t.Context(), loaded))
	assert.Equal(t, map[int]int{0: 2, 2: 3}, messageRowCounts(t, store, "legacy"))
	reloaded, err := store.Load(t.Context(), "legacy")
	require.NoError(t, err)
	assert.Equal(t, string(original.RawMessages), string(reloaded.RawMessages))
	assert.Equal(t, original.CompactionHistory, reloaded.CompactionHistory)
}

func TestHistoryThatWouldNotReloadExactlyStaysInLegacyColumns(t *testing.T) {
	for _, odd := range []string{`{"not":"a transcript"}`, `null`, "[\n  {\"role\":\"user\"}\n]", `[{"role":"user"}, {}]`} {
		store := testToolResultStore(t)
		record := conversations.NewConversationRecord("odd")
		record.Provider = "anthropic"
		record.RawMessages = json.RawMessage(`[{"role":"user","content":"hi"}]`)
		require.NoError(t, store.Save(t.Context(), record))
		require.NotEmpty(t, messageRowCounts(t, store, record.ID))

		record.RawMessages = json.RawMessage(odd)
		require.NoError(t, store.Save(t.Context(), record))
		assert.Empty(t, messageRowCounts(t, store, record.ID), odd)
		raw, _ := legacyMessages(t, store, record.ID)
		assert.Equal(t, odd, raw)
		loaded, err := store.Load(t.Context(), record.ID)
		require.NoError(t, err)
		assert.Equal(t, odd, string(loaded.RawMessages))
	}

	// One such segment keeps the whole history in the legacy columns.
	store := testToolResultStore(t)
	record := compactedRecord("odd-archive")
	record.CompactionHistory.Segments[1].RawMessages = json.RawMessage(`[ ]`)
	require.NoError(t, store.Save(t.Context(), record))
	assert.Empty(t, messageRowCounts(t, store, record.ID))
	loaded, err := store.Load(t.Context(), record.ID)
	require.NoError(t, err)
	assert.Equal(t, string(record.RawMessages), string(loaded.RawMessages))
}

func TestCompactionMovesMessagesIntoTheArchive(t *testing.T) {
	store := testToolResultStore(t)
	record := conversations.NewConversationRecord("compacting")
	record.Provider = "anthropic"
	record.RawMessages = json.RawMessage(`[{"role":"user","content":"a"},{"role":"assistant","content":"b"},{"role":"user","content":"c"}]`)
	require.NoError(t, store.Save(t.Context(), record))
	assert.Equal(t, map[int]int{0: 3}, messageRowCounts(t, store, record.ID))

	history, err := record.CompactionHistory.Append(record.RawMessages, 1, llmtypes.CompactionMarker{ID: "one"})
	require.NoError(t, err)
	record.CompactionHistory = history
	record.RawMessages = json.RawMessage(`[{"role":"user","content":"summary"},{"role":"user","content":"d"}]`)
	require.NoError(t, store.Save(t.Context(), record))
	assert.Equal(t, map[int]int{0: 3, 1: 2}, messageRowCounts(t, store, record.ID))

	loaded, err := store.Load(t.Context(), record.ID)
	require.NoError(t, err)
	assert.Equal(t, string(record.RawMessages), string(loaded.RawMessages))
	assert.Equal(t, record.CompactionHistory, loaded.CompactionHistory)
}

func TestMessageRowsShrinkAndAreDeleted(t *testing.T) {
	store := testToolResultStore(t)
	record := conversations.NewConversationRecord("shrinking")
	record.Provider = "anthropic"
	record.RawMessages = json.RawMessage(`[{"role":"user","content":"a"},{"role":"assistant","content":"b"},{"role":"user","content":"c"}]`)
	require.NoError(t, store.Save(t.Context(), record))
	record.RawMessages = json.RawMessage(`[{"role":"user","content":"a"}]`)
	require.NoError(t, store.Save(t.Context(), record))
	assert.Equal(t, map[int]int{0: 1}, messageRowCounts(t, store, record.ID))
	loaded, err := store.Load(t.Context(), record.ID)
	require.NoError(t, err)
	assert.Equal(t, string(record.RawMessages), string(loaded.RawMessages))

	require.NoError(t, store.Delete(t.Context(), record.ID))
	assert.Empty(t, messageRowCounts(t, store, record.ID))
}

func TestUnchangedMessagesAreNotRewritten(t *testing.T) {
	store := testToolResultStore(t)
	record := compactedRecord("incremental")
	require.NoError(t, store.Save(t.Context(), record))
	// A rewrite of an unchanged row would replace these markers.
	_, err := store.db.Writer.Exec(`UPDATE conversation_messages SET item = '"untouched"'
		WHERE conversation_id = 'incremental' AND position = 0`)
	require.NoError(t, err)

	// The edited item repeats position 0, so it must be compared with its own row.
	record.RawMessages = json.RawMessage(`[{"role":"user","content":"summary"},{"role":"user","content":"summary"},{"role":"assistant","content":"x"},{"role":"user","content":"new"}]`)
	require.NoError(t, store.Save(t.Context(), record))
	var items []string
	require.NoError(t, store.db.Reader.Select(&items, `SELECT item FROM conversation_messages
		WHERE conversation_id = 'incremental' ORDER BY segment, position`))
	assert.Equal(t, []string{
		`"untouched"`, `{"role":"assistant","content":"reply"}`,
		`"untouched"`, `{"role":"user","content":"summary"}`, `{"role":"assistant","content":"x"}`, `{"role":"user","content":"new"}`,
	}, items)

	// Dropping the archive removes its segments.
	record.CompactionHistory = nil
	require.NoError(t, store.Save(t.Context(), record))
	assert.Equal(t, map[int]int{0: 4}, messageRowCounts(t, store, record.ID))
	loaded, err := store.Load(t.Context(), record.ID)
	require.NoError(t, err)
	assert.Equal(t, string(record.RawMessages), string(loaded.RawMessages))
	assert.Nil(t, loaded.CompactionHistory)
}
