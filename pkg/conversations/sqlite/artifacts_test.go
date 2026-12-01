package sqlite

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/artifacts"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArtifactConversationLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	database := dbtest.Open(t, dbPath)
	store := NewStore(database)
	images, err := artifacts.Open(t.Context(), database)
	require.NoError(t, err)
	var imageData bytes.Buffer
	require.NoError(t, png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 2, 3))))
	parent := convtypes.NewConversationRecord("parent")
	parent.Provider = "openai"
	attachment, err := images.Put(t.Context(), parent.ID, "generate",
		tooltypes.ToolAttachment{Type: "image", Filename: "generated.png"},
		bytes.NewReader(imageData.Bytes()),
	)
	require.NoError(t, err)
	attachment.ViewURL = "https://old.example/i/" + attachment.ShortCode

	uncheckpointed := func() int {
		var count int
		require.NoError(t, store.db.Reader.Get(&count, `SELECT COUNT(*) FROM conversation_artifacts r
			LEFT JOIN conversations c ON c.id = r.conversation_id
			WHERE c.id IS NULL OR r.checkpointed_at IS NOT c.updated_at`))
		return count
	}

	// A checkpoint without the completed result must retain the uploaded reference.
	require.NoError(t, store.Save(t.Context(), parent))
	_, path, err := images.Get(t.Context(), parent.ID, attachment.ArtifactID)
	require.NoError(t, err)
	assert.Equal(t, 1, uncheckpointed(), "an upload missing from the checkpoint stays unverified")
	parent.ToolResults["generate"] = tooltypes.StructuredToolResult{
		ToolName:    "generate",
		Success:     true,
		Attachments: []tooltypes.ToolAttachment{attachment},
	}
	parent.CompactionHistory, err = parent.CompactionHistory.Append(
		json.RawMessage(`[{"type":"function_call","call_id":"generate","name":"generate"}]`),
		1,
		llmtypes.CompactionMarker{ID: "compact", Method: "api"},
	)
	require.NoError(t, err)
	parent.RawMessages = json.RawMessage(`[{"type":"compaction","encrypted_content":"opaque"}]`)
	require.NoError(t, store.Save(t.Context(), parent))
	assert.Zero(t, uncheckpointed(), "saves mark the references they contain")
	// Cleanup must still find attachments belonging to archived calls.
	_, err = store.db.Writer.Exec(`UPDATE image_artifacts SET created_at = ?`, time.Now().Add(-48*time.Hour))
	require.NoError(t, err)
	reopened, err := artifacts.Open(t.Context(), database)
	require.NoError(t, err)
	require.NoError(t, reopened.Sweep(t.Context()))
	_, _, err = reopened.Get(t.Context(), parent.ID, attachment.ArtifactID)
	require.NoError(t, err)
	loaded, err := store.Load(t.Context(), parent.ID)
	require.NoError(t, err)
	assert.Empty(t, loaded.ToolResults["generate"].Attachments[0].ViewURL)
	assert.Equal(t, attachment.ShortCode, loaded.ToolResults["generate"].Attachments[0].ShortCode)
	assert.Equal(t, attachment.ViewURL, parent.ToolResults["generate"].Attachments[0].ViewURL)

	storedFork := convtypes.ForkConversationRecord(loaded)
	require.NoError(t, store.SaveConversationFork(t.Context(), parent.ID, storedFork))
	liveFork := convtypes.ForkConversationRecord(parent)
	require.NoError(t, store.Save(t.Context(), liveFork))
	// Both persisted and live forks must retain their shared image after cleanup.
	require.NoError(t, images.Sweep(t.Context()))
	for _, child := range []string{storedFork.ID, liveFork.ID} {
		_, childPath, err := images.Get(t.Context(), child, attachment.ArtifactID)
		require.NoError(t, err)
		assert.Equal(t, path, childPath)
	}
	var count int
	require.NoError(t, store.db.Writer.Get(&count, `SELECT COUNT(*) FROM image_artifacts`))
	assert.Equal(t, 1, count)

	// The original short link and file survive deletion of their source conversation.
	require.NoError(t, store.Delete(t.Context(), parent.ID))
	_, _, err = images.Get(t.Context(), parent.ID, attachment.ArtifactID)
	assert.ErrorIs(t, err, artifacts.ErrNotFound)
	_, _, err = images.GetByShortCode(t.Context(), attachment.ShortCode)
	require.NoError(t, err)
	assert.FileExists(t, path)
	require.NoError(t, store.Delete(t.Context(), storedFork.ID))
	assert.FileExists(t, path)
	require.NoError(t, store.Delete(t.Context(), liveFork.ID))
	assert.NoFileExists(t, path)
	_, _, err = images.GetByShortCode(t.Context(), attachment.ShortCode)
	assert.ErrorIs(t, err, artifacts.ErrNotFound)
	require.NoError(t, store.db.Writer.Get(&count, `SELECT COUNT(*) FROM image_artifacts`))
	assert.Zero(t, count)
	require.NoError(t, store.db.Writer.Get(&count, `SELECT COUNT(*) FROM conversation_artifacts`))
	assert.Zero(t, count)
}

func TestArtifactReferencesRollbackWithConversation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	database := dbtest.Open(t, dbPath)
	store := NewStore(database)
	images, err := artifacts.Open(t.Context(), database)
	require.NoError(t, err)
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	attachment, err := images.Put(t.Context(), "parent", "call", tooltypes.ToolAttachment{Type: "image"}, &encoded)
	require.NoError(t, err)
	_, path, err := images.Get(t.Context(), "parent", attachment.ArtifactID)
	require.NoError(t, err)
	parent := convtypes.NewConversationRecord("parent")
	parent.Provider = "openai"
	parent.ToolResults["call"] = tooltypes.StructuredToolResult{
		Success:     true,
		Attachments: []tooltypes.ToolAttachment{attachment},
	}
	require.NoError(t, store.Save(t.Context(), parent))

	_, err = store.db.Writer.Exec(
		`CREATE TRIGGER prevent_conversation_delete BEFORE DELETE ON conversations BEGIN SELECT RAISE(ABORT, 'forced failure'); END`,
	)
	require.NoError(t, err)
	require.ErrorContains(t, store.Delete(t.Context(), "parent"), "forced failure")
	assert.FileExists(t, path)
	_, _, err = images.GetByShortCode(t.Context(), attachment.ShortCode)
	require.NoError(t, err)

	child := convtypes.ForkConversationRecord(parent)
	child.ToolResults["missing"] = tooltypes.StructuredToolResult{
		Attachments: []tooltypes.ToolAttachment{
			{Type: "image", ArtifactID: "missing"},
		},
	}
	require.Error(t, store.Save(t.Context(), child))
	_, err = store.Load(t.Context(), child.ID)
	assert.ErrorIs(t, err, convtypes.ErrConversationNotFound)
	_, _, err = images.Get(t.Context(), child.ID, attachment.ArtifactID)
	assert.ErrorIs(t, err, artifacts.ErrNotFound)

	_, err = store.db.Writer.Exec(`DROP TRIGGER prevent_conversation_delete`)
	require.NoError(t, err)
	require.NoError(t, store.Delete(t.Context(), "parent"))
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err))

	// Removing an upload before any conversation checkpoint also releases its file.
	encoded.Reset()
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	pending, err := images.Put(t.Context(), "never-saved", "call", tooltypes.ToolAttachment{Type: "image"}, &encoded)
	require.NoError(t, err)
	_, path, err = images.Get(t.Context(), "never-saved", pending.ArtifactID)
	require.NoError(t, err)
	require.NoError(t, store.Delete(t.Context(), "never-saved"))
	assert.NoFileExists(t, path)
}
