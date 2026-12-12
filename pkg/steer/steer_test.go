package steer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewStoreUsesMigratedSchema(t *testing.T) {
	store, _ := newTestStore(t)

	var tableCount int
	err := store.db.Writer.Get(&tableCount, `
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'table' AND name = 'steering_messages'
	`)
	require.NoError(t, err)
	assert.Equal(t, 1, tableCount)

	var indexCount int
	err = store.db.Writer.Get(&indexCount, `
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'index' AND name = 'idx_steering_messages_conversation_id'
	`)
	require.NoError(t, err)
	assert.Equal(t, 1, indexCount)
}

func TestWatchPendingIsScopedAndDoesNotConsume(t *testing.T) {
	ctx := t.Context()
	store, _ := newTestStore(t)
	watch := func(id string) <-chan struct{} {
		t.Helper()
		ready, stop, err := store.WatchPending(ctx, id)
		require.NoError(t, err)
		t.Cleanup(stop)
		return ready
	}
	ready := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	first, second, other := watch("one"), watch("one"), watch("other")
	stopped, stop, err := store.WatchPending(ctx, "one")
	require.NoError(t, err)
	stop()
	_, err = store.Enqueue(ctx, "one", "new message", nil)
	require.NoError(t, err)
	assert.True(t, ready(first))
	assert.True(t, ready(second))
	assert.False(t, ready(other))
	assert.False(t, ready(stopped))
	assert.True(t, ready(watch("one")), "steering already queued")
	pending, err := store.Consume(ctx, "one")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.False(t, ready(watch("one")), "no stale wake on the next batch")
}

func TestEnqueuePeekAndConsume(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	conversationID := "test-conversation-123"

	alreadyPending, err := store.Enqueue(ctx, conversationID, "First message", nil)
	require.NoError(t, err)
	assert.False(t, alreadyPending)

	alreadyPending, err = store.Enqueue(ctx, conversationID, "Second message", nil)
	require.NoError(t, err)
	assert.True(t, alreadyPending)
	_, err = store.db.Writer.ExecContext(ctx, "UPDATE steering_messages SET source_id=? WHERE conversation_id=? AND content=?",
		"voice-source", conversationID, "Second message")
	require.NoError(t, err)

	pending, err := store.Peek(ctx, conversationID)
	require.NoError(t, err)
	require.Len(t, pending, 2)
	assert.Equal(t, "user", pending[0].Role)
	assert.Equal(t, "First message", pending[0].Content)
	assert.Equal(t, "Second message", pending[1].Content)
	assert.Empty(t, pending[0].SourceID)
	assert.Equal(t, "voice-source", pending[1].SourceID)
	assert.Empty(t, pending[0].Images)
	assert.WithinDuration(t, time.Now(), pending[0].Timestamp, 5*time.Second)

	consumed, err := store.Consume(ctx, conversationID)
	require.NoError(t, err)
	require.Len(t, consumed, 2)
	assert.Equal(t, "First message", consumed[0].Content)
	assert.Equal(t, "Second message", consumed[1].Content)
	assert.Equal(t, "voice-source", consumed[1].SourceID)

	hasPending, err := store.HasPending(ctx, conversationID)
	require.NoError(t, err)
	assert.False(t, hasPending)
}

func TestLegacyRunScopedGuidanceDoesNotReachOrdinaryTurns(t *testing.T) {
	store, _ := newTestStore(t)
	_, err := store.db.Writer.ExecContext(t.Context(), `INSERT INTO steering_messages
		(conversation_id, content, images_json, created_at, run_id) VALUES (?, ?, '[]', ?, ?)`,
		"conversation", "old scoped guidance", time.Now().UTC(), "old-run")
	require.NoError(t, err)

	pending, err := store.Peek(t.Context(), "conversation")
	require.NoError(t, err)
	assert.Empty(t, pending)
	hasPending, err := store.HasPending(t.Context(), "conversation")
	require.NoError(t, err)
	assert.False(t, hasPending)
	alreadyPending, err := store.Enqueue(t.Context(), "conversation", "ordinary guidance", nil)
	require.NoError(t, err)
	assert.False(t, alreadyPending)
	consumed, err := store.Consume(t.Context(), "conversation")
	require.NoError(t, err)
	require.Len(t, consumed, 1)
	assert.Equal(t, "ordinary guidance", consumed[0].Content)
	var remaining int
	require.NoError(t, store.db.Writer.Get(&remaining, `SELECT COUNT(*) FROM steering_messages WHERE run_id='old-run'`))
	assert.Equal(t, 1, remaining, "historical data is preserved without replay")
}

func TestEnqueuePersistsNormalizedImages(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	images := []string{"/tmp/screenshot.png", "https://example.com/mockup.jpg", "data:image/png;base64,aGVsbG8="}

	_, err := store.Enqueue(ctx, "test-conversation-images", "Use these images", images)
	require.NoError(t, err)

	images[0] = "/tmp/changed.png"
	pending, err := store.Peek(ctx, "test-conversation-images")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, []string{"/tmp/screenshot.png", "https://example.com/mockup.jpg", "data:image/png;base64,aGVsbG8="}, pending[0].Images)
}

func TestEnqueueNormalizesRelativeImagePaths(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	workingDir := t.TempDir()
	originalWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(workingDir))
	defer func() {
		require.NoError(t, os.Chdir(originalWD))
	}()

	_, err = store.Enqueue(ctx, "test-conversation-relative-images", "Use this image", []string{"./screenshot.png"})
	require.NoError(t, err)

	pending, err := store.Peek(ctx, "test-conversation-relative-images")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, []string{filepath.Join(workingDir, "screenshot.png")}, pending[0].Images)
}

func TestNormalizeImageInputsPreservesRemoteAndDataURLs(t *testing.T) {
	normalized, err := normalizeImageInputs([]string{
		" https://example.com/mockup.jpg ",
		"data:image/png;base64,aGVsbG8=",
		"",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"https://example.com/mockup.jpg",
		"data:image/png;base64,aGVsbG8=",
	}, normalized)
}

func TestQueueSeparatesConversations(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)

	_, err := store.Enqueue(ctx, "conversation-a", "Message A", nil)
	require.NoError(t, err)
	_, err = store.Enqueue(ctx, "conversation-b", "Message B", nil)
	require.NoError(t, err)

	consumed, err := store.Consume(ctx, "conversation-a")
	require.NoError(t, err)
	require.Len(t, consumed, 1)
	assert.Equal(t, "Message A", consumed[0].Content)

	pending, err := store.Peek(ctx, "conversation-b")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, "Message B", pending[0].Content)
}

func TestEmptyQueue(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)

	pending, err := store.Peek(ctx, "missing-conversation")
	require.NoError(t, err)
	assert.Empty(t, pending)

	consumed, err := store.Consume(ctx, "missing-conversation")
	require.NoError(t, err)
	assert.Empty(t, consumed)

	hasPending, err := store.HasPending(ctx, "missing-conversation")
	require.NoError(t, err)
	assert.False(t, hasPending)
}

func TestConcurrentEnqueueDoesNotLoseMessages(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	const goroutines = 10
	const messagesPerGoroutine = 5

	var wg sync.WaitGroup
	errCh := make(chan error, goroutines*messagesPerGoroutine)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < messagesPerGoroutine; j++ {
				_, err := store.Enqueue(ctx, "test-concurrent", fmt.Sprintf("Message %d-%d", id, j), nil)
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}

	pending, err := store.Peek(ctx, "test-concurrent")
	require.NoError(t, err)
	assert.Len(t, pending, goroutines*messagesPerGoroutine)
}

func TestCompetingConsumersDoNotDuplicateMessages(t *testing.T) {
	ctx := context.Background()
	firstStore, dbPath := newTestStore(t)
	// A second handle stands in for another process.
	secondStore := NewStore(dbtest.Open(t, dbPath))

	for i := 0; i < 5; i++ {
		_, err := firstStore.Enqueue(ctx, "test-consumers", fmt.Sprintf("Message %d", i), nil)
		require.NoError(t, err)
	}

	type consumeResult struct {
		messages []Message
		err      error
	}
	resultCh := make(chan consumeResult, 2)
	for _, store := range []*Store{firstStore, secondStore} {
		go func(store *Store) {
			messages, err := store.Consume(ctx, "test-consumers")
			resultCh <- consumeResult{messages: messages, err: err}
		}(store)
	}

	seen := make(map[string]struct{})
	for i := 0; i < 2; i++ {
		result := <-resultCh
		require.NoError(t, result.err)
		for _, message := range result.messages {
			_, duplicate := seen[message.Content]
			assert.False(t, duplicate)
			seen[message.Content] = struct{}{}
		}
	}
	assert.Len(t, seen, 5)
}

func TestConsumeFailureReturnsNoMessages(t *testing.T) {
	ctx := context.Background()
	store, dbPath := newTestStore(t)
	_, err := store.Enqueue(ctx, "test-failure", "Keep me queued", nil)
	require.NoError(t, err)
	require.NoError(t, store.db.Close())

	messages, err := store.Consume(ctx, "test-failure")
	require.Error(t, err)
	assert.Empty(t, messages)

	reopened := NewStore(dbtest.Open(t, dbPath))
	pending, err := reopened.Peek(ctx, "test-failure")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, "Keep me queued", pending[0].Content)
}

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	return NewStore(dbtest.Open(t, dbPath)), dbPath
}
