package responses

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jingkaihe/kodelet/pkg/auth"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/steer"
	"github.com/jingkaihe/kodelet/pkg/sysprompt"
	"github.com/jingkaihe/kodelet/pkg/tools"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func persistentTestThread(t *testing.T) *Thread {
	t.Helper()
	return codexThreadWithEffort(t, llmtypes.ReasoningEffortPersistent)
}

func codexThreadWithEffort(t *testing.T, effort string) *Thread {
	t.Helper()
	config := llmtypes.Config{
		Provider:        "openai",
		Model:           "gpt-6.3-astra",
		WeakModel:       "gpt-5.6-luna",
		ReasoningEffort: effort,
		OpenAI:          &llmtypes.OpenAIConfig{Platform: "codex", StreamMaxRetries: new(1)},
	}
	thread, err := NewThread(config)
	require.NoError(t, err)
	thread.webSocket = nil
	thread.SetState(tools.NewBasicState(t.Context(), tools.WithLLMConfig(config)))
	return thread
}

func requestInputText(params responses.ResponseNewParams) string {
	var input strings.Builder
	for _, item := range params.Input.OfInputItemList {
		input.WriteString(extractInputItemText(item))
	}
	return input.String()
}

func TestPersistentBudgetSurvivesTransportFallbackAndSteering(t *testing.T) {
	thread := persistentTestThread(t)
	store := steer.NewStore(dbtest.OpenTemp(t))
	thread.SetStorage(base.Storage{Steering: store})
	var deadline time.Time
	checkRequest := func(ctx context.Context, params responses.ResponseNewParams) {
		t.Helper()
		cutoff, ok := ctx.Deadline()
		require.True(t, ok)
		if deadline.IsZero() {
			deadline = cutoff
		}
		assert.Equal(t, deadline, cutoff)
		assert.EqualValues(t, "disabled", params.Reasoning.Effort)
		input := requestInputText(params)
		assert.Contains(t, input, "Task deadline: "+deadline.UTC().Format(time.RFC3339))
		assert.Equal(t, 1, strings.Count(input, turnBudgetTag))
		assert.Equal(t, 1, strings.Count(input, timeReminderTag))
	}
	var ws, http int
	thread.webSocket = &fakeResponsesWebSocketStreamer{
		streamFunc: func(ctx context.Context, params responses.ResponseNewParams, _ [][2]string, _ auth.HTTPAuthorizer) (*ssestream.Stream[responses.ResponseStreamEventUnion], error) {
			ws++
			checkRequest(ctx, params)
			return nil, assert.AnError
		},
	}
	thread.newStreamingFunc = func(ctx context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
		http++
		checkRequest(ctx, params)
		if http == 1 {
			_, err := store.Enqueue(ctx, thread.ConversationID, "new constraint", nil)
			require.NoError(t, err)
		}
		return nil
	}
	thread.processStreamFunc = func(context.Context, *ssestream.Stream[responses.ResponseStreamEventUnion], llmtypes.MessageHandler, string, llmtypes.MessageOpt) (processStreamResult, error) {
		return processStreamResult{responseCompleted: true, toolsUsed: true}, nil
	}
	_, err := thread.SendMessage(t.Context(), "verify", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{MaxTurns: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, ws)
	assert.Equal(t, 2, http, "the existing max-turn limit still applies")
	visible, err := StreamMessages(mustJSON(t, thread.snapshotHistory().storedItems), nil)
	require.NoError(t, err)
	require.Len(t, visible, 2)
	assert.Equal(t, "verify", visible[0].Content)
	assert.Equal(t, "new constraint", visible[1].Content)
}

func TestPersistentPrefixSurvivesSQLiteResumeAndEffortChanges(t *testing.T) {
	store := conversations.NewConversationStore(dbtest.OpenTemp(t))
	ctx := t.Context()
	var prefix []responses.ResponseInputItemUnionParam
	// Resume on a fresh thread each time. Even a mode change must append to
	// the entire prior request and response without rewriting the cached prefix.
	send := func(effort, prompt string, want ...string) {
		t.Helper()
		thread := codexThreadWithEffort(t, effort)
		thread.SetConversationID("persistent-prefix")
		thread.SetStorage(base.Storage{Conversations: store})
		require.NoError(t, thread.EnablePersistence(ctx, true))
		thread.newStreamingFunc = func(_ context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
			input := params.Input.OfInputItemList
			assert.Equal(t, "persistent-prefix", params.PromptCacheKey.Value)
			start := len(prefix)
			if prefix == nil {
				// The initial request also has a system prompt and runtime sections.
				start = slices.IndexFunc(input, func(item responses.ResponseInputItemUnionParam) bool {
					return extractInputItemText(item) == sysprompt.PersistentInstructions
				})
				require.Positive(t, start)
			}
			require.Len(t, input, start+len(want))
			if prefix != nil {
				require.Equal(t, mustJSON(t, prefix), mustJSON(t, input[:start]))
			}
			for i, item := range input[start:] {
				require.NotNil(t, item.OfMessage)
				role := responses.EasyInputMessageRoleDeveloper
				if want[i] == prompt {
					role = responses.EasyInputMessageRoleUser
				}
				assert.Equal(t, role, item.OfMessage.Role)
				assert.Contains(t, extractInputItemText(item), want[i])
			}
			prefix = input
			return completedResponseStream(t)
		}
		_, err := thread.SendMessage(ctx, prompt, &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{NoToolUse: true})
		require.NoError(t, err)
		history := thread.inputItemsSnapshot()
		prefix = append(prefix, history[len(history)-1])
	}
	send("persistent", "one", sysprompt.PersistentInstructions, turnBudgetTag, "one", timeReminderTag)
	send("persistent", "two", turnBudgetTag, "two", timeReminderTag)
	send("xhigh", "three", persistentModeOff, turnBudgetOff, "three")
	send("xhigh", "four", "four")
	send("persistent", "five", sysprompt.PersistentInstructions, turnBudgetTag, "five", timeReminderTag)

	record, err := store.Load(ctx, "persistent-prefix")
	require.NoError(t, err)
	visible, err := ExtractMessages(record.RawMessages, nil)
	require.NoError(t, err)
	require.Len(t, visible, 10)
	for _, message := range visible {
		assert.NotEqual(t, "developer", message.Role)
	}
}

func TestPersistentReplacesChangedGuidanceAndIgnoresUserMarkers(t *testing.T) {
	thread := persistentTestThread(t)
	ctx := t.Context()
	thread.persistentTurn = &persistentTurn{deadline: time.Now().Add(persistentTurnBudget)}
	thread.appendDeveloperMessages(ctx, "<persistent_mode>outdated</persistent_mode>")
	thread.AddUserMessage(ctx, sysprompt.PersistentInstructions)
	thread.recordPersistentContext(ctx)
	thread.AddUserMessage(ctx, persistentModeOff)
	thread.recordPersistentContext(ctx)
	items := thread.snapshotHistory().storedItems
	require.Len(t, items, 6)
	assert.Equal(t, "<persistent_mode>outdated</persistent_mode>", items[0].Content)
	assert.Equal(t, sysprompt.PersistentInstructions, items[2].Content)
	assert.Contains(t, items[3].Content, turnBudgetTag)
	assert.Contains(t, items[5].Content, turnBudgetTag)
}

func TestPersistentMidTurnRemoteCompactionRestoresBudget(t *testing.T) {
	thread := persistentTestThread(t)
	var budget string
	exchanges := 0
	thread.newStreamingFunc = func(_ context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
		assert.Equal(t, shared.ReasoningEffortMedium, params.Reasoning.Effort)
		assert.NotEmpty(t, params.Tools)
		return remoteCompactionV2Stream(t, "encrypted-context")
	}
	thread.processMessageExchangeFunc = func(ctx context.Context, _ llmtypes.MessageHandler, _ string, _ int, _ string, _ llmtypes.MessageOpt) (string, bool, bool, error) {
		exchanges++
		thread.recordTimeReminder(ctx, time.Now())
		items := thread.inputItemsSnapshot()
		if exchanges == 1 {
			require.Len(t, items, 4)
			budget = extractInputItemText(items[1])
			thread.Usage.CurrentContextWindow, thread.Usage.MaxContextWindow = 95, 100
			return "", true, true, nil
		}
		require.Len(t, items, 5)
		assert.Equal(t, "begin", extractInputItemText(items[0]))
		assert.NotNil(t, items[1].OfCompaction)
		assert.Equal(t, sysprompt.PersistentInstructions, extractInputItemText(items[2]))
		assert.Equal(t, budget, extractInputItemText(items[3]))
		assert.Contains(t, extractInputItemText(items[4]), timeReminderTag)
		return "done", false, true, nil
	}
	_, err := thread.SendMessage(t.Context(), "begin", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{MaxTurns: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, exchanges)
}

func TestPersistentTimeRemindersAppendAtMinuteIntervals(t *testing.T) {
	thread := persistentTestThread(t)
	thread.persistentTurn = &persistentTurn{}
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	thread.recordTimeReminder(t.Context(), now)
	thread.recordTimeReminder(t.Context(), now.Add(59*time.Second))
	thread.recordTimeReminder(t.Context(), now.Add(time.Minute))
	items := thread.snapshotHistory().storedItems
	require.Len(t, items, 2)
	assert.Contains(t, items[0].Content, "Current time: 2026-12-12T09:00:00Z")
	assert.Contains(t, items[1].Content, "Current time: 2026-12-12T09:01:00Z")
}

func TestPersistentAuxiliaryRequests(t *testing.T) {
	thread := persistentTestThread(t)
	thread.appendDeveloperMessages(t.Context(), sysprompt.PersistentInstructions, turnBudgetTag, timeReminderTag)
	for _, opt := range []llmtypes.MessageOpt{{UseWeakModel: true}, base.UtilityPromptOptions(false)} {
		thread.newStreamingFunc = func(_ context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
			assert.Equal(t, shared.ReasoningEffortMedium, params.Reasoning.Effort)
			assert.Equal(t, opt.NoToolUse, len(params.Tools) == 0)
			input := requestInputText(params)
			for _, tag := range []string{persistentModeTag, turnBudgetTag, timeReminderTag} {
				assert.NotContains(t, input, tag)
			}
			return completedResponseStream(t)
		}
		_, err := thread.SendMessage(t.Context(), "utility", &llmtypes.StringCollectorHandler{Silent: true}, opt)
		require.NoError(t, err)
	}
}

func TestPersistentDeadlineStopsWorkAndRenewsOnlyOnNextMessage(t *testing.T) {
	thread := persistentTestThread(t)
	synctest.Test(t, func(t *testing.T) {
		store := &mockResponsesConversationStore{
			saveFunc: func(ctx context.Context, _ convtypes.ConversationRecord) error {
				assert.NoError(t, ctx.Err(), "the final checkpoint must outlive the expired turn")
				return ctx.Err()
			},
		}
		thread.Store = store
		thread.Persisted = true
		start := time.Now()
		calls := 0
		thread.processMessageExchangeFunc = func(ctx context.Context, _ llmtypes.MessageHandler, _ string, _ int, _ string, _ llmtypes.MessageOpt) (string, bool, bool, error) {
			calls++
			if calls == 1 {
				<-ctx.Done()
				return "", false, false, ctx.Err()
			}
			assert.Equal(t, start.Add(48*time.Hour), thread.persistentTurn.deadline)
			return "done", false, true, nil
		}
		handler := &llmtypes.StringCollectorHandler{Silent: true}
		_, err := thread.SendMessage(t.Context(), "long task", handler, llmtypes.MessageOpt{})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.ErrorIs(t, err, llmtypes.ErrPersistentDeadline)
		assert.EqualError(t, err, "Persistent reasoning reached its 24-hour limit. Send another message to continue.")
		assert.Equal(t, 24*time.Hour, time.Since(start))
		assert.Nil(t, thread.persistentTurn)
		require.NotEmpty(t, store.savedRecords)
		assert.Contains(t, string(store.savedRecords[len(store.savedRecords)-1].RawMessages), "long task")
		_, err = thread.SendMessage(t.Context(), "next task", handler, llmtypes.MessageOpt{})
		require.NoError(t, err)
		assert.Equal(t, 2, calls)
	})
}
