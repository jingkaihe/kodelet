package base

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/telemetry/telemetrytest"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// mockState is a minimal mock implementation of tooltypes.State for testing
type mockState struct{}

func (m *mockState) BasicTools() []tooltypes.Tool        { return nil }
func (m *mockState) Tools() []tooltypes.Tool             { return nil }
func (m *mockState) DiscoverContexts() map[string]string { return nil }
func (m *mockState) GetLLMConfig() any                   { return nil }
func (m *mockState) WorkingDirectory() string            { return "" }
func (m *mockState) LockFile(_ string)                   {}
func (m *mockState) UnlockFile(_ string)                 {}

func TestInvocationAndModelSpans(t *testing.T) {
	const prompt = "private prompt"
	recorder, provider := telemetrytest.NewRecorder(t, false)
	tracer := provider.Tracer("test")
	thread := NewThread(llmtypes.Config{Model: "primary", WeakModelMaxTokens: 2048}, "conversation-1")
	thread.Usage.InputTokens = 1000 // Historical usage must not become model-call usage.
	thread.Usage.InputCost = 0.25
	ctx, invocation := thread.CreateMessageSpan(
		t.Context(), tracer, prompt, llmtypes.MessageOpt{UseWeakModel: true},
		attribute.Bool("prompt_cache", true),
	)
	modelCtx, model := thread.StartModelSpan(ctx, "openai", "weak-model")
	assert.Equal(t, model.SpanContext(), trace.SpanFromContext(modelCtx).SpanContext())
	FinishModelSpan(model, context.Canceled)
	_, tool := tracer.Start(ctx, "execute_tool test")
	tool.End()
	thread.Usage.OutputTokens = 42
	thread.Usage.OutputCost = 0.125
	thread.FinalizeMessageSpan(invocation, nil, attribute.Int("tokens.cache_read", 10))

	spans := recorder.Ended()
	require.Len(t, spans, 3)
	chat, toolSpan, agent := spans[0], spans[1], spans[2]
	assert.Equal(t, agent.SpanContext().SpanID(), chat.Parent().SpanID())
	assert.Equal(t, agent.SpanContext().SpanID(), toolSpan.Parent().SpanID())
	assert.Equal(t, "chat weak-model", chat.Name())
	assert.Equal(t, trace.SpanKindClient, chat.SpanKind())
	assert.Equal(t, codes.Error, chat.Status().Code)
	assert.Subset(t, chat.Attributes(), []attribute.KeyValue{
		attribute.String("gen_ai.request.model", "weak-model"),
		attribute.String("gen_ai.provider.name", "openai"),
		attribute.String("gen_ai.conversation.id", "conversation-1"),
	})

	assert.Equal(t, "invoke_agent kodelet", agent.Name())
	assert.Equal(t, codes.Ok, agent.Status().Code)
	assert.Subset(t, agent.Attributes(), []attribute.KeyValue{
		attribute.String("gen_ai.operation.name", "invoke_agent"),
		attribute.String("gen_ai.agent.name", "kodelet"),
		attribute.String("model", "primary"),
		attribute.Bool("use_weak_model", true),
		attribute.Int("weak_model_max_tokens", 2048),
		attribute.Int("message_length", len(prompt)),
		attribute.Bool("prompt_cache", true),
		attribute.Int("tokens.input", 1000),
		attribute.Int("tokens.output", 42),
		attribute.Int("tokens.cache_read", 10),
		attribute.Float64("cost.total", 0.375),
	})
	require.Len(t, agent.Events(), 1)
	assert.Equal(t, "message_processing_completed", agent.Events()[0].Name)
	for _, span := range spans {
		for _, attr := range span.Attributes() {
			assert.NotEqual(t, attribute.Key("gen_ai.usage.input_tokens"), attr.Key)
			assert.NotContains(t, attr.Value.String(), prompt)
		}
	}
}

func TestInvocationAndModelErrorsRespectContentPolicy(t *testing.T) {
	for _, capture := range []bool{false, true} {
		t.Run("capture="+strconv.FormatBool(capture), func(t *testing.T) {
			recorder, provider := telemetrytest.NewRecorder(t, capture)
			thread := NewThread(llmtypes.Config{}, "conversation")
			ctx, invocation := thread.CreateMessageSpan(t.Context(), provider.Tracer("test"), "", llmtypes.MessageOpt{})
			_, model := thread.StartModelSpan(ctx, "openai", "model")
			providerErr := errors.New("provider echoed private prompt")
			FinishModelSpan(model, providerErr)
			thread.FinalizeMessageSpan(invocation, providerErr)
			spans := recorder.Ended()
			require.Len(t, spans, 2)
			for _, span := range spans {
				assert.Equal(t, codes.Error, span.Status().Code)
				events, err := json.Marshal(span.Events())
				require.NoError(t, err)
				if capture {
					assert.Contains(t, span.Status().Description, providerErr.Error())
					assert.Contains(t, string(events), providerErr.Error())
				} else {
					assert.NotContains(t, span.Status().Description, providerErr.Error())
					assert.NotContains(t, string(events), providerErr.Error())
				}
			}
		})
	}
}

func TestModelCallMetricsWithoutRecordingSpans(t *testing.T) {
	for _, mode := range []string{"disabled", "sampled out"} {
		t.Run(mode, func(t *testing.T) {
			collectMetrics := telemetrytest.NewMetricsRecorder(t)
			previousTracer := otel.GetTracerProvider()
			t.Cleanup(func() { otel.SetTracerProvider(previousTracer) })
			otel.SetTracerProvider(noop.NewTracerProvider())
			if mode == "sampled out" {
				traces := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.NeverSample()))
				otel.SetTracerProvider(traces)
				t.Cleanup(func() { assert.NoError(t, traces.Shutdown(context.Background())) })
			}
			thread := NewThread(llmtypes.Config{Model: "primary"}, "private-conversation")
			for _, err := range []error{nil, assert.AnError, context.Canceled, context.DeadlineExceeded} {
				ctx, span := thread.StartModelSpan(t.Context(), "openai", "weak-model")
				assert.False(t, span.IsRecording())
				assert.Equal(t, span.SpanContext(), trace.SpanFromContext(ctx).SpanContext())
				FinishModelSpan(span, err)
				FinishModelSpan(span, nil) // Repeated cleanup must not count the call again.
			}

			metrics := collectMetrics()
			require.Contains(t, metrics, "kodelet.model.calls")
			sum := metrics["kodelet.model.calls"].Data.(metricdata.Sum[int64])
			calls := map[string]int64{}
			for _, point := range sum.DataPoints {
				provider, _ := point.Attributes.Value("gen_ai.provider.name")
				model, _ := point.Attributes.Value("gen_ai.request.model")
				outcome, _ := point.Attributes.Value("outcome")
				assert.Equal(t, "openai", provider.AsString())
				assert.Equal(t, "weak-model", model.AsString())
				assert.Equal(t, 3, point.Attributes.Len(), "no conversation or payload labels")
				calls[outcome.AsString()] += point.Value
			}
			assert.Equal(t, map[string]int64{
				"success":   1,
				"error":     1,
				"cancelled": 1,
				"timeout":   1,
			}, calls)

			require.Contains(t, metrics, "kodelet.model.duration")
			duration := metrics["kodelet.model.duration"]
			histogram := duration.Data.(metricdata.Histogram[float64])
			assert.Equal(t, "s", duration.Unit)
			require.Len(t, histogram.DataPoints, 4)
			for _, point := range histogram.DataPoints {
				assert.EqualValues(t, 1, point.Count)
				assert.Positive(t, point.Sum)
			}
		})
	}
}

func TestUserMessageSourceSurvivesCompaction(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "voice")
	ctx := context.Background()
	raw := json.RawMessage(`[{"role":"user","content":"same text"}]`)
	thread.RecordUserMessageSource(ctx, "utterance-1", raw)
	require.NoError(t, thread.ArchiveCompactionLocked(raw, 1, "summary", "summary"))
	thread.RecordUserMessageSource(ctx, "", json.RawMessage(`[{"role":"user","content":"summary"}]`))
	assert.Equal(t, map[string]string{"0": "utterance-1"}, thread.GetMetadata()["delegated_user_sources"])
	current := json.RawMessage(`[{"role":"user","content":"summary"},{"role":"user","content":"same text"}]`)
	thread.RecordUserMessageSource(ctx, "", current)
	assert.Equal(t, map[string]string{"0": "utterance-1"}, thread.GetMetadata()["delegated_user_sources"])
	thread.RecordUserMessageSource(ctx, "utterance-2", current)
	assert.Equal(t, map[string]string{"0": "utterance-1", "1": "utterance-2"}, thread.GetMetadata()["delegated_user_sources"])
	// Replacing an uncommitted checkpoint with typed input must clear its tag.
	thread.RecordUserMessageSource(ctx, "", current)
	assert.Equal(t, map[string]string{"0": "utterance-1"}, thread.GetMetadata()["delegated_user_sources"])
}

func TestThreadMetadata(t *testing.T) {
	var thread Thread
	assert.Equal(t, map[string]any{}, thread.GetMetadata())
	thread.SetMetadataValue("key", "value")
	metadata := thread.GetMetadata()
	require.Equal(t, "value", metadata["key"])
	metadata["key"] = "changed"
	assert.Equal(t, "value", thread.GetMetadata()["key"])

	replacement := map[string]any{"other": "entry"}
	thread.SetMetadata(replacement)
	clear(replacement)
	assert.Equal(t, map[string]any{"other": "entry"}, thread.GetMetadata())
	thread.SetMetadata(nil)
	assert.Equal(t, map[string]any{}, thread.GetMetadata())
}

func TestReplacingLocalEnvironmentClearsState(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "")
	state := &toolState{}
	thread.SetState(state)
	local, ok := thread.GetEnvironment().(agentenv.StateProvider)
	require.True(t, ok)
	assert.Same(t, state, local.State())
	assert.Same(t, state, thread.GetState())

	thread.SetEnvironment(&recordingAgentEnvironment{})
	assert.Nil(t, thread.GetState())
}

func TestBlockConversationFork(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "conversation")

	releaseOuter := thread.BlockConversationFork()
	releaseInner := thread.BlockConversationFork()
	assert.True(t, thread.ConversationForkBlocked())

	releaseInner()
	assert.True(t, thread.ConversationForkBlocked())
	releaseInner()
	assert.True(t, thread.ConversationForkBlocked(), "releasing twice must not lift the outer block")
	releaseOuter()
	assert.False(t, thread.ConversationForkBlocked())
}

type mockConversationStore struct {
	ConversationStore
	saveFunc func(context.Context, convtypes.ConversationRecord) error
}

func (s *mockConversationStore) Save(ctx context.Context, record convtypes.ConversationRecord) error {
	return s.saveFunc(ctx, record)
}

func TestForkConversationPersistsExplicitHierarchy(t *testing.T) {
	for _, asChild := range []bool{false, true} {
		thread := NewThread(llmtypes.Config{}, "parent")
		var saved convtypes.ConversationRecord
		thread.Store = &mockConversationStore{saveFunc: func(_ context.Context, record convtypes.ConversationRecord) error {
			saved = record
			return nil
		}}
		source := convtypes.NewConversationRecord(thread.GetConversationID())
		source.Metadata[convtypes.ParentConversationIDMetadataKey] = "grandparent"
		ctx := convtypes.ContextWithConversationForkAsChild(t.Context(), asChild)
		id, err := thread.ForkConversation(ctx, func(context.Context) (convtypes.ConversationRecord, error) {
			return source, nil
		})
		require.NoError(t, err)
		require.NotEmpty(t, id)
		assert.NotEqual(t, source.ID, id)
		assert.Equal(t, id, saved.ID)
		if asChild {
			assert.Equal(t, source.ID, convtypes.ParentConversationIDFromMetadata(saved.Metadata))
		} else {
			assert.NotContains(t, saved.Metadata, convtypes.ParentConversationIDMetadataKey)
		}
	}
}

func TestForkConversationErrors(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "parent")
	saveErr := errors.New("persistence failed")
	saves := 0
	thread.Store = &mockConversationStore{saveFunc: func(ctx context.Context, record convtypes.ConversationRecord) error {
		assert.Equal(t, t.Context(), ctx)
		assert.NotEqual(t, thread.ConversationID, record.ID)
		saves++
		return saveErr
	}}

	snapshotErr := errors.New("snapshot failed")
	id, err := thread.ForkConversation(t.Context(), func(context.Context) (convtypes.ConversationRecord, error) {
		return convtypes.ConversationRecord{}, snapshotErr
	})
	assert.Same(t, snapshotErr, err)
	assert.Empty(t, id)
	assert.Zero(t, saves)

	id, err = thread.ForkConversation(t.Context(), func(ctx context.Context) (convtypes.ConversationRecord, error) {
		assert.Equal(t, t.Context(), ctx)
		return convtypes.ConversationRecord{ID: thread.ConversationID}, nil
	})
	require.ErrorIs(t, err, saveErr)
	assert.Empty(t, id, "a failed fork must not publish an ID")
	assert.Equal(t, 1, saves)
}

func TestSavePendingUserMessageUnavailable(t *testing.T) {
	for name, thread := range map[string]*Thread{
		"disabled": {Store: &mockConversationStore{}},
		"no store": {Persisted: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := thread.SavePendingUserMessage(t.Context(), nil, func(ctx context.Context) (context.Context, func()) {
				t.Fatal("unavailable checkpoints must not mutate provider state")
				return ctx, nil
			}, "pending")
			require.EqualError(t, err, "conversation persistence is unavailable")
		})
	}
}

func TestAggregateSubagentUsage(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "")
	thread.Usage = &llmtypes.Usage{
		InputTokens:              100,
		OutputTokens:             50,
		CacheCreationInputTokens: 10,
		CacheReadInputTokens:     5,
		InputCost:                0.01,
		OutputCost:               0.005,
		CacheCreationCost:        0.001,
		CacheReadCost:            0.0005,
		CurrentContextWindow:     1000,
		MaxContextWindow:         200000,
	}
	thread.AggregateSubagentUsage(llmtypes.Usage{
		InputTokens:              200,
		OutputTokens:             100,
		CacheCreationInputTokens: 20,
		CacheReadInputTokens:     10,
		InputCost:                0.02,
		OutputCost:               0.01,
		CacheCreationCost:        0.002,
		CacheReadCost:            0.001,
		CurrentContextWindow:     500,
		MaxContextWindow:         100000,
	})

	usage := thread.GetUsage()
	assert.Equal(t, 300, usage.InputTokens)
	assert.Equal(t, 150, usage.OutputTokens)
	assert.Equal(t, 30, usage.CacheCreationInputTokens)
	assert.Equal(t, 15, usage.CacheReadInputTokens)
	assert.InDelta(t, 0.03, usage.InputCost, 0.0001)
	assert.InDelta(t, 0.015, usage.OutputCost, 0.0001)
	assert.InDelta(t, 0.003, usage.CacheCreationCost, 0.0001)
	assert.InDelta(t, 0.0015, usage.CacheReadCost, 0.0001)
	// Subagent usage must not affect the parent's compaction threshold.
	assert.Equal(t, 1000, usage.CurrentContextWindow)
	assert.Equal(t, 200000, usage.MaxContextWindow)
}

func TestConcurrentSubagentUsage(t *testing.T) {
	var thread Thread
	assert.Equal(t, llmtypes.Usage{}, thread.GetUsage())

	const workers = 100
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			thread.AggregateSubagentUsage(llmtypes.Usage{InputTokens: 1, OutputTokens: 2})
			usage := thread.GetUsage()
			assert.Equal(t, 2*usage.InputTokens, usage.OutputTokens)
		})
	}
	wg.Wait()
	assert.Equal(t, llmtypes.Usage{InputTokens: workers, OutputTokens: 2 * workers}, thread.GetUsage())
}

func TestSetStructuredToolResultDropsMachineData(t *testing.T) {
	var thread Thread
	assert.Equal(t, map[string]tooltypes.StructuredToolResult{}, thread.GetStructuredToolResults())
	thread.SetStructuredToolResult("call", tooltypes.StructuredToolResult{
		ToolName: "bash",
		Success:  true,
		Data:     map[string]any{"output": "duplicated machine output"},
	})

	stored := thread.GetStructuredToolResults()["call"]
	assert.Nil(t, stored.Data, "machine data is runner-local and never enters conversation history")
	assert.Equal(t, "bash", stored.ToolName)
	assert.True(t, stored.Success)
}

func TestStructuredToolResultSnapshots(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "")
	results := map[string]tooltypes.StructuredToolResult{
		"first":  {ToolName: "bash", Success: true},
		"second": {ToolName: "read", Error: "missing"},
	}
	thread.SetStructuredToolResults(results)
	snapshot := thread.GetStructuredToolResults()
	assert.Equal(t, results, snapshot)
	delete(results, "first")
	delete(snapshot, "second")
	assert.Len(t, thread.GetStructuredToolResults(), 2, "neither caller owns the thread's map")

	thread.SetStructuredToolResults(nil)
	assert.Equal(t, map[string]tooltypes.StructuredToolResult{}, thread.ToolResults)
}

func TestToolResultChangeTracking(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "conv")
	thread.ResetStructuredToolResults(map[string]tooltypes.StructuredToolResult{"stored": {ToolName: "bash"}})
	assert.Empty(t, thread.PendingToolResultChanges().IDs, "loaded results are already stored")

	thread.SetStructuredToolResult("first", tooltypes.StructuredToolResult{ToolName: "bash", Success: true})
	thread.SetStructuredToolResult("second", tooltypes.StructuredToolResult{ToolName: "read"})
	changes := thread.PendingToolResultChanges()
	assert.Equal(t, map[string]struct{}{"first": {}, "second": {}}, changes.IDs)

	// Only unchanged results can be forgotten when an in-flight save completes.
	updated := tooltypes.StructuredToolResult{ToolName: "bash", Error: "failed"}
	thread.SetStructuredToolResult("first", updated)
	thread.SetStructuredToolResult("later", tooltypes.StructuredToolResult{ToolName: "bash"})
	thread.ForgetToolResultChanges(changes)
	assert.Equal(t, map[string]struct{}{"first": {}, "later": {}}, thread.PendingToolResultChanges().IDs)
	assert.Equal(t, updated, thread.GetStructuredToolResults()["first"])

	thread.SetStructuredToolResults(map[string]tooltypes.StructuredToolResult{"restored": {ToolName: "bash"}})
	assert.Contains(t, thread.PendingToolResultChanges().IDs, "restored")
}

func TestConcurrentStructuredToolResults(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "")
	const workers = 100
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			id := strconv.Itoa(i)
			thread.SetStructuredToolResult(id, tooltypes.StructuredToolResult{ToolName: id})
			assert.Equal(t, id, thread.GetStructuredToolResults()[id].ToolName)
		})
	}
	wg.Wait()
	assert.Len(t, thread.GetStructuredToolResults(), workers)
}

func TestShouldAutoCompact(t *testing.T) {
	var empty Thread
	assert.False(t, empty.ShouldAutoCompact(0.8))

	for _, tt := range []struct {
		name           string
		current, limit int
		ratio          float64
		want           bool
	}{
		{"below threshold", 79, 100, 0.8, false},
		{"at threshold", 160000, 200000, 0.8, true},
		{"above threshold", 81, 100, 0.8, true},
		{"empty window", 0, 100, 0.8, false},
		{"unknown limit", 90, 0, 0.8, false},
		{"small window", 1, 2, 0.5, true},
		{"negative ratio", 90, 100, -0.5, false},
		{"zero ratio", 90, 100, 0, false},
		{"near zero", 100, 100000, 0.0001, true},
		{"near one", 99990, 100000, 0.9999, true},
		{"full window", 100, 100, 1, true},
		{"ratio above one", 150, 100, 1.5, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			thread := NewThread(llmtypes.Config{}, "")
			thread.Usage.CurrentContextWindow = tt.current
			thread.Usage.MaxContextWindow = tt.limit
			assert.Equal(t, tt.want, thread.ShouldAutoCompact(tt.ratio))
		})
	}
}

func TestTryAutoCompact(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "")
	thread.Usage.MaxContextWindow = 100
	calls := 0
	var compactErr error
	compact := func(ctx context.Context) error {
		assert.Equal(t, t.Context(), ctx)
		calls++
		return compactErr
	}

	thread.TryAutoCompact(t.Context(), 0.8, compact)
	assert.Zero(t, calls)
	thread.Usage.CurrentContextWindow = 90
	thread.TryAutoCompact(t.Context(), 0.8, nil)
	thread.TryAutoCompact(t.Context(), 0.8, compact)
	assert.Equal(t, 1, calls)

	compactErr = errors.New("compact failed")
	thread.TryAutoCompact(t.Context(), 0.8, compact)
	assert.Equal(t, 2, calls)
}

func TestCompactRatioOrDefault(t *testing.T) {
	bt := NewThread(llmtypes.Config{CompactRatio: 0.65}, "")

	assert.Equal(t, 0.9, bt.CompactRatioOrDefault(0.9))
	assert.Equal(t, 0.65, bt.CompactRatioOrDefault(0))
	assert.Equal(t, 0.65, bt.CompactRatioOrDefault(-0.1))

	bt.Config.CompactRatio = 0
	assert.Equal(t, llmtypes.DefaultCompactRatio, bt.CompactRatioOrDefault(0))
}

func TestConcurrentContextWindowSnapshots(t *testing.T) {
	recorder, provider := telemetrytest.NewRecorder(t, false)
	tracer := provider.Tracer("test")
	thread := NewThread(llmtypes.Config{}, "conv")
	thread.Usage.CurrentContextWindow = 1
	thread.Usage.MaxContextWindow = 2

	const workers = 50
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			thread.Mu.Lock()
			thread.Usage.CurrentContextWindow = i + 1
			thread.Usage.MaxContextWindow = 2 * (i + 1)
			thread.Mu.Unlock()
		})
		wg.Go(func() {
			assert.True(t, thread.ShouldAutoCompact(0.5))
			_, span := thread.CreateMessageSpan(t.Context(), tracer, "test", llmtypes.MessageOpt{})
			thread.FinalizeMessageSpan(span, nil)
		})
	}
	wg.Wait()

	spans := recorder.Ended()
	require.Len(t, spans, workers)
	for _, span := range spans {
		attrs := attribute.NewSet(slices.Clone(span.Attributes())...)
		current, _ := attrs.Value("context_window.current")
		limit, _ := attrs.Value("context_window.max")
		assert.Positive(t, current.AsInt64())
		assert.Equal(t, 2*current.AsInt64(), limit.AsInt64())
	}
}

func TestPrepareUtilityModeIsolatesParentResources(t *testing.T) {
	parent := &recordingAgentEnvironment{open: true, state: &mockState{}}
	thread := NewThread(llmtypes.Config{Model: "primary", Extensions: "parent extension"}, "helper")
	thread.SetEnvironment(parent)
	thread.SetEnvironmentState(parent.state)
	store := &mockConversationStore{}
	thread.SetStorage(Storage{Conversations: store})
	require.NoError(t, thread.EnablePersistence(t.Context(), true))
	require.True(t, thread.IsPersisted())
	require.NotNil(t, thread.GetConfig().Extensions)

	thread.PrepareUtilityMode(t.Context())
	assert.False(t, thread.IsPersisted())
	assert.Same(t, store, thread.Store)
	assert.Equal(t, "primary", thread.GetConfig().Model)
	assert.Nil(t, thread.GetConfig().Extensions)
	assert.Nil(t, thread.GetState())
	assert.True(t, parent.IsOpen())
	assert.NotNil(t, parent.State())

	helper := thread.GetEnvironment()
	require.IsType(t, &agentenv.UtilityEnvironment{}, helper)
	manifest, err := helper.Open(t.Context(), agentenv.RunSpec{})
	require.NoError(t, err)
	assert.Empty(t, manifest)
	require.NoError(t, helper.Close(t.Context()))
	assert.True(t, parent.IsOpen(), "helper cleanup must not close the parent lease")
}

func TestEnablePersistenceReloadsCurrentConversation(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "first")
	store := &mockConversationStore{}
	thread.SetStorage(Storage{Conversations: store})
	var loaded []string
	thread.LoadConversation = func(ctx context.Context) error {
		assert.Equal(t, t.Context(), ctx)
		loaded = append(loaded, thread.GetConversationID())
		return nil
	}

	assert.False(t, thread.IsPersisted())
	require.NoError(t, thread.EnablePersistence(t.Context(), true))
	assert.True(t, thread.IsPersisted())
	thread.SetConversationID("second")
	require.NoError(t, thread.EnablePersistence(t.Context(), true))
	assert.True(t, thread.IsPersisted())
	assert.Equal(t, []string{"first", "second"}, loaded)

	require.NoError(t, thread.EnablePersistence(t.Context(), false))
	assert.False(t, thread.IsPersisted())
	assert.Len(t, loaded, 2, "disabling must not load the conversation")
	assert.Same(t, store, thread.Store)
}

func TestConcurrentEnablePersistence(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "conv")
	thread.Store = &mockConversationStore{}
	loads := 0
	thread.LoadConversation = func(context.Context) error {
		loads++
		return nil
	}

	const workers = 50
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			assert.NoError(t, thread.EnablePersistence(t.Context(), i%2 == 0))
		})
	}
	wg.Wait()
	assert.Equal(t, workers/2, loads)
}

func TestEnablePersistence_LoadErrorsFailClosed(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-123")
	bt.Store = &mockConversationStore{}
	loadErr := errors.New("database is locked")
	bt.LoadConversation = func(context.Context) error { return loadErr }

	err := bt.EnablePersistence(t.Context(), true)
	require.ErrorIs(t, err, loadErr)
	assert.ErrorContains(t, err, "failed to load conversation conv-123")
	assert.False(t, bt.IsPersisted())

	// Missing records are expected when creating a new conversation.
	loadErr = errors.Wrap(convtypes.ErrConversationNotFound, "conv-123")
	require.NoError(t, bt.EnablePersistence(t.Context(), true))
	assert.True(t, bt.IsPersisted())

	loadErr = context.Canceled
	require.ErrorIs(t, bt.EnablePersistence(t.Context(), true), context.Canceled)
	assert.False(t, bt.IsPersisted())
	require.NoError(t, bt.EnablePersistence(t.Context(), false))
	assert.False(t, bt.IsPersisted())

	loadErr = nil
	require.NoError(t, bt.EnablePersistence(t.Context(), true))
	assert.True(t, bt.IsPersisted(), "a successful retry can enable persistence")
}

func TestEstimateContextWindowFromMessage(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "")
	thread.Usage.CurrentContextWindow = 50000
	thread.EstimateContextWindowFromMessage(strings.Repeat("x", 803))
	assert.Equal(t, 200, thread.GetUsage().CurrentContextWindow)
}

type compactionPublisherThread struct {
	llmtypes.Thread
	save func(context.Context) error
}

func (t *compactionPublisherThread) SaveConversation(ctx context.Context) error { return t.save(ctx) }

type compactionPublisherHandler struct {
	llmtypes.MessageHandler
	handle func(llmtypes.CompactionMarker, bool)
}

func (h *compactionPublisherHandler) HandleCompaction(marker llmtypes.CompactionMarker, before bool) {
	h.handle(marker, before)
}

func TestPublishCompactionIsIndependentOfPersistenceFailureAndCancellation(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "conversation")
	saved, published := 0, 0
	var saveErr error
	provider := &compactionPublisherThread{save: func(ctx context.Context) error {
		require.NoError(t, ctx.Err(), "checkpoint saves must not inherit cancellation")
		saved++
		return saveErr
	}}
	handler := &compactionPublisherHandler{handle: func(marker llmtypes.CompactionMarker, before bool) {
		assert.Positive(t, saved, "a save attempt must precede publication")
		assert.Equal(t, "api", marker.Method)
		assert.Empty(t, marker.Summary)
		assert.True(t, before)
		published++
	}}
	thread.PublishCompaction(t.Context(), provider, handler, "", true)
	assert.Zero(t, saved)
	thread.Mu.Lock()
	err := thread.ArchiveCompactionLocked(json.RawMessage(`[{"role":"user","content":"original"}]`), 1, "api", "must not expose")
	thread.Mu.Unlock()
	require.NoError(t, err)
	markerID := thread.CompactionMarkerID()
	require.NotEmpty(t, markerID)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	saveErr = errors.New("disk failure")
	thread.PublishCompaction(ctx, provider, handler, "", true)
	assert.Equal(t, 1, published, "installed compaction must be announced even if persistence fails")
	saveErr = nil
	thread.PublishCompaction(t.Context(), provider, handler, markerID, true)
	assert.Equal(t, 1, saved)
	assert.Equal(t, 1, published)
	thread.PublishCompaction(t.Context(), provider, handler, "", true)
	assert.Equal(t, 2, saved)
	assert.Equal(t, 2, published)
	copy := thread.GetCompactionHistory()
	copy.ActiveDisplayStart = 99
	assert.Equal(t, 1, thread.GetCompactionHistory().ActiveDisplayStart)
}

func TestFinalizeSwapContextLocked(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "")
	thread.SetState(&mockState{})
	thread.ToolResults["call"] = tooltypes.StructuredToolResult{ToolName: "bash"}
	thread.Usage.CurrentContextWindow = 50000

	thread.Mu.Lock()
	thread.FinalizeSwapContextLocked("short summary")
	thread.Mu.Unlock()
	assert.Equal(t, 100, thread.GetUsage().CurrentContextWindow, "short summaries use the minimum estimate")
	assert.Contains(t, thread.GetStructuredToolResults(), "call")

	thread.SetState(nil)
	thread.Usage = nil
	thread.Mu.Lock()
	thread.FinalizeSwapContextLocked("ignored")
	thread.Mu.Unlock()
	assert.Nil(t, thread.Usage)
	assert.Contains(t, thread.GetStructuredToolResults(), "call")
}
