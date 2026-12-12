package responses

import (
	"context"
	"encoding/json"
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
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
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

func TestPersistentCodexTurnAcrossTransportsAndSteering(t *testing.T) {
	thread := persistentTestThread(t)
	store := steer.NewStore(dbtest.OpenTemp(t))
	thread.SetStorage(base.Storage{Steering: store})
	before := time.Now()
	var deadline time.Time
	var ws, http int
	checkRequest := func(ctx context.Context, params responses.ResponseNewParams) {
		cutoff, ok := ctx.Deadline()
		require.True(t, ok)
		if deadline.IsZero() {
			deadline = cutoff
			assert.False(t, cutoff.Before(before.Add(24*time.Hour)))
			assert.False(t, cutoff.After(time.Now().Add(24*time.Hour)))
		}
		assert.Equal(t, deadline, cutoff)
		body := responseParamsBody(t, params)
		assert.Equal(t, "disabled", body["reasoning"].(map[string]any)["effort"])
		assert.Equal(t, false, body["store"])
		encoded, err := params.MarshalJSON()
		require.NoError(t, err)
		assert.Contains(t, string(encoded), "clock_now")
		assert.Contains(t, string(encoded), "clock_sleep")
		var messages []string
		for _, item := range params.Input.OfInputItemList {
			messages = append(messages, extractInputItemText(item))
		}
		i := slices.Index(messages, sysprompt.PersistentInstructions)
		require.GreaterOrEqual(t, i, 0)
		require.GreaterOrEqual(t, len(messages), i+4)
		assert.Contains(t, messages[i+1], "Task deadline: "+deadline.UTC().Format(time.RFC3339))
		assert.Equal(t, "verify", messages[i+2])
		assert.Contains(t, messages[i+3], timeReminderTag)
		assert.Equal(t, 1, strings.Count(strings.Join(messages, ""), timeReminderTag))
		assert.Equal(t, 1, strings.Count(strings.Join(messages, ""), turnBudgetTag))
	}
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
		if http == 2 {
			assert.Contains(t, extractInputItemText(params.Input.OfInputItemList[len(params.Input.OfInputItemList)-1]), "new constraint")
		}
		return nil
	}
	thread.processStreamFunc = func(ctx context.Context, _ *ssestream.Stream[responses.ResponseStreamEventUnion], _ llmtypes.MessageHandler, _ string, _ llmtypes.MessageOpt) (processStreamResult, error) {
		if http == 1 {
			_, err := store.Enqueue(ctx, thread.ConversationID, "new constraint", nil)
			require.NoError(t, err)
		}
		return processStreamResult{responseCompleted: true, toolsUsed: true}, nil
	}
	_, err := thread.SendMessage(t.Context(), "verify", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{MaxTurns: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, ws)
	assert.Equal(t, 2, http, "the existing max-turn limit still applies")
	assert.Nil(t, thread.persistentTurn)
	history, err := json.Marshal(thread.snapshotHistory().storedItems)
	require.NoError(t, err)
	assert.Contains(t, string(history), "persistent_mode")
	assert.Contains(t, string(history), "new constraint")
	visible, err := StreamMessages(history, nil)
	require.NoError(t, err)
	require.Len(t, visible, 2)
	assert.Equal(t, "verify", visible[0].Content)
	assert.Equal(t, "new constraint", visible[1].Content)
}

func TestPersistentClockToolsInCodeMode(t *testing.T) {
	for _, mode := range []string{"on", "only"} {
		t.Run(mode, func(t *testing.T) {
			thread := persistentTestThread(t)
			thread.Config.CodeMode = mode
			thread.Config.AllowedTools = []string{"code_execute", "clock_now", "clock_sleep"}
			thread.SetState(tools.NewBasicState(t.Context(), tools.WithLLMConfig(thread.GetConfig())))

			functions := make(map[string]string)
			for _, tool := range thread.requestTools(false) {
				if f := tool.OfFunction; f != nil {
					functions[f.Name] = f.Description.Value
				}
			}
			assert.Contains(t, functions, "clock_sleep")
			require.Contains(t, functions, "code_execute")
			assert.NotContains(t, functions["code_execute"], "clock_sleep")
			if mode == "only" {
				assert.NotContains(t, functions, "clock_now")
				assert.Contains(t, functions["code_execute"], "clock_now")
			} else {
				assert.Contains(t, functions, "clock_now")
			}
			assert.Empty(t, thread.requestTools(true))
		})
	}
}

func TestPersistentSteeringWakesOnlyClockSleep(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	store := steer.NewStore(dbtest.OpenTemp(t))
	thread := persistentTestThread(t)
	thread.SetStorage(base.Storage{Steering: store})
	started, finished := make(chan string, 1), make(chan string, 1)
	release := make(chan struct{})
	thread.SetState(tools.NewBasicState(ctx, tools.WithLLMConfig(thread.GetConfig()), tools.WithExtensionTools([]tooltypes.Tool{
		streamingResponsesTestTool{name: "sibling", started: started, finished: finished, release: release},
	})))
	handler := &parallelToolCaptureHandler{updates: make(chan string, 1), results: make(chan string, 2)}
	go func() {
		defer close(release)
		select {
		case <-started:
		case <-ctx.Done():
			return
		}
		_, err := store.Enqueue(ctx, thread.ConversationID, "change direction", nil)
		assert.NoError(t, err)
		// The sibling can only finish after the sleeper has returned.
		select {
		case id := <-handler.results:
			assert.Equal(t, "sleep", id)
		case <-ctx.Done():
		}
	}()
	requests := 0
	thread.newStreamingFunc = func(_ context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
		requests++
		done := map[string]any{"type": "response.completed", "response": map[string]any{"id": "done", "status": "completed"}}
		if requests == 1 {
			return responseStreamFromMaps(t, []map[string]any{
				{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{
					"type": "function_call", "call_id": "sleep", "name": "clock_sleep", "arguments": `{"seconds":600}`,
				}},
				{"type": "response.output_item.done", "output_index": 1, "item": map[string]any{
					"type": "function_call", "call_id": "work", "name": "sibling", "arguments": "{}",
				}},
				done,
			})
		}
		items := params.Input.OfInputItemList
		require.GreaterOrEqual(t, len(items), 3)
		assert.Equal(t, "change direction", extractInputItemText(items[len(items)-1]))
		assert.Contains(t, items[len(items)-2].OfFunctionCallOutput.Output.OfString.Value, "done sibling")
		return responseStreamFromMaps(t, []map[string]any{done})
	}
	_, err := thread.SendMessage(ctx, "begin", handler, llmtypes.MessageOpt{DisableUsageLog: true, MaxTurns: 2})
	require.NoError(t, err)
	require.NoError(t, ctx.Err())
	assert.Equal(t, 2, requests)
	assert.True(t, thread.GetStructuredToolResults()["sleep"].Success)
	assert.Equal(t, tooltypes.OutcomeInterruptedByUser, thread.GetStructuredToolResults()["sleep"].Outcome)
	assert.True(t, thread.GetStructuredToolResults()["work"].Success)
	pending, err := store.Peek(ctx, thread.ConversationID)
	require.NoError(t, err)
	assert.Empty(t, pending)
}

func TestPersistentPrefixSurvivesSQLiteResumeAndEffortChanges(t *testing.T) {
	store := conversations.NewConversationStore(dbtest.OpenTemp(t))
	ctx := t.Context()
	var previous []responses.ResponseInputItemUnionParam
	answer := StoredInputItem{Type: "message", Role: "assistant", Content: "done"}
	known := fromStoredItems([]StoredInputItem{answer})
	// Each send starts a fresh thread, just like separate CLI requests. Compare
	// the actual serialized input, including every previous assistant response.
	send := func(effort, prompt string) []string {
		t.Helper()
		thread := codexThreadWithEffort(t, effort)
		thread.SetConversationID("persistent-prefix")
		thread.SetStorage(base.Storage{Conversations: store})
		require.NoError(t, thread.EnablePersistence(ctx, true))
		var added []string
		thread.newStreamingFunc = func(_ context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
			input := params.Input.OfInputItemList
			assert.Equal(t, "persistent-prefix", params.PromptCacheKey.Value)
			var delta []responses.ResponseInputItemUnionParam
			if previous == nil {
				// Codex also prepends the system prompt and runtime sections.
				start := slices.IndexFunc(input, func(item responses.ResponseInputItemUnionParam) bool {
					return extractInputItemText(item) == sysprompt.PersistentInstructions
				})
				require.Positive(t, start)
				delta = input[start:]
			} else {
				prefix := append(slices.Clone(previous), known...)
				require.GreaterOrEqual(t, len(input), len(prefix))
				before, err := json.Marshal(prefix)
				require.NoError(t, err)
				after, err := json.Marshal(input[:len(prefix)])
				require.NoError(t, err)
				require.Equal(t, before, after, "the entire prior input and response must match byte for byte")
				var ok bool
				delta, ok = incrementalResponsesWebSocketInput(input, previous, known)
				require.True(t, ok)
			}
			previous = input
			for _, item := range delta {
				require.NotNil(t, item.OfMessage)
				text := extractInputItemText(item)
				if text == prompt {
					assert.Equal(t, responses.EasyInputMessageRoleUser, item.OfMessage.Role)
				} else {
					assert.Equal(t, responses.EasyInputMessageRoleDeveloper, item.OfMessage.Role)
				}
				added = append(added, text)
			}
			return nil
		}
		thread.processStreamFunc = func(context.Context, *ssestream.Stream[responses.ResponseStreamEventUnion], llmtypes.MessageHandler, string, llmtypes.MessageOpt) (processStreamResult, error) {
			thread.appendHistoryItems(known, []StoredInputItem{answer})
			return processStreamResult{responseCompleted: true}, nil
		}
		_, err := thread.SendMessage(ctx, prompt, &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{NoToolUse: true})
		require.NoError(t, err)
		messages, err := thread.GetMessages()
		require.NoError(t, err)
		for _, msg := range messages {
			assert.NotEqual(t, "developer", msg.Role)
		}
		return added
	}
	first := send("persistent", "one")
	require.Len(t, first, 4)
	assert.Equal(t, sysprompt.PersistentInstructions, first[0])
	assert.Contains(t, first[1], turnBudgetTag)
	assert.Equal(t, "one", first[2])
	assert.Contains(t, first[3], timeReminderTag)
	second := send("persistent", "two")
	require.Len(t, second, 3)
	assert.Contains(t, second[0], turnBudgetTag)
	assert.Equal(t, "two", second[1])
	assert.Contains(t, second[2], timeReminderTag)
	assert.Equal(t, []string{persistentModeOff, turnBudgetOff, "three"}, send("xhigh", "three"))
	assert.Equal(t, []string{"four"}, send("xhigh", "four"))
	again := send("persistent", "five")
	require.Len(t, again, 4)
	assert.Equal(t, sysprompt.PersistentInstructions, again[0])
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

func TestPersistentTimeRemindersKeepCachedPrefixAndResetAfterCompaction(t *testing.T) {
	thread := persistentTestThread(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	thread.persistentTurn = &persistentTurn{deadline: now.Add(24 * time.Hour)}
	thread.recordPersistentContext(ctx)
	thread.AddUserMessage(ctx, "begin")
	thread.recordTimeReminder(ctx, now)
	first := thread.inputItemsSnapshot()
	require.Len(t, first, 4)
	thread.recordTimeReminder(ctx, now.Add(10*time.Second))
	assert.Equal(t, first, thread.inputItemsSnapshot())

	call := responseFunctionCallItem("id", "clock_sleep")
	output := responseFunctionCallOutputItem("id", "done")
	thread.appendHistoryItems([]responses.ResponseInputItemUnionParam{call, output}, []StoredInputItem{
		{Type: "function_call", Name: "clock_sleep", CallID: "id"},
		{Type: "function_call_output", Output: "done", CallID: "id"},
	})
	thread.recordTimeReminder(ctx, now.Add(2*time.Minute))
	delta, ok := incrementalResponsesWebSocketInput(thread.inputItemsSnapshot(), first, []responses.ResponseInputItemUnionParam{call})
	require.True(t, ok)
	require.Len(t, delta, 2)
	assert.Equal(t, output, delta[0])
	assert.Contains(t, extractInputItemText(delta[1]), "Current time: 2026-12-12T09:02:00Z")

	require.NoError(t, thread.SwapContext(ctx, "summary"))
	thread.recordPersistentContext(ctx)
	thread.recordTimeReminder(ctx, now.Add(2*time.Minute+time.Second))
	compacted := thread.inputItemsSnapshot()
	require.Len(t, compacted, 4)
	assert.Equal(t, sysprompt.PersistentInstructions, extractInputItemText(compacted[1]))
	assert.Contains(t, extractInputItemText(compacted[2]), "Task deadline: 2026-12-13T09:00:00Z")
	assert.Contains(t, extractInputItemText(compacted[3]), "Current time: 2026-12-12T09:02:01Z")
}

func TestPersistentAuxiliaryRequests(t *testing.T) {
	thread := persistentTestThread(t)
	thread.persistentTurn = &persistentTurn{deadline: time.Now().Add(persistentTurnBudget)}
	thread.recordPersistentContext(t.Context())
	thread.recordTimeReminder(t.Context(), time.Now())
	thread.persistentTurn = nil
	check := func(params responses.ResponseNewParams, wantTools bool) {
		assert.Equal(t, shared.ReasoningEffortMedium, params.Reasoning.Effort)
		raw, err := params.MarshalJSON()
		require.NoError(t, err)
		for _, name := range []string{"persistent_mode", "Task deadline:", "current_time_reminder"} {
			assert.NotContains(t, string(raw), name)
		}
		if wantTools {
			assert.Contains(t, string(raw), "clock_now")
			assert.Contains(t, string(raw), "clock_sleep")
		} else {
			assert.Empty(t, params.Tools)
		}
	}
	params, err := thread.buildRemoteCompactionV2Params(nil, "compact", codexResponsesRequestMetadata{})
	require.NoError(t, err)
	check(params, true)
	var requests []responses.ResponseNewParams
	thread.newStreamingFunc = func(_ context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
		requests = append(requests, params)
		return nil
	}
	thread.processStreamFunc = func(context.Context, *ssestream.Stream[responses.ResponseStreamEventUnion], llmtypes.MessageHandler, string, llmtypes.MessageOpt) (processStreamResult, error) {
		return processStreamResult{responseCompleted: true}, nil
	}
	for _, opt := range []llmtypes.MessageOpt{{UseWeakModel: true}, base.UtilityPromptOptions(false)} {
		_, err := thread.SendMessage(t.Context(), "utility", &llmtypes.StringCollectorHandler{Silent: true}, opt)
		require.NoError(t, err)
	}
	require.Len(t, requests, 2)
	check(requests[0], true)  // Weak model with normal tool access.
	check(requests[1], false) // Utility prompt with tools disabled.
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
