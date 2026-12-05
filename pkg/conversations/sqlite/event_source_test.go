package sqlite

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jingkaihe/kodelet/pkg/types/tools"
)

func insertLegacyConversation(t *testing.T, store *Store, id string, toolResults string) {
	t.Helper()
	now := time.Now().UTC()
	_, err := store.db.Writer.Exec(`INSERT INTO conversations
		(id, cwd, raw_messages, provider, usage, metadata, created_at, updated_at, tool_results)
		VALUES (?, '/workspace', ?, 'openai', '{"inputTokens": 12}', '{"title": "Legacy"}', ?, ?, ?)`,
		id, []byte(`[]`), now, now, []byte(toolResults))
	require.NoError(t, err)
}

func TestLoadEventSourceSummarizesToolResults(t *testing.T) {
	store := testToolResultStore(t)
	timestamp := time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)
	legacy, err := json.Marshal(map[string]tools.StructuredToolResult{
		"old": {
			ToolName: "file_read", Success: true, Timestamp: timestamp,
			Metadata: tools.FileReadMetadata{FilePath: "/a.txt", Lines: []string{"payload"}},
		},
		"shadow": {ToolName: "bash", Error: "legacy"},
	})
	require.NoError(t, err)
	insertLegacyConversation(t, store, "legacy", string(legacy))
	shadow, err := json.Marshal(tools.StructuredToolResult{
		ToolName: "bash", Success: true, Timestamp: timestamp,
		Metadata: tools.BashMetadata{Command: "ls", Output: "payload"},
	})
	require.NoError(t, err)
	_, err = store.db.Writer.Exec(`INSERT INTO conversation_tool_results (conversation_id, tool_call_id, result)
		VALUES ('legacy', 'shadow', ?)`, string(shadow))
	require.NoError(t, err)
	_, err = store.db.Writer.Exec(`INSERT INTO runner_registrations (
			id, owner_id, host_instance_id, workspace_path, workspace_name, status, created_at, updated_at
		) VALUES ('runner-a', 'local', 'host-a', '/workspace', 'workspace', 'offline', ?, ?)`, timestamp, timestamp)
	require.NoError(t, err)
	require.NoError(t, store.BindConversationRunnerAffinity(t.Context(), "legacy", "runner-a", "default"))

	loaded, err := store.LoadEventSource(t.Context(), "legacy")
	require.NoError(t, err)
	assert.Equal(t, map[string]tools.StructuredToolResult{
		"old":    {ToolName: "file_read", Success: true, Timestamp: timestamp},
		"shadow": {ToolName: "bash", Success: true, Timestamp: timestamp},
	}, loaded.ToolResults, "only names, outcomes and times load, and a row wins over the legacy blob")
	assert.Equal(t, "/workspace", loaded.CWD)
	assert.Equal(t, "Legacy", loaded.Metadata["title"])
	assert.Equal(t, "runner-a", loaded.Metadata[conversations.RunnerIDMetadataKey])
	assert.Zero(t, loaded.Usage, "usage is not loaded")

	_, err = store.LoadEventSource(t.Context(), "unknown")
	assert.ErrorIs(t, err, conversations.ErrConversationNotFound)
}

func TestLoadToolResultsDecodesOnlyTheNamedResults(t *testing.T) {
	store := testToolResultStore(t)
	// The unnamed legacy result cannot be decoded, so loading succeeds only
	// if it is skipped.
	insertLegacyConversation(t, store, "legacy", `{
		"old": {"toolName": "file_read", "success": true},
		"shadow": {"toolName": "bash", "error": "legacy"},
		"broken": {"toolName": "bash", "metadataType": "bash", "metadata": "not an object"}
	}`)
	_, err := store.db.Writer.Exec(`INSERT INTO conversation_tool_results (conversation_id, tool_call_id, result)
		VALUES ('legacy', 'shadow', '{"toolName": "bash", "success": true}')`)
	require.NoError(t, err)

	results, err := store.LoadToolResults(t.Context(), "legacy", []string{"old", "shadow", "missing"})
	require.NoError(t, err)
	assert.Equal(t, map[string]tools.StructuredToolResult{
		"old":    {ToolName: "file_read", Success: true},
		"shadow": {ToolName: "bash", Success: true},
	}, results)

	_, err = store.LoadToolResults(t.Context(), "legacy", []string{"broken"})
	assert.ErrorContains(t, err, "failed to decode legacy tool result broken")

	results, err = store.LoadToolResults(t.Context(), "unknown", nil)
	require.NoError(t, err)
	assert.Empty(t, results, "no calls need no queries")
	_, err = store.LoadToolResults(t.Context(), "unknown", []string{"call"})
	assert.ErrorIs(t, err, conversations.ErrConversationNotFound)
}
