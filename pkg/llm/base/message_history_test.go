package base_test

import (
	"context"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/llm"
	"github.com/jingkaihe/kodelet/pkg/llm/internal/llmtest"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type persistedThread interface {
	llmtypes.Thread
	llmtypes.PendingUserMessageSaver
	SetStructuredToolResult(string, tooltypes.StructuredToolResult)
	GetStructuredToolResults() map[string]tooltypes.StructuredToolResult
	SnapshotConversationFork(context.Context) (convtypes.ConversationRecord, error)
	SwapContext(context.Context, string) error
}

// Exercise the same storage contract through the actual provider adapters. No
// model request is needed for admission, compaction, fork or resume.
func TestProviderPersistence(t *testing.T) {
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("KODELET_OPENAI_API_MODE", "")
	t.Setenv("OPENAI_API_BASE", "")
	t.Setenv("OPENAI_API_KEY", "test-key")
	t.Setenv("GEMINI_API_KEY", "test-key")
	for name, config := range map[string]llmtypes.Config{
		"anthropic": {Provider: "anthropic", AnthropicAPIAccess: llmtypes.AnthropicAPIAccessAPIKey},
		"gemini":    {Provider: "google", Google: &llmtypes.GoogleConfig{Platform: "gemini"}},
		"chat": {
			Provider: "openai",
			Model:    "gpt-4.1",
			OpenAI:   &llmtypes.OpenAIConfig{APIMode: llmtypes.OpenAIAPIModeChatCompletions},
		},
		"responses": {
			Provider: "openai",
			Model:    "gpt-4.1",
			OpenAI:   &llmtypes.OpenAIConfig{APIMode: llmtypes.OpenAIAPIModeResponses},
		},
	} {
		newThread := func(t *testing.T, store *llmtest.Store) persistedThread {
			t.Helper()
			thread, err := llm.NewThread(config, llm.WithStorage(llm.Storage{Conversations: store}))
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, llm.CloseThread(thread)) })
			thread.SetConversationID("test")
			require.NoError(t, thread.EnablePersistence(t.Context(), true))
			return thread.(persistedThread)
		}

		t.Run(name+"/changed tool results survive failed checkpoints", func(t *testing.T) {
			store := &llmtest.Store{}
			original := newThread(t, store)
			original.AddUserMessage(t.Context(), "first request")
			stored := tooltypes.StructuredToolResult{
				ToolName: "file_read",
				Metadata: &tooltypes.FileReadMetadata{FilePath: "test.go"},
			}
			original.SetStructuredToolResult("stored", stored)
			require.NoError(t, original.SaveConversation(t.Context()))
			require.Len(t, store.SavedRecords, 1)
			first := store.SavedRecords[0]
			assert.False(t, first.CreatedAt.IsZero())
			assert.False(t, first.UpdatedAt.Before(first.CreatedAt))
			if name == "gemini" {
				assert.Equal(t, first.CreatedAt, first.UpdatedAt)
			}

			resumed := newThread(t, store)
			assert.Equal(t, stored, resumed.GetStructuredToolResults()["stored"])
			resumed.SetStructuredToolResult("new", tooltypes.StructuredToolResult{ToolName: "bash"})
			store.SaveErr = errors.New("disk full")
			require.ErrorIs(t, resumed.SaveConversation(t.Context()), store.SaveErr)
			store.SaveErr = nil
			require.NoError(t, resumed.SaveConversation(t.Context()))
			require.NoError(t, resumed.SaveConversation(t.Context()))

			require.Len(t, store.SavedRecords, 4)
			failed, retry, next := store.SavedRecords[1], store.SavedRecords[2], store.SavedRecords[3]
			assert.Equal(t, map[string]struct{}{"new": {}}, failed.ChangedToolResults)
			assert.Equal(t, failed.ChangedToolResults, retry.ChangedToolResults)
			assert.Equal(t, map[string]struct{}{}, next.ChangedToolResults)
			assert.Len(t, next.ToolResults, 2)

			store.SaveErr = errors.New("disk full")
			require.ErrorIs(t, resumed.SavePendingUserMessage(t.Context(), "pending"), store.SaveErr)
			store.SaveErr = nil
			require.NoError(t, resumed.SaveConversation(t.Context()))
			require.Len(t, store.SavedRecords, 6)
			assert.Contains(t, string(store.SavedRecords[4].RawMessages), "pending")
			assert.NotContains(t, string(store.SavedRecords[5].RawMessages), "pending")
			want := map[string]struct{}{}
			if name == "responses" {
				// Responses restores the entire snapshot, marking all results changed.
				want = map[string]struct{}{"stored": {}, "new": {}}
			}
			assert.Equal(t, want, store.SavedRecords[5].ChangedToolResults)
		})

		t.Run(name+"/names survive compaction and external renames", func(t *testing.T) {
			store := &llmtest.Store{}
			thread := newThread(t, store)
			thread.AddUserMessage(t.Context(), "first request")
			save := func(want string) {
				t.Helper()
				require.NoError(t, thread.SaveConversation(t.Context()))
				assert.Equal(t, want, store.SavedRecords[len(store.SavedRecords)-1].Summary)
			}
			save("first request")
			assert.Equal(t, "first request", conversations.AutomaticConversationName(store.SavedRecords[0].Metadata))
			require.NoError(t, thread.SwapContext(t.Context(), "compacted history"))
			save("first request")

			store.LoadedRecord = &convtypes.ConversationRecord{Metadata: conversations.SetConversationName(nil, "external")}
			fork, err := thread.SnapshotConversationFork(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "external", fork.Summary)
			assert.Empty(t, conversations.ExplicitConversationName(thread.GetMetadata()), "fork must not rename its parent")
			save("external")
			assert.Equal(t, "external", conversations.ExplicitConversationName(thread.GetMetadata()))

			renamed, err := conversations.RenameThread(t.Context(), thread, "active")
			require.NoError(t, err)
			assert.Equal(t, "active", renamed)
			require.Len(t, store.SavedRecords, 4)
			assert.Equal(t, "active", store.SavedRecords[3].Summary)
			store.LoadedRecord.Metadata = conversations.SetConversationName(nil, "newer external")
			save("newer external")
		})
	}
}
