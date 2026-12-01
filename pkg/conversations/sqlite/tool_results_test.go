package sqlite

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jingkaihe/kodelet/pkg/types/tools"
)

func testToolResultStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(dbtest.Open(t, filepath.Join(t.TempDir(), "storage.db")))
}

func storedToolResults(t *testing.T, store *Store, conversationID string) map[string]string {
	t.Helper()
	var rows []struct {
		ToolCallID string `db:"tool_call_id"`
		Result     string `db:"result"`
	}
	require.NoError(t, store.db.Reader.Select(&rows,
		`SELECT tool_call_id, result FROM conversation_tool_results WHERE conversation_id = ?`, conversationID))
	stored := make(map[string]string, len(rows))
	for _, row := range rows {
		stored[row.ToolCallID] = row.Result
	}
	return stored
}

func legacyToolResults(t *testing.T, store *Store, conversationID string) *string {
	t.Helper()
	var legacy *string
	require.NoError(t, store.db.Reader.Get(&legacy, `SELECT tool_results FROM conversations WHERE id = ?`, conversationID))
	return legacy
}

func TestToolResultsRoundTripAsRows(t *testing.T) {
	store := testToolResultStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	_, err := store.db.Writer.Exec(`INSERT INTO image_artifacts
		(id, short_code, filename, mime_type, width, height, size, created_at)
		VALUES ('art_1', 'code_1', 'image.png', 'image/png', 1, 1, 1, ?)`, now)
	require.NoError(t, err)
	record := conversations.NewConversationRecord("rows")
	record.Provider = "anthropic"
	record.ToolResults["read"] = tools.StructuredToolResult{
		ToolName:  "file_read",
		Success:   true,
		Timestamp: now,
		Metadata:  tools.FileReadMetadata{FilePath: "/test/file.txt", Offset: 1, Lines: []string{"a", "b"}, Language: "text"},
	}
	record.ToolResults["image"] = tools.StructuredToolResult{
		ToolName:    "image",
		Success:     true,
		Timestamp:   now,
		Attachments: []tools.ToolAttachment{{Type: "image", ArtifactID: "art_1", ViewURL: "https://old.example/i/1"}},
	}
	require.NoError(t, store.Save(t.Context(), record))

	stored := storedToolResults(t, store, record.ID)
	assert.Len(t, stored, 2)
	assert.NotContains(t, stored["image"], "old.example", "view URLs are not stored")
	assert.Nil(t, legacyToolResults(t, store, record.ID), "saves do not write the legacy blob")
	assert.Equal(t, "https://old.example/i/1", record.ToolResults["image"].Attachments[0].ViewURL, "the live record is not mutated")

	loaded, err := store.Load(t.Context(), record.ID)
	require.NoError(t, err)
	require.Len(t, loaded.ToolResults, 2)
	assert.Equal(t, record.ToolResults["read"].Metadata, loaded.ToolResults["read"].Metadata)
	assert.True(t, loaded.ToolResults["read"].Timestamp.Equal(now))
	assert.Equal(t, "art_1", loaded.ToolResults["image"].Attachments[0].ArtifactID)
	assert.Empty(t, loaded.ToolResults["image"].Attachments[0].ViewURL)
}

func TestToolResultsSaveRemovesDroppedResults(t *testing.T) {
	store := testToolResultStore(t)
	record := conversations.NewConversationRecord("dropped")
	record.Provider = "openai"
	record.ToolResults["keep"] = tools.StructuredToolResult{ToolName: "bash", Success: true}
	record.ToolResults["drop"] = tools.StructuredToolResult{ToolName: "bash", Success: true}
	require.NoError(t, store.Save(t.Context(), record))

	delete(record.ToolResults, "drop")
	record.ToolResults["keep"] = tools.StructuredToolResult{ToolName: "bash", Success: false, Error: "changed"}
	require.NoError(t, store.Save(t.Context(), record))

	loaded, err := store.Load(t.Context(), record.ID)
	require.NoError(t, err)
	assert.Equal(t, map[string]tools.StructuredToolResult{
		"keep": {ToolName: "bash", Success: false, Error: "changed"},
	}, loaded.ToolResults)
}

func TestLegacyToolResultsMoveToRowsOnSave(t *testing.T) {
	store := testToolResultStore(t)
	legacy, err := json.Marshal(map[string]tools.StructuredToolResult{
		"old":    {ToolName: "bash", Success: true},
		"shadow": {ToolName: "bash", Error: "legacy"},
	})
	require.NoError(t, err)
	now := time.Now().UTC()
	_, err = store.db.Writer.Exec(`INSERT INTO conversations
		(id, raw_messages, provider, usage, created_at, updated_at, tool_results)
		VALUES ('legacy', ?, 'openai', '{}', ?, ?, ?)`, []byte(`[]`), now, now, legacy)
	require.NoError(t, err)
	// A row wins over the legacy blob for the same tool call.
	_, err = store.db.Writer.Exec(`INSERT INTO conversation_tool_results (conversation_id, tool_call_id, result)
		VALUES ('legacy', 'shadow', '{"toolName":"bash","success":true}')`)
	require.NoError(t, err)

	loaded, err := store.Load(t.Context(), "legacy")
	require.NoError(t, err)
	want := map[string]tools.StructuredToolResult{
		"old":    {ToolName: "bash", Success: true},
		"shadow": {ToolName: "bash", Success: true},
	}
	assert.Equal(t, want, loaded.ToolResults)

	require.NoError(t, store.Save(t.Context(), loaded))
	assert.Nil(t, legacyToolResults(t, store, "legacy"), "a save clears the legacy blob")
	assert.Len(t, storedToolResults(t, store, "legacy"), 2)
	reloaded, err := store.Load(t.Context(), "legacy")
	require.NoError(t, err)
	assert.Equal(t, want, reloaded.ToolResults)
}

func TestToolResultsDeletedWithConversation(t *testing.T) {
	store := testToolResultStore(t)
	record := conversations.NewConversationRecord("deleted")
	record.Provider = "openai"
	record.ToolResults["call"] = tools.StructuredToolResult{ToolName: "bash", Success: true}
	require.NoError(t, store.Save(t.Context(), record))
	require.NotEmpty(t, storedToolResults(t, store, record.ID))

	require.NoError(t, store.Delete(t.Context(), record.ID))
	assert.Empty(t, storedToolResults(t, store, record.ID))
}

func TestLoadReturnsEmptyToolResultsWithoutRows(t *testing.T) {
	store := testToolResultStore(t)
	record := conversations.NewConversationRecord("empty")
	record.Provider = "openai"
	require.NoError(t, store.Save(t.Context(), record))

	loaded, err := store.Load(t.Context(), record.ID)
	require.NoError(t, err)
	require.NotNil(t, loaded.ToolResults)
	assert.Empty(t, loaded.ToolResults)
}

func TestIncrementalSaveWritesOnlyChangedResults(t *testing.T) {
	store := testToolResultStore(t)
	record := conversations.NewConversationRecord("incremental")
	record.Provider = "openai"
	for _, id := range []string{"same", "changed", "dropped"} {
		record.ToolResults[id] = tools.StructuredToolResult{ToolName: "bash", Success: true}
	}
	require.NoError(t, store.Save(t.Context(), record))
	// A rewrite of "same" would replace this marker.
	_, err := store.db.Writer.Exec(`UPDATE conversation_tool_results SET result = '{"toolName":"untouched"}' WHERE tool_call_id = 'same'`)
	require.NoError(t, err)

	record.ToolResults["changed"] = tools.StructuredToolResult{ToolName: "bash", Error: "changed"}
	record.ToolResults["new"] = tools.StructuredToolResult{ToolName: "bash", Success: true}
	delete(record.ToolResults, "dropped")
	record.ChangedToolResults = map[string]struct{}{"changed": {}}
	require.NoError(t, store.Save(t.Context(), record))
	loaded, err := store.Load(t.Context(), record.ID)
	require.NoError(t, err)
	assert.Equal(t, map[string]tools.StructuredToolResult{
		"same":    {ToolName: "untouched"},
		"changed": {ToolName: "bash", Error: "changed"},
		"new":     {ToolName: "bash", Success: true},
	}, loaded.ToolResults)

	record.ChangedToolResults = nil
	require.NoError(t, store.Save(t.Context(), record))
	loaded, err = store.Load(t.Context(), record.ID)
	require.NoError(t, err)
	assert.Equal(t, "bash", loaded.ToolResults["same"].ToolName, "a full save rewrites every result")
}

func TestLoadToolResult(t *testing.T) {
	store := testToolResultStore(t)
	record := conversations.NewConversationRecord("rows")
	record.Provider = "openai"
	record.ToolResults["call"] = tools.StructuredToolResult{ToolName: "bash", Success: true}
	require.NoError(t, store.Save(t.Context(), record))
	legacy, err := json.Marshal(map[string]tools.StructuredToolResult{"old": {ToolName: "file_read"}})
	require.NoError(t, err)
	now := time.Now().UTC()
	_, err = store.db.Writer.Exec(`INSERT INTO conversations
		(id, raw_messages, provider, usage, created_at, updated_at, tool_results)
		VALUES ('legacy', ?, 'openai', '{}', ?, ?, ?)`, []byte(`[]`), now, now, legacy)
	require.NoError(t, err)

	for _, test := range []struct {
		conversationID, toolCallID, toolName string
		found                                bool
	}{
		{"rows", "call", "bash", true},
		{"rows", "missing", "", false},
		{"legacy", "old", "file_read", true},
		{"legacy", "missing", "", false},
	} {
		result, found, err := store.LoadToolResult(t.Context(), test.conversationID, test.toolCallID)
		require.NoError(t, err)
		assert.Equal(t, test.found, found, test.toolCallID)
		assert.Equal(t, test.toolName, result.ToolName)
	}
	_, _, err = store.LoadToolResult(t.Context(), "unknown", "call")
	assert.ErrorIs(t, err, conversations.ErrConversationNotFound)
}
