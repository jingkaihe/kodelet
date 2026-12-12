package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/db/migrations"
	"github.com/jingkaihe/kodelet/pkg/llm"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPendingUserCheckpointPreservesLiveContextAcrossProviders(t *testing.T) {
	for _, provider := range []string{"anthropic", "chat_completions", "responses"} {
		t.Run(provider, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("KODELET_BASE_PATH", t.TempDir())
			t.Setenv("ANTHROPIC_API_KEY", "checkpoint-test")
			t.Setenv("OPENAI_API_KEY", "checkpoint-test")
			require.NoError(t, db.RunMigrations(t.Context(), migrations.All()))
			testStorage := openTestStorage(t)
			var calls atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer api.Close()
			config := llmtypes.Config{
				Provider: "openai", Model: "gpt-4.1", WorkingDirectory: filepath.Join(t.TempDir(), "runner-only"),
				OpenAI: &llmtypes.OpenAIConfig{BaseURL: api.URL, APIMode: llmtypes.OpenAIAPIMode(provider)},
			}
			if provider == "anthropic" {
				config.Provider, config.Model, config.OpenAI = "anthropic", "claude-sonnet-4-6", nil
				config.AnthropicAPIAccess = llmtypes.AnthropicAPIAccessAPIKey
				config.Anthropic = &llmtypes.AnthropicConfig{BaseURL: api.URL}
			}
			thread, err := llm.NewThread(config, llm.WithStorage(testStorage))
			require.NoError(t, err)
			defer llm.CloseThread(thread)
			thread.SetConversationID("checkpoint")
			saver, ok := thread.(llmtypes.PendingUserMessageSaver)
			require.True(t, ok)
			require.Error(t, saver.SavePendingUserMessage(t.Context(), "not persisted"))
			require.NoError(t, thread.EnablePersistence(t.Context(), true))
			thread.SetMetadataValue(RunnerIDMetadataKey, "runner")
			thread.SetMetadataValue(convtypes.ParentConversationIDMetadataKey, "parent")
			thread.AddUserMessage(t.Context(), "previous input")
			require.NoError(t, thread.SaveConversation(t.Context()))
			before, err := thread.GetMessages()
			require.NoError(t, err)
			require.NoError(t, saver.SavePendingUserMessage(t.Context(), "admitted input"))
			after, err := thread.GetMessages()
			require.NoError(t, err)
			assert.Equal(t, before, after, "checkpoint must not enter live pre-turn compaction/user.message context")
			store := conversations.NewConversationStore(dbtest.OpenDefault(t))
			record, err := store.Load(t.Context(), "checkpoint")
			require.NoError(t, err)
			assert.Equal(t, config.WorkingDirectory, record.CWD)
			assert.Equal(t, "runner", record.Metadata[RunnerIDMetadataKey])
			assert.Equal(t, "parent", convtypes.ParentConversationIDFromMetadata(record.Metadata))
			assert.Contains(t, record.Metadata, "config_snapshot")
			reloaded, err := llm.NewThread(config, llm.WithStorage(testStorage))
			require.NoError(t, err)
			defer llm.CloseThread(reloaded)
			reloaded.SetConversationID("checkpoint")
			require.NoError(t, reloaded.EnablePersistence(t.Context(), true))
			assert.Equal(t, "parent", convtypes.ParentConversationIDFromMetadata(reloaded.GetMetadata()))
			messages, err := reloaded.GetMessages()
			require.NoError(t, err)
			require.Len(t, messages, 2)
			messages, err = llm.ExtractConversationRecordMessages(record)
			require.NoError(t, err)
			assert.Equal(t, "admitted input", messages[1].Content)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			require.Error(t, saver.SavePendingUserMessage(ctx, "cancelled checkpoint"))
			after, err = thread.GetMessages()
			require.NoError(t, err)
			assert.Equal(t, before, after)
			// Normal SendMessage appends the transformed input, not the checkpoint.
			thread.AddUserMessage(t.Context(), "transformed input")
			require.NoError(t, thread.SaveConversation(t.Context()))
			require.NoError(t, reloaded.EnablePersistence(t.Context(), true))
			messages, err = reloaded.GetMessages()
			require.NoError(t, err)
			require.Len(t, messages, 2)
			record, err = store.Load(t.Context(), "checkpoint")
			require.NoError(t, err)
			messages, err = llm.ExtractConversationRecordMessages(record)
			require.NoError(t, err)
			assert.Equal(t, "transformed input", messages[1].Content)
			listed, err := store.Query(t.Context(), convtypes.QueryOptions{})
			require.NoError(t, err)
			assert.Len(t, listed.ConversationSummaries, 1)
			assert.Zero(t, calls.Load(), "checkpointing must not invoke a model or discover a workspace")
		})
	}
}

type checkpointRecipeEnvironment struct {
	*agentenv.LocalEnvironment
}

func (e *checkpointRecipeEnvironment) ExecuteCommand(ctx context.Context, req agentenv.CommandRequest) (agentenv.CommandResult, error) {
	// Runner-backed turns checkpoint the input before expanding the recipe.
	manifest, err := e.Open(ctx, req.RunSpec)
	if err != nil {
		return agentenv.CommandResult{}, err
	}
	if err := agentenv.RunCheckpointFromContext(ctx)(ctx, manifest.WorkingDirectory); err != nil {
		return agentenv.CommandResult{}, err
	}
	result, err := e.LocalEnvironment.ExecuteCommand(ctx, req)
	if err == nil {
		e.ApplyCommandResult(result)
	}
	return result, err
}

func TestCachedThreadRestoresToolPolicyAfterRecipe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("KODELET_TEST_RECIPE_KEY", "loopback-only")
	workspace := t.TempDir()
	writeWebChatRecipe(t, workspace, "limited", `---
allowed_tools: [bash]
---
Restricted prompt
`)
	path := filepath.Join(workspace, "fixture.txt")
	require.NoError(t, os.WriteFile(path, []byte("read succeeded"), 0o600))
	args, err := json.Marshal(map[string]string{"file_path": path})
	require.NoError(t, err)
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer loopback-only", r.Header.Get("Authorization"))
		call := calls.Add(1)
		var request struct {
			Tools []struct{ Name string }
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		var names []string
		for _, tool := range request.Tools {
			names = append(names, tool.Name)
		}
		want := []string{"bash", "file_read"}
		if call == 2 {
			want = []string{"bash"}
		}
		assert.ElementsMatch(t, want, names, "tools advertised on turn %d", call)

		// Attempt file_read even when it wasn't advertised to verify execution too.
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, `data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"read-%d","name":"file_read","arguments":%q}}

data: {"type":"response.completed","response":{"id":"done","status":"completed"}}

`, call, args)
	}))
	defer api.Close()
	originalSettings := viper.AllSettings()
	t.Cleanup(func() {
		viper.Reset()
		for key, value := range originalSettings {
			viper.Set(key, value)
		}
	})
	viper.Reset()
	viper.Set("profile", "work")
	viper.Set("profiles.work", map[string]any{
		"provider": "openai", "model": "gpt-4.1", "allowed_tools": []string{"bash", "file_read"},
		"openai": map[string]any{
			"base_url": api.URL, "api_key_env_var": "KODELET_TEST_RECIPE_KEY",
			"api_mode": "responses", "websocket_mode": false,
		},
	})
	storage := llm.Storage{Conversations: conversations.NewConversationStore(dbtest.OpenTemp(t))}
	executor := NewExecutor("", storage)
	t.Cleanup(func() { require.NoError(t, executor.Close()) })
	executor.SetEnvironmentResolver(&recordingEnvironmentResolver{
		environment: &checkpointRecipeEnvironment{agentenv.NewLocalEnvironment(workspace, nil)},
	})
	const id = "recipe-policy"
	sink := &recordingChatSink{}
	send := func(message string) llmtypes.Thread {
		t.Helper()
		_, err := executor.Run(t.Context(), ChatRequest{
			ConversationID: id, RunnerID: "runner", Message: message, CWD: workspace,
			Options: &llmtypes.ExecutionOptions{MaxTurns: new(1)},
		}, sink)
		require.NoError(t, err)
		return executor.sessions[id].thread
	}
	send("start") // Establish the saved profile before exercising the cache.
	thread := send("/limited")
	require.Same(t, thread, send("continue"))
	require.EqualValues(t, 3, calls.Load())
	record, err := storage.Conversations.Load(t.Context(), id)
	require.NoError(t, err)
	assert.True(t, record.ToolResults["read-1"].Success)
	assert.Contains(t, record.ToolResults["read-2"].Error, "not allowed")
	assert.NotContains(t, record.ToolResults["read-2"].Error, "extension")
	assert.Equal(t, tooltypes.OutcomeBlockedByRecipe, record.ToolResults["read-2"].Outcome)
	var live []tooltypes.ToolOutcome
	for _, event := range sink.events {
		if event.Kind == "tool-result" {
			require.NotNil(t, event.ToolResult)
			live = append(live, event.ToolResult.Outcome)
		}
	}
	assert.Equal(t, []tooltypes.ToolOutcome{"", tooltypes.OutcomeBlockedByRecipe, ""}, live)
	assert.False(t, thread.GetConfig().RecipeToolRestriction)
	assert.True(t, record.ToolResults["read-3"].Success, record.ToolResults["read-3"].Error)
	assert.Equal(t, []string{"bash", "file_read"}, thread.GetConfig().AllowedTools)
	assert.Empty(t, thread.GetConfig().RecipeName)
}

func TestResumeLoadFailurePreservesDurableTranscript(t *testing.T) {
	originalSettings := viper.AllSettings()
	t.Cleanup(func() {
		viper.Reset()
		for key, value := range originalSettings {
			viper.Set(key, value)
		}
	})
	viper.Reset()
	viper.Set("extensions.enabled", false)
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer api.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	t.Setenv("OPENAI_API_KEY", "test-key")
	require.NoError(t, db.RunMigrations(t.Context(), migrations.All()))
	testStorage := openTestStorage(t)
	store := conversations.NewConversationStore(dbtest.OpenDefault(t))
	dbPath, err := db.DefaultDBPath()
	require.NoError(t, err)
	sqlDB, err := db.Open(t.Context(), dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })

	for _, provider := range []string{"anthropic", "chat_completions", "responses"} {
		for _, failure := range []string{"invalid boundary", "malformed messages"} {
			t.Run(provider+"/"+failure, func(t *testing.T) {
				config := llmtypes.Config{
					Provider:         "openai",
					Model:            "gpt-4.1",
					WorkingDirectory: t.TempDir(),
					Retry:            llmtypes.RetryConfig{Attempts: 1},
					OpenAI:           &llmtypes.OpenAIConfig{BaseURL: api.URL, APIMode: llmtypes.OpenAIAPIMode(provider)},
				}
				if provider == "anthropic" {
					config.Provider, config.Model, config.OpenAI = "anthropic", "claude-sonnet-4-6", nil
					config.AnthropicAPIAccess = llmtypes.AnthropicAPIAccessAPIKey
					config.Anthropic = &llmtypes.AnthropicConfig{BaseURL: api.URL}
				}
				thread, err := llm.NewThread(config, llm.WithStorage(testStorage))
				require.NoError(t, err)
				defer llm.CloseThread(thread)
				thread.SetConversationID(provider + "-" + failure)
				require.NoError(t, thread.EnablePersistence(t.Context(), true))
				thread.AddUserMessage(t.Context(), "archived input")
				compactor, ok := thread.(interface {
					SwapContext(context.Context, string) error
				})
				require.True(t, ok)
				require.NoError(t, compactor.SwapContext(t.Context(), "summary"))
				require.NoError(t, thread.SaveConversation(t.Context()))
				record, err := store.Load(t.Context(), thread.GetConversationID())
				require.NoError(t, err)

				// Simulate an older/corrupt stored record, bypassing save-time validation.
				raw := string(record.RawMessages)
				if failure == "invalid boundary" {
					record.CompactionHistory.ActiveDisplayStart = 99
				} else {
					raw = `{"not":"a message array"}`
				}
				history, err := json.Marshal(record.CompactionHistory)
				require.NoError(t, err)
				// Older records keep history in the legacy columns, as bytes.
				_, err = sqlDB.Writer.ExecContext(t.Context(),
					`DELETE FROM conversation_messages WHERE conversation_id = ?`, record.ID)
				require.NoError(t, err)
				_, err = sqlDB.Writer.ExecContext(t.Context(),
					`UPDATE conversations SET raw_messages = ?, compaction_history = ? WHERE id = ?`,
					[]byte(raw), history, record.ID,
				)
				require.NoError(t, err)

				require.ErrorContains(t, thread.EnablePersistence(t.Context(), true), "failed to load conversation")
				assert.False(t, thread.IsPersisted())
				thread.AddUserMessage(t.Context(), "must not overwrite the archive")
				require.NoError(t, thread.SaveConversation(t.Context()))

				runner := NewExecutor(config.WorkingDirectory, testStorage)
				defer runner.Close()
				for range 2 {
					_, err = runner.Run(t.Context(),
						ChatRequest{ConversationID: record.ID, Message: "continue"}, &recordingChatSink{},
					)
					require.ErrorContains(t, err, "failed to load conversation")
					assert.NotContains(t, runner.sessions, record.ID, "failed thread must not remain in the live cache")
				}
				err = persistDirectCommandResponse(t.Context(), runner, record.ID, config, "", "", "/command", "reply", nil)
				require.ErrorContains(t, err, "failed to load conversation")
				assert.NotContains(t, runner.sessions, record.ID)
				var storedRaw, storedHistory string
				require.NoError(t, sqlDB.Writer.QueryRowContext(t.Context(),
					`SELECT raw_messages, compaction_history FROM conversations WHERE id = ?`, record.ID,
				).Scan(&storedRaw, &storedHistory))
				assert.Equal(t, raw, storedRaw)
				assert.Equal(t, string(history), storedHistory)
				assert.Zero(t, calls.Load(), "failed loads must not reach inference")
			})
		}
	}
}
