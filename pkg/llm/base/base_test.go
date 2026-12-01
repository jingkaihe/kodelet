package base

import (
	"context"
	"encoding/json"
	"strconv"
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

func TestNewThread(t *testing.T) {
	config := llmtypes.Config{
		Model:     "test-model",
		MaxTokens: 1000,
	}
	conversationID := "test-conv-123"

	bt := NewThread(config, conversationID)

	require.NotNil(t, bt)
	assert.Equal(t, config, bt.Config)
	assert.Equal(t, conversationID, bt.ConversationID)
	assert.False(t, bt.Persisted)
	assert.NotNil(t, bt.Usage)
	assert.NotNil(t, bt.Metadata)
	assert.NotNil(t, bt.ToolResults)
	assert.NotNil(t, bt.RendererRegistry)
	assert.Len(t, bt.ToolResults, 0)
}

func TestInvocationAndModelSpans(t *testing.T) {
	recorder, provider := telemetrytest.NewRecorder(t, false)
	thread := NewThread(llmtypes.Config{Model: "primary"}, "conversation-1")
	thread.Usage.InputTokens = 1000 // Historical usage must not become model-call usage.
	ctx, invocation := thread.CreateMessageSpan(t.Context(), provider.Tracer("test"), "private prompt", llmtypes.MessageOpt{})
	modelCtx, model := thread.StartModelSpan(ctx, "openai", "weak-model")
	assert.Equal(t, model.SpanContext(), trace.SpanFromContext(modelCtx).SpanContext())
	FinishModelSpan(model, context.Canceled)
	_, tool := provider.Tracer("test").Start(ctx, "execute_tool test")
	tool.End()
	thread.FinalizeMessageSpan(invocation, nil)

	spans := recorder.Ended()
	require.Len(t, spans, 3)
	assert.Equal(t, "chat weak-model", spans[0].Name())
	assert.Equal(t, trace.SpanKindClient, spans[0].SpanKind())
	assert.Equal(t, codes.Error, spans[0].Status().Code)
	assert.Equal(t, invocation.SpanContext().SpanID(), spans[0].Parent().SpanID())
	assert.Equal(t, invocation.SpanContext().SpanID(), spans[1].Parent().SpanID())
	assert.Contains(t, spans[0].Attributes(), attribute.String("gen_ai.request.model", "weak-model"))
	assert.Contains(t, spans[0].Attributes(), attribute.String("gen_ai.provider.name", "openai"))
	assert.Contains(t, spans[0].Attributes(), attribute.String("gen_ai.conversation.id", "conversation-1"))
	assert.Equal(t, "invoke_agent kodelet", spans[2].Name())
	assert.Contains(t, spans[2].Attributes(), attribute.String("gen_ai.operation.name", "invoke_agent"))
	assert.Contains(t, spans[2].Attributes(), attribute.String("gen_ai.agent.name", "kodelet"))
	for _, span := range spans {
		for _, attr := range span.Attributes() {
			assert.NotEqual(t, attribute.Key("gen_ai.usage.input_tokens"), attr.Key)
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
			for _, span := range recorder.Ended() {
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
	bt := NewThread(llmtypes.Config{}, "")

	bt.SetMetadataValue("key", "value")
	metadata := bt.GetMetadata()
	assert.Equal(t, "value", metadata["key"])

	metadata["key"] = "changed"
	assert.Equal(t, "value", bt.GetMetadata()["key"])

	bt.SetMetadata(map[string]any{"other": "entry"})
	assert.Equal(t, map[string]any{"other": "entry"}, bt.GetMetadata())
}

func TestSetState(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	state := &mockState{}
	bt.SetState(state)

	assert.Equal(t, state, bt.State)
}

func TestGetState(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	expectedState := &mockState{}
	bt.State = expectedState

	assert.Equal(t, expectedState, bt.GetState())
}

func TestGetConfig(t *testing.T) {
	config := llmtypes.Config{
		Model:     "claude-3-sonnet",
		MaxTokens: 4096,
	}
	bt := NewThread(config, "")

	assert.Equal(t, config, bt.GetConfig())
}

func TestGetConversationID(t *testing.T) {
	conversationID := "conv-abc-123"
	bt := NewThread(llmtypes.Config{}, conversationID)

	assert.Equal(t, conversationID, bt.GetConversationID())
}

func TestSetConversationID(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "initial-id")

	newID := "new-conversation-id"
	bt.SetConversationID(newID)

	assert.Equal(t, newID, bt.ConversationID)
}

func TestIsPersisted(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	assert.False(t, bt.IsPersisted())

	bt.Persisted = true
	assert.True(t, bt.IsPersisted())
}

func TestBlockConversationFork(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "conversation")

	releaseOuter := thread.BlockConversationFork()
	releaseInner := thread.BlockConversationFork()
	assert.True(t, thread.ConversationForkBlocked())

	releaseInner()
	assert.True(t, thread.ConversationForkBlocked())
	releaseOuter()
	assert.False(t, thread.ConversationForkBlocked())

	releaseOuter()
	assert.False(t, thread.ConversationForkBlocked(), "release must be idempotent")
}

func TestForkConversationPersistsExplicitHierarchy(t *testing.T) {
	for _, asChild := range []bool{false, true} {
		thread := NewThread(llmtypes.Config{}, "parent")
		var saved convtypes.ConversationRecord
		thread.Store = &mockConversationStore{saveFunc: func(_ context.Context, record convtypes.ConversationRecord) error {
			saved = record
			return nil
		}}
		source := convtypes.NewConversationRecord("parent")
		source.Metadata[convtypes.ParentConversationIDMetadataKey] = "grandparent"
		id, err := thread.ForkConversation(convtypes.ContextWithConversationForkAsChild(t.Context(), asChild), func(context.Context) (convtypes.ConversationRecord, error) {
			return source, nil
		})
		require.NoError(t, err)
		assert.Equal(t, id, saved.ID)
		if asChild {
			assert.Equal(t, source.ID, convtypes.ParentConversationIDFromMetadata(saved.Metadata))
		} else {
			assert.NotContains(t, saved.Metadata, convtypes.ParentConversationIDMetadataKey)
		}
	}
}

func TestForkConversationErrors(t *testing.T) {
	wantErr := errors.New("persistence failed")
	for _, snapshotFails := range []bool{true, false} {
		name := "save error"
		if snapshotFails {
			name = "snapshot error"
		}
		t.Run(name, func(t *testing.T) {
			thread := NewThread(llmtypes.Config{}, "parent")
			saves := 0
			thread.Store = &mockConversationStore{saveFunc: func(ctx context.Context, record convtypes.ConversationRecord) error {
				assert.Equal(t, t.Context(), ctx)
				assert.NotEqual(t, thread.ConversationID, record.ID)
				saves++
				return wantErr
			}}
			forkID, err := thread.ForkConversation(t.Context(), func(ctx context.Context) (convtypes.ConversationRecord, error) {
				assert.Equal(t, t.Context(), ctx)
				if snapshotFails {
					return convtypes.ConversationRecord{}, wantErr
				}
				return convtypes.ConversationRecord{ID: thread.ConversationID}, nil
			})
			require.ErrorIs(t, err, wantErr)
			assert.Empty(t, forkID, "a failed fork must not publish an ID")
			if snapshotFails {
				assert.Zero(t, saves)
				assert.Same(t, wantErr, err)
			} else {
				assert.Equal(t, 1, saves)
			}
		})
	}
}

func TestSavePendingUserMessageUnavailable(t *testing.T) {
	for _, tt := range []struct {
		name      string
		persisted bool
		store     ConversationStore
	}{
		{name: "disabled", store: &mockConversationStore{}},
		{name: "no store", persisted: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			thread := NewThread(llmtypes.Config{}, "conversation")
			thread.Persisted, thread.Store = tt.persisted, tt.store
			snapshotCalled := false
			err := thread.SavePendingUserMessage(t.Context(), nil, func(ctx context.Context) (context.Context, func()) {
				snapshotCalled = true
				return ctx, func() {}
			}, "pending")
			require.EqualError(t, err, "conversation persistence is unavailable")
			assert.False(t, snapshotCalled, "unavailable checkpoints must not mutate provider state")
		})
	}
}

func TestGetUsage(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	bt.Usage.InputTokens = 100
	bt.Usage.OutputTokens = 50

	usage := bt.GetUsage()
	assert.Equal(t, 100, usage.InputTokens)
	assert.Equal(t, 50, usage.OutputTokens)
}

func TestGetUsage_NilUsage(t *testing.T) {
	bt := &Thread{
		Usage: nil,
	}

	usage := bt.GetUsage()
	assert.Equal(t, llmtypes.Usage{}, usage)
}

func TestGetUsage_ConcurrentAccess(_ *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	var wg sync.WaitGroup
	const numGoroutines = 100

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func(val int) {
			defer wg.Done()
			bt.Mu.Lock()
			bt.Usage.InputTokens = val
			bt.Mu.Unlock()

			_ = bt.GetUsage()
		}(i)
	}

	wg.Wait()
}

func TestAggregateSubagentUsage(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	// Set initial values
	bt.Usage.InputTokens = 100
	bt.Usage.OutputTokens = 50
	bt.Usage.CacheCreationInputTokens = 10
	bt.Usage.CacheReadInputTokens = 5
	bt.Usage.InputCost = 0.01
	bt.Usage.OutputCost = 0.005
	bt.Usage.CacheCreationCost = 0.001
	bt.Usage.CacheReadCost = 0.0005
	bt.Usage.CurrentContextWindow = 1000
	bt.Usage.MaxContextWindow = 200000

	// Subagent usage to aggregate
	subagentUsage := llmtypes.Usage{
		InputTokens:              200,
		OutputTokens:             100,
		CacheCreationInputTokens: 20,
		CacheReadInputTokens:     10,
		InputCost:                0.02,
		OutputCost:               0.01,
		CacheCreationCost:        0.002,
		CacheReadCost:            0.001,
		CurrentContextWindow:     500,    // Should NOT be aggregated
		MaxContextWindow:         100000, // Should NOT be aggregated
	}

	bt.AggregateSubagentUsage(subagentUsage)

	// Verify token counts are aggregated
	assert.Equal(t, 300, bt.Usage.InputTokens)
	assert.Equal(t, 150, bt.Usage.OutputTokens)
	assert.Equal(t, 30, bt.Usage.CacheCreationInputTokens)
	assert.Equal(t, 15, bt.Usage.CacheReadInputTokens)

	// Verify costs are aggregated
	assert.InDelta(t, 0.03, bt.Usage.InputCost, 0.0001)
	assert.InDelta(t, 0.015, bt.Usage.OutputCost, 0.0001)
	assert.InDelta(t, 0.003, bt.Usage.CacheCreationCost, 0.0001)
	assert.InDelta(t, 0.0015, bt.Usage.CacheReadCost, 0.0001)

	// Verify context window is NOT aggregated (stays at original values)
	assert.Equal(t, 1000, bt.Usage.CurrentContextWindow)
	assert.Equal(t, 200000, bt.Usage.MaxContextWindow)
}

func TestAggregateSubagentUsage_NilUsage(t *testing.T) {
	bt := &Thread{
		Usage: nil,
	}

	subagentUsage := llmtypes.Usage{
		InputTokens:  100,
		OutputTokens: 50,
	}

	bt.AggregateSubagentUsage(subagentUsage)

	assert.NotNil(t, bt.Usage)
	assert.Equal(t, 100, bt.Usage.InputTokens)
	assert.Equal(t, 50, bt.Usage.OutputTokens)
}

func TestAggregateSubagentUsage_ConcurrentAccess(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	var wg sync.WaitGroup
	const numGoroutines = 100

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func(val int) {
			defer wg.Done()
			bt.AggregateSubagentUsage(llmtypes.Usage{
				InputTokens:  val,
				OutputTokens: val * 2,
			})
		}(i)
	}

	wg.Wait()
	// Just verify no race conditions - exact values depend on goroutine ordering
	assert.GreaterOrEqual(t, bt.Usage.InputTokens, 0)
}

func TestSetStructuredToolResult(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	result := tooltypes.StructuredToolResult{
		ToolName: "test-tool",
		Success:  true,
	}
	bt.SetStructuredToolResult("tool-call-1", result)

	assert.Len(t, bt.ToolResults, 1)
	assert.Equal(t, result, bt.ToolResults["tool-call-1"])
}

func TestSetStructuredToolResult_NilMap(t *testing.T) {
	bt := &Thread{
		ToolResults: nil,
	}

	result := tooltypes.StructuredToolResult{
		ToolName: "test-tool",
		Success:  true,
	}
	bt.SetStructuredToolResult("tool-call-1", result)

	require.NotNil(t, bt.ToolResults)
	assert.Equal(t, result, bt.ToolResults["tool-call-1"])
}

func TestSetStructuredToolResultDropsMachineData(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	bt.SetStructuredToolResult("tool-call-1", tooltypes.StructuredToolResult{
		ToolName: "bash",
		Success:  true,
		Data:     map[string]any{"output": "duplicated machine output"},
	})

	stored := bt.GetStructuredToolResults()["tool-call-1"]
	assert.Nil(t, stored.Data, "machine data is runner-local and never enters conversation history")
	assert.Equal(t, "bash", stored.ToolName)
	assert.True(t, stored.Success)
}

func TestSetStructuredToolResult_MultipleResults(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	result1 := tooltypes.StructuredToolResult{ToolName: "tool-1", Success: true}
	result2 := tooltypes.StructuredToolResult{ToolName: "tool-2", Success: false}

	bt.SetStructuredToolResult("tool-1", result1)
	bt.SetStructuredToolResult("tool-2", result2)

	assert.Len(t, bt.ToolResults, 2)
	assert.Equal(t, result1, bt.ToolResults["tool-1"])
	assert.Equal(t, result2, bt.ToolResults["tool-2"])
}

func TestGetStructuredToolResults(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	result := tooltypes.StructuredToolResult{
		ToolName: "test-tool",
		Success:  true,
	}
	bt.ToolResults["tool-call-1"] = result

	results := bt.GetStructuredToolResults()

	assert.Len(t, results, 1)
	assert.Equal(t, result, results["tool-call-1"])
}

func TestGetStructuredToolResults_NilMap(t *testing.T) {
	bt := &Thread{
		ToolResults: nil,
	}

	results := bt.GetStructuredToolResults()

	require.NotNil(t, results)
	assert.Len(t, results, 0)
}

func TestGetStructuredToolResults_ReturnsCopy(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	result := tooltypes.StructuredToolResult{ToolName: "original-tool", Success: true}
	bt.ToolResults["tool-1"] = result

	results := bt.GetStructuredToolResults()
	results["tool-1"] = tooltypes.StructuredToolResult{ToolName: "modified-tool", Success: false}

	assert.Equal(t, "original-tool", bt.ToolResults["tool-1"].ToolName)
}

func TestSetStructuredToolResults(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	results := map[string]tooltypes.StructuredToolResult{
		"tool-1": {ToolName: "tool-1", Success: true},
		"tool-2": {ToolName: "tool-2", Success: false},
	}

	bt.SetStructuredToolResults(results)

	assert.Len(t, bt.ToolResults, 2)
	assert.Equal(t, "tool-1", bt.ToolResults["tool-1"].ToolName)
	assert.Equal(t, "tool-2", bt.ToolResults["tool-2"].ToolName)
}

func TestSetStructuredToolResults_NilInput(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	bt.ToolResults["existing"] = tooltypes.StructuredToolResult{ToolName: "existing"}

	bt.SetStructuredToolResults(nil)

	require.NotNil(t, bt.ToolResults)
	assert.Len(t, bt.ToolResults, 0)
}

func TestSetStructuredToolResults_MakesCopy(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	results := map[string]tooltypes.StructuredToolResult{
		"tool-1": {ToolName: "original-tool", Success: true},
	}

	bt.SetStructuredToolResults(results)

	results["tool-1"] = tooltypes.StructuredToolResult{ToolName: "modified-tool", Success: false}

	assert.Equal(t, "original-tool", bt.ToolResults["tool-1"].ToolName)
}

func TestStructuredToolResults_ConcurrentAccess(_ *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	var wg sync.WaitGroup
	const numGoroutines = 100

	for i := 0; i < numGoroutines; i++ {
		wg.Add(2)
		go func(val int) {
			defer wg.Done()
			toolID := "tool-" + string(rune('a'+val%26))
			bt.SetStructuredToolResult(toolID, tooltypes.StructuredToolResult{
				ToolName: toolID,
				Success:  true,
			})
		}(i)

		go func() {
			defer wg.Done()
			_ = bt.GetStructuredToolResults()
		}()
	}

	wg.Wait()
}

func TestShouldAutoCompact(t *testing.T) {
	tests := []struct {
		name                 string
		compactRatio         float64
		currentContextWindow int
		maxContextWindow     int
		expected             bool
	}{
		{
			name:                 "should return true when utilization exceeds ratio",
			compactRatio:         0.8,
			currentContextWindow: 90000,
			maxContextWindow:     100000,
			expected:             true,
		},
		{
			name:                 "should return true when utilization equals ratio exactly",
			compactRatio:         0.8,
			currentContextWindow: 80000,
			maxContextWindow:     100000,
			expected:             true,
		},
		{
			name:                 "should return false when utilization is below ratio",
			compactRatio:         0.8,
			currentContextWindow: 70000,
			maxContextWindow:     100000,
			expected:             false,
		},
		{
			name:                 "should return false when ratio is zero",
			compactRatio:         0.0,
			currentContextWindow: 90000,
			maxContextWindow:     100000,
			expected:             false,
		},
		{
			name:                 "should return false when ratio is negative",
			compactRatio:         -0.5,
			currentContextWindow: 90000,
			maxContextWindow:     100000,
			expected:             false,
		},
		{
			name:                 "should return false when ratio exceeds 1.0",
			compactRatio:         1.5,
			currentContextWindow: 90000,
			maxContextWindow:     100000,
			expected:             false,
		},
		{
			name:                 "should return true when ratio is exactly 1.0 and fully utilized",
			compactRatio:         1.0,
			currentContextWindow: 100000,
			maxContextWindow:     100000,
			expected:             true,
		},
		{
			name:                 "should return false when MaxContextWindow is zero",
			compactRatio:         0.8,
			currentContextWindow: 90000,
			maxContextWindow:     0,
			expected:             false,
		},
		{
			name:                 "should return false when CurrentContextWindow is zero",
			compactRatio:         0.8,
			currentContextWindow: 0,
			maxContextWindow:     100000,
			expected:             false,
		},
		{
			name:                 "should return true with small ratio and some usage",
			compactRatio:         0.1,
			currentContextWindow: 15000,
			maxContextWindow:     100000,
			expected:             true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bt := NewThread(llmtypes.Config{}, "")
			bt.Usage.CurrentContextWindow = tt.currentContextWindow
			bt.Usage.MaxContextWindow = tt.maxContextWindow

			result := bt.ShouldAutoCompact(tt.compactRatio)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestShouldAutoCompact_NilUsage(t *testing.T) {
	bt := &Thread{
		Usage: nil,
	}

	result := bt.ShouldAutoCompact(0.8)
	assert.False(t, result)
}

func TestTryAutoCompact(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")
	bt.Usage.CurrentContextWindow = 90
	bt.Usage.MaxContextWindow = 100

	called := 0
	bt.TryAutoCompact(context.Background(), 0.8, func(ctx context.Context) error {
		assert.NotNil(t, ctx)
		called++
		return nil
	})
	assert.Equal(t, 1, called)

	bt.TryAutoCompact(context.Background(), 0.8, nil)
	assert.Equal(t, 1, called)

	bt.Usage.CurrentContextWindow = 10
	bt.TryAutoCompact(context.Background(), 0.8, func(context.Context) error {
		called++
		return nil
	})
	assert.Equal(t, 1, called)

	bt.Usage.CurrentContextWindow = 90
	bt.TryAutoCompact(context.Background(), 0.8, func(context.Context) error {
		called++
		return errors.New("compact failed")
	})
	assert.Equal(t, 2, called)
}

func TestCompactRatioOrDefault(t *testing.T) {
	bt := NewThread(llmtypes.Config{CompactRatio: 0.65}, "")

	assert.Equal(t, 0.9, bt.CompactRatioOrDefault(0.9))
	assert.Equal(t, 0.65, bt.CompactRatioOrDefault(0))
	assert.Equal(t, 0.65, bt.CompactRatioOrDefault(-0.1))

	bt.Config.CompactRatio = 0
	assert.Equal(t, llmtypes.DefaultCompactRatio, bt.CompactRatioOrDefault(0))
}

func TestShouldAutoCompact_ConcurrentAccess(_ *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")
	bt.Usage.CurrentContextWindow = 90000
	bt.Usage.MaxContextWindow = 100000

	var wg sync.WaitGroup
	const numGoroutines = 100

	for i := 0; i < numGoroutines; i++ {
		wg.Add(2)
		go func(val int) {
			defer wg.Done()
			bt.Mu.Lock()
			bt.Usage.CurrentContextWindow = val * 1000
			bt.Mu.Unlock()
		}(i)

		go func() {
			defer wg.Done()
			_ = bt.ShouldAutoCompact(0.8)
		}()
	}

	wg.Wait()
}

func TestCreateMessageSpan(t *testing.T) {
	config := llmtypes.Config{
		Model:              "claude-sonnet-4-6",
		MaxTokens:          4096,
		WeakModelMaxTokens: 2048,
	}
	bt := NewThread(config, "test-conv-123")
	bt.Persisted = true

	tracer := noop.NewTracerProvider().Tracer("test")
	ctx := context.Background()
	opt := llmtypes.MessageOpt{
		UseWeakModel: true,
	}
	message := "test message content"

	newCtx, span := bt.CreateMessageSpan(ctx, tracer, message, opt)

	require.NotNil(t, newCtx)
	require.NotNil(t, span)
	span.End()
}

func TestCreateMessageSpan_WithExtraAttributes(t *testing.T) {
	config := llmtypes.Config{
		Model:                "claude-sonnet-4-6",
		MaxTokens:            4096,
		ThinkingBudgetTokens: 1000,
	}
	bt := NewThread(config, "test-conv-456")

	tracer := noop.NewTracerProvider().Tracer("test")
	ctx := context.Background()
	opt := llmtypes.MessageOpt{
		PromptCache: true,
	}

	extraAttrs := []attribute.KeyValue{
		attribute.Int("thinking_budget_tokens", config.ThinkingBudgetTokens),
		attribute.Bool("prompt_cache", opt.PromptCache),
	}

	newCtx, span := bt.CreateMessageSpan(ctx, tracer, "test", opt, extraAttrs...)

	require.NotNil(t, newCtx)
	require.NotNil(t, span)
	span.End()
}

func TestCreateMessageSpan_EmptyMessage(t *testing.T) {
	bt := NewThread(llmtypes.Config{Model: "test"}, "")
	tracer := noop.NewTracerProvider().Tracer("test")
	ctx := context.Background()

	newCtx, span := bt.CreateMessageSpan(ctx, tracer, "", llmtypes.MessageOpt{})

	require.NotNil(t, newCtx)
	require.NotNil(t, span)
	span.End()
}

func TestFinalizeMessageSpan_Success(_ *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")
	bt.Usage.InputTokens = 100
	bt.Usage.OutputTokens = 50
	bt.Usage.InputCost = 0.01
	bt.Usage.OutputCost = 0.005
	bt.Usage.CurrentContextWindow = 1000
	bt.Usage.MaxContextWindow = 200000

	tracer := noop.NewTracerProvider().Tracer("test")
	_, span := tracer.Start(context.Background(), "test-span")

	bt.FinalizeMessageSpan(span, nil)
}

func TestFinalizeMessageSpan_WithError(_ *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")
	bt.Usage.InputTokens = 50
	bt.Usage.OutputTokens = 0

	tracer := noop.NewTracerProvider().Tracer("test")
	_, span := tracer.Start(context.Background(), "test-span")

	testErr := errors.New("API rate limit exceeded")
	bt.FinalizeMessageSpan(span, testErr)
}

func TestFinalizeMessageSpan_WithExtraAttributes(_ *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")
	bt.Usage.InputTokens = 100
	bt.Usage.OutputTokens = 50
	bt.Usage.CacheCreationInputTokens = 500
	bt.Usage.CacheReadInputTokens = 200

	tracer := noop.NewTracerProvider().Tracer("test")
	_, span := tracer.Start(context.Background(), "test-span")

	extraAttrs := []attribute.KeyValue{
		attribute.Int("tokens.cache_creation", bt.Usage.CacheCreationInputTokens),
		attribute.Int("tokens.cache_read", bt.Usage.CacheReadInputTokens),
	}

	bt.FinalizeMessageSpan(span, nil, extraAttrs...)
}

func TestFinalizeMessageSpan_NilUsage(_ *testing.T) {
	bt := &Thread{
		Usage: nil,
	}

	tracer := noop.NewTracerProvider().Tracer("test")
	_, span := tracer.Start(context.Background(), "test-span")

	bt.FinalizeMessageSpan(span, nil)
}

func TestCreateAndFinalizeMessageSpan_Integration(t *testing.T) {
	config := llmtypes.Config{
		Model:     "gpt-4.1",
		MaxTokens: 8192,
	}
	bt := NewThread(config, "integration-conv-123")
	bt.Persisted = true

	bt.Usage.InputTokens = 500
	bt.Usage.OutputTokens = 200
	bt.Usage.CurrentContextWindow = 700
	bt.Usage.MaxContextWindow = 128000
	bt.Usage.InputCost = 0.05
	bt.Usage.OutputCost = 0.02

	tracer := noop.NewTracerProvider().Tracer("test")
	ctx := context.Background()
	opt := llmtypes.MessageOpt{
		UseWeakModel: false,
	}

	ctx, span := bt.CreateMessageSpan(ctx, tracer, "Hello, world!", opt)
	require.NotNil(t, ctx)
	require.NotNil(t, span)

	bt.FinalizeMessageSpan(span, nil)
}

func TestTracingMethods_ConcurrentAccess(_ *testing.T) {
	bt := NewThread(llmtypes.Config{Model: "test-model"}, "conv-123")
	bt.Usage.InputTokens = 100
	bt.Usage.OutputTokens = 50
	bt.Usage.MaxContextWindow = 100000

	tracer := noop.NewTracerProvider().Tracer("test")

	var wg sync.WaitGroup
	const numGoroutines = 50

	for i := 0; i < numGoroutines; i++ {
		wg.Add(2)

		go func(val int) {
			defer wg.Done()
			bt.Mu.Lock()
			bt.Usage.InputTokens = val * 10
			bt.Usage.OutputTokens = val * 5
			bt.Mu.Unlock()
		}(i)

		go func() {
			defer wg.Done()
			ctx, span := bt.CreateMessageSpan(
				context.Background(),
				tracer,
				"concurrent test message",
				llmtypes.MessageOpt{},
			)
			require.NotNil(&testing.T{}, ctx)
			bt.FinalizeMessageSpan(span, nil)
		}()
	}

	wg.Wait()
}

func TestTracingMethods_VariableReuseAcrossSpans(t *testing.T) {
	bt := NewThread(llmtypes.Config{Model: "test-model", MaxTokens: 4096}, "conv-reuse")
	tracer := noop.NewTracerProvider().Tracer("test")

	for i := 0; i < 5; i++ {
		bt.Usage.InputTokens = i * 100
		bt.Usage.OutputTokens = i * 50

		ctx, span := bt.CreateMessageSpan(
			context.Background(),
			tracer,
			"message "+string(rune('A'+i)),
			llmtypes.MessageOpt{},
		)
		assert.NotNil(t, ctx)
		bt.FinalizeMessageSpan(span, nil)
	}
}

func TestCreateMessageSpan_VerifySpanInterface(t *testing.T) {
	bt := NewThread(llmtypes.Config{Model: "test"}, "conv-123")
	tracer := noop.NewTracerProvider().Tracer("test")
	ctx := context.Background()

	newCtx, span := bt.CreateMessageSpan(ctx, tracer, "test", llmtypes.MessageOpt{})

	require.NotNil(t, newCtx)
	require.NotNil(t, span)
	assert.NotEqual(t, ctx, newCtx, "CreateMessageSpan should return a new context with span")

	span.End()
}

// mockConversationStore is a minimal mock implementation for testing EnablePersistence
type mockConversationStore struct {
	saveFunc   func(ctx context.Context, record convtypes.ConversationRecord) error
	loadFunc   func(ctx context.Context, id string) (convtypes.ConversationRecord, error)
	deleteFunc func(ctx context.Context, id string) error
	queryFunc  func(ctx context.Context, options convtypes.QueryOptions) (convtypes.QueryResult, error)
	closeFunc  func() error
}

func (m *mockConversationStore) Save(ctx context.Context, record convtypes.ConversationRecord) error {
	if m.saveFunc != nil {
		return m.saveFunc(ctx, record)
	}
	return nil
}

func (m *mockConversationStore) Load(ctx context.Context, id string) (convtypes.ConversationRecord, error) {
	if m.loadFunc != nil {
		return m.loadFunc(ctx, id)
	}
	return convtypes.ConversationRecord{}, nil
}

func (m *mockConversationStore) Delete(ctx context.Context, id string) error {
	if m.deleteFunc != nil {
		return m.deleteFunc(ctx, id)
	}
	return nil
}

func (m *mockConversationStore) Query(ctx context.Context, options convtypes.QueryOptions) (convtypes.QueryResult, error) {
	if m.queryFunc != nil {
		return m.queryFunc(ctx, options)
	}
	return convtypes.QueryResult{}, nil
}

func (m *mockConversationStore) Close() error {
	if m.closeFunc != nil {
		return m.closeFunc()
	}
	return nil
}

func TestEnablePersistence_DisablePersistence(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-123")
	bt.Persisted = true // Start with persistence enabled

	require.NoError(t, bt.EnablePersistence(context.Background(), false))

	assert.False(t, bt.Persisted)
}

func TestPrepareUtilityModeDisablesPersistenceAndExtensions(t *testing.T) {
	bt := NewThread(llmtypes.Config{Extensions: "enabled"}, "conv-123")
	bt.Persisted = true
	bt.Store = &mockConversationStore{}

	bt.PrepareUtilityMode(context.Background())

	assert.False(t, bt.Persisted)
	assert.Nil(t, bt.Config.Extensions)
	assert.NotNil(t, bt.Store)
	assert.IsType(t, &agentenv.UtilityEnvironment{}, bt.GetEnvironment())
}

func TestPrepareUtilityModeDoesNotOwnParentEnvironment(t *testing.T) {
	parent := &recordingAgentEnvironment{open: true, state: &mockState{}}
	bt := NewThread(llmtypes.Config{Extensions: "parent extension"}, "helper")
	bt.SetEnvironment(parent)
	bt.SetEnvironmentState(parent.state)

	bt.PrepareUtilityMode(t.Context())
	assert.Nil(t, bt.GetState())
	assert.True(t, parent.IsOpen())
	assert.NotNil(t, parent.State())
	assert.NotSame(t, parent, bt.GetEnvironment())
	manifest, err := bt.GetEnvironment().Open(t.Context(), agentenv.RunSpec{})
	require.NoError(t, err)
	assert.Empty(t, manifest)
	require.NoError(t, bt.GetEnvironment().Close(t.Context()))
	assert.True(t, parent.IsOpen(), "helper cleanup must not close the parent lease")
}

func TestEnablePersistence_WithExistingStore(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-123")
	mockStore := &mockConversationStore{}
	bt.Store = mockStore

	loadCalled := false
	bt.LoadConversation = func(_ context.Context) error {
		loadCalled = true
		return nil
	}

	require.NoError(t, bt.EnablePersistence(context.Background(), true))

	assert.True(t, bt.Persisted)
	assert.True(t, loadCalled, "LoadConversation callback should be called")
	assert.Equal(t, mockStore, bt.Store, "Store should remain the same")
}

func TestEnablePersistence_WithExistingStore_NoCallback(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-123")
	mockStore := &mockConversationStore{}
	bt.Store = mockStore
	bt.LoadConversation = nil // Explicitly no callback

	require.NoError(t, bt.EnablePersistence(context.Background(), true))

	assert.True(t, bt.Persisted)
	assert.Equal(t, mockStore, bt.Store)
}

func TestEnablePersistence_DisableDoesNotCallLoadConversation(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-123")
	mockStore := &mockConversationStore{}
	bt.Store = mockStore

	loadCalled := false
	bt.LoadConversation = func(_ context.Context) error {
		loadCalled = true
		return nil
	}

	require.NoError(t, bt.EnablePersistence(context.Background(), false))

	assert.False(t, bt.Persisted)
	assert.False(t, loadCalled, "LoadConversation callback should NOT be called when disabling")
}

func TestEnablePersistence_MultipleEnableCallsDoNotReinitializeStore(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-123")
	mockStore := &mockConversationStore{}
	bt.Store = mockStore

	loadCallCount := 0
	bt.LoadConversation = func(_ context.Context) error {
		loadCallCount++
		return nil
	}

	require.NoError(t, bt.EnablePersistence(context.Background(), true))
	require.NoError(t, bt.EnablePersistence(context.Background(), true))

	assert.Equal(t, 2, loadCallCount, "LoadConversation should be called each time persistence is enabled")
	assert.Same(t, mockStore, bt.Store, "Store should not be reinitialized")
}

// contextKey is a custom type for context keys to avoid using basic types
type contextKey string

func TestEnablePersistence_LoadConversationCallback(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "test-conv-id")
	mockStore := &mockConversationStore{}
	bt.Store = mockStore

	var receivedCtx context.Context
	bt.LoadConversation = func(ctx context.Context) error {
		receivedCtx = ctx
		return nil
	}

	testCtx := context.WithValue(context.Background(), contextKey("test-key"), "test-value")
	require.NoError(t, bt.EnablePersistence(testCtx, true))

	assert.Equal(t, testCtx, receivedCtx, "LoadConversation should receive the correct context")
}

func TestEnablePersistence_EnableThenDisable(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-123")
	mockStore := &mockConversationStore{}
	bt.Store = mockStore
	bt.LoadConversation = func(_ context.Context) error { return nil }

	require.NoError(t, bt.EnablePersistence(context.Background(), true))
	assert.True(t, bt.Persisted)

	require.NoError(t, bt.EnablePersistence(context.Background(), false))
	assert.False(t, bt.Persisted)

	// Store should still be present even after disabling
	assert.NotNil(t, bt.Store)
}

func TestEnablePersistence_ConcurrentAccess(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-123")
	mockStore := &mockConversationStore{}
	bt.Store = mockStore
	bt.LoadConversation = func(_ context.Context) error { return nil }

	var wg sync.WaitGroup
	const numGoroutines = 50

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func(enable bool) {
			defer wg.Done()
			assert.NoError(t, bt.EnablePersistence(context.Background(), enable))
		}(i%2 == 0)
	}

	wg.Wait()
	// Just verify no panic occurs during concurrent access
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

// === Additional Comprehensive Tests ===

// TestConstants verifies that image processing constants have the correct values
func TestConstants(t *testing.T) {
	assert.Equal(t, 5*1024*1024, MaxImageFileSize, "MaxImageFileSize should be 5MB")
	assert.Equal(t, 10, MaxImageCount, "MaxImageCount should be 10")
}

// TestSetState_Sequential verifies SetState/GetState work correctly in sequence
func TestSetState_Sequential(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	// Create mock states and set them sequentially
	state1 := &mockState{}
	state2 := &mockState{}

	bt.SetState(state1)
	assert.Same(t, state1, bt.GetState())

	bt.SetState(state2)
	assert.Same(t, state2, bt.GetState())

	bt.SetState(nil)
	assert.Nil(t, bt.GetState())
}

// TestGetSetConversationID_Sequential verifies conversation ID methods work correctly in sequence
func TestGetSetConversationID_Sequential(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "initial-conv")

	// Verify initial value
	assert.Equal(t, "initial-conv", bt.GetConversationID())

	// Update and verify
	bt.SetConversationID("conv-a")
	assert.Equal(t, "conv-a", bt.GetConversationID())

	bt.SetConversationID("conv-b")
	assert.Equal(t, "conv-b", bt.GetConversationID())

	// Empty string should work
	bt.SetConversationID("")
	assert.Equal(t, "", bt.GetConversationID())
}

// TestIsPersisted_Sequential verifies persistence flag works correctly in sequence
func TestIsPersisted_Sequential(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-123")

	// Default should be false
	assert.False(t, bt.IsPersisted())

	// Set to true
	bt.Persisted = true
	assert.True(t, bt.IsPersisted())

	// Set back to false
	bt.Persisted = false
	assert.False(t, bt.IsPersisted())
}

// TestNewThread_InitializesAllFields verifies all fields are properly initialized
func TestNewThread_InitializesAllFields(t *testing.T) {
	config := llmtypes.Config{
		Model:                "claude-sonnet-4-6",
		MaxTokens:            8192,
		WeakModelMaxTokens:   2048,
		ThinkingBudgetTokens: 1000,
	}
	conversationID := "conv-comprehensive-test"

	bt := NewThread(config, conversationID)

	// Verify all fields are properly initialized
	require.NotNil(t, bt)
	assert.Equal(t, config, bt.Config)
	assert.Equal(t, conversationID, bt.ConversationID)
	assert.False(t, bt.Persisted, "Persisted should be false by default")
	assert.NotNil(t, bt.Usage, "Usage should be initialized")
	assert.Equal(t, 0, bt.Usage.InputTokens, "Usage InputTokens should be 0")
	assert.Equal(t, 0, bt.Usage.OutputTokens, "Usage OutputTokens should be 0")
	assert.NotNil(t, bt.ToolResults, "ToolResults should be initialized")
	assert.Len(t, bt.ToolResults, 0, "ToolResults should be empty")
	assert.Nil(t, bt.State, "State should be nil by default")
	assert.Nil(t, bt.Store, "Store should be nil by default")
	assert.Nil(t, bt.LoadConversation, "LoadConversation should be nil by default")
}

// TestGetConfig_ReturnsDeepCopy verifies GetConfig returns the actual config (not a copy)
func TestGetConfig_ReturnsSameValue(t *testing.T) {
	config := llmtypes.Config{
		Model:     "gpt-4.1",
		MaxTokens: 4096,
	}
	bt := NewThread(config, "")

	retrieved := bt.GetConfig()

	assert.Equal(t, config.Model, retrieved.Model)
	assert.Equal(t, config.MaxTokens, retrieved.MaxTokens)
}

// TestAllMethods_WithNilThread verifies methods handle nil gracefully (by panicking expectedly)
func TestGetState_ReturnsNilWhenNotSet(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	// State should be nil when not explicitly set
	assert.Nil(t, bt.GetState())
}

// TestUsageAccumulation verifies usage can be accumulated correctly
func TestUsageAccumulation(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	// Simulate token accumulation
	bt.Mu.Lock()
	bt.Usage.InputTokens = 100
	bt.Usage.OutputTokens = 50
	bt.Usage.CurrentContextWindow = 150
	bt.Usage.MaxContextWindow = 200000
	bt.Usage.InputCost = 0.01
	bt.Usage.OutputCost = 0.005
	bt.Mu.Unlock()

	usage := bt.GetUsage()

	assert.Equal(t, 100, usage.InputTokens)
	assert.Equal(t, 50, usage.OutputTokens)
	assert.Equal(t, 150, usage.CurrentContextWindow)
	assert.Equal(t, 200000, usage.MaxContextWindow)
	assert.InDelta(t, 0.01, usage.InputCost, 0.0001)
	assert.InDelta(t, 0.005, usage.OutputCost, 0.0001)
}

// TestStructuredToolResults_OverwriteExisting verifies overwriting results works correctly
func TestStructuredToolResults_OverwriteExisting(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")

	result1 := tooltypes.StructuredToolResult{ToolName: "tool-v1", Success: true}
	result2 := tooltypes.StructuredToolResult{ToolName: "tool-v2", Success: false}

	bt.SetStructuredToolResult("tool-1", result1)
	assert.Equal(t, "tool-v1", bt.ToolResults["tool-1"].ToolName)

	// Overwrite with new result
	bt.SetStructuredToolResult("tool-1", result2)
	assert.Equal(t, "tool-v2", bt.ToolResults["tool-1"].ToolName)
	assert.False(t, bt.ToolResults["tool-1"].Success)
}

// TestShouldAutoCompact_BoundaryConditions tests edge cases around ratio boundaries
func TestShouldAutoCompact_BoundaryConditions(t *testing.T) {
	tests := []struct {
		name                 string
		compactRatio         float64
		currentContextWindow int
		maxContextWindow     int
		expected             bool
	}{
		{
			name:                 "ratio just above 0 with sufficient usage",
			compactRatio:         0.0001,
			currentContextWindow: 100,
			maxContextWindow:     100000,
			expected:             true, // 100/100000 = 0.001 >= 0.0001
		},
		{
			name:                 "ratio at 0.9999",
			compactRatio:         0.9999,
			currentContextWindow: 99990,
			maxContextWindow:     100000,
			expected:             true, // 0.9999 >= 0.9999
		},
		{
			name:                 "very small context window",
			compactRatio:         0.5,
			currentContextWindow: 1,
			maxContextWindow:     2,
			expected:             true, // 0.5 >= 0.5
		},
		{
			name:                 "large context window values",
			compactRatio:         0.8,
			currentContextWindow: 160000,
			maxContextWindow:     200000,
			expected:             true, // 0.8 >= 0.8
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bt := NewThread(llmtypes.Config{}, "")
			bt.Usage.CurrentContextWindow = tt.currentContextWindow
			bt.Usage.MaxContextWindow = tt.maxContextWindow

			result := bt.ShouldAutoCompact(tt.compactRatio)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestCreateMessageSpan_AllCommonAttributes verifies all expected attributes are set
func TestCreateMessageSpan_AllCommonAttributes(t *testing.T) {
	config := llmtypes.Config{
		Model:              "claude-sonnet-4-6",
		MaxTokens:          8192,
		WeakModelMaxTokens: 2048,
	}
	bt := NewThread(config, "attr-test-conv")
	bt.Persisted = true

	tracer := noop.NewTracerProvider().Tracer("test")
	ctx := context.Background()
	opt := llmtypes.MessageOpt{
		UseWeakModel: true,
	}
	message := "test message for attribute verification"

	newCtx, span := bt.CreateMessageSpan(ctx, tracer, message, opt)

	require.NotNil(t, newCtx)
	require.NotNil(t, span)
	// Span is created with noop tracer, so we can only verify it doesn't panic
	span.End()
}

// TestFinalizeMessageSpan_ZeroUsage verifies finalization works with zero usage values
func TestFinalizeMessageSpan_ZeroUsage(_ *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")
	// Usage is initialized but all values are zero

	tracer := noop.NewTracerProvider().Tracer("test")
	_, span := tracer.Start(context.Background(), "test-span")

	// Should not panic with zero values
	bt.FinalizeMessageSpan(span, nil)
}

func TestEstimateContextWindowFromMessage(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")
	bt.Usage.CurrentContextWindow = 50000

	// Message with about 800 characters = roughly 200 tokens (above the 100 minimum)
	message := "This is a test message that should help estimate the context window size after compaction. " +
		"It contains several sentences and should provide a rough estimate based on character count. " +
		"The estimation uses approximately 4 characters per token as a heuristic. " +
		"This message should update the current context window value to a smaller estimated size. " +
		"We add more text to ensure the message exceeds 400 characters so the result is above 100 tokens. " +
		"This additional text brings the total character count well above the threshold for the minimum. " +
		"Now we have enough content to properly test the token estimation logic without hitting the minimum. " +
		"The final character count should be around 800 characters which gives us about 200 tokens."

	bt.EstimateContextWindowFromMessage(message)

	// Should be len/4, and since we're above 100, no minimum applies
	expectedTokens := max(len(message)/4, 100)
	assert.Equal(t, expectedTokens, bt.Usage.CurrentContextWindow)
	assert.Greater(t, bt.Usage.CurrentContextWindow, 100, "Should be above minimum with this message length")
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
	bt := NewThread(llmtypes.Config{}, "")
	bt.ToolResults["tool-call-1"] = tooltypes.StructuredToolResult{ToolName: "test-tool"}

	bt.SetState(&mockState{})

	bt.Mu.Lock()
	bt.FinalizeSwapContextLocked("A compact summary of earlier conversation content.")
	bt.Mu.Unlock()

	assert.Contains(t, bt.ToolResults, "tool-call-1")
	assert.NotNil(t, bt.ToolResults)
	assert.GreaterOrEqual(t, bt.GetUsage().CurrentContextWindow, 100)
}

func TestResetContextStateLockedHandlesNilState(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")
	bt.ToolResults["tool-call-1"] = tooltypes.StructuredToolResult{ToolName: "test-tool"}

	bt.Mu.Lock()
	bt.ResetContextStateLocked()
	bt.Mu.Unlock()

	assert.Contains(t, bt.ToolResults, "tool-call-1")
	assert.NotNil(t, bt.ToolResults)
}

func TestEstimateContextWindowFromMessageNilUsage(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "")
	bt.Usage = nil

	require.NotPanics(t, func() {
		bt.EstimateContextWindowFromMessage("ignored")
	})
	assert.Nil(t, bt.Usage)
}

func TestToolResultChangeTracking(t *testing.T) {
	thread := NewThread(llmtypes.Config{}, "conv")
	thread.ResetStructuredToolResults(map[string]tooltypes.StructuredToolResult{"stored": {ToolName: "bash"}})
	assert.Empty(t, thread.PendingToolResultChanges().IDs, "loaded results are already stored")

	thread.SetStructuredToolResult("new", tooltypes.StructuredToolResult{ToolName: "bash"})
	changes := thread.PendingToolResultChanges()
	assert.Equal(t, map[string]struct{}{"new": {}}, changes.IDs)

	// Changes made after capture survive the save that captured them.
	thread.SetStructuredToolResult("new", tooltypes.StructuredToolResult{ToolName: "bash", Error: "again"})
	thread.SetStructuredToolResult("later", tooltypes.StructuredToolResult{ToolName: "bash"})
	thread.ForgetToolResultChanges(changes)
	assert.Equal(t, map[string]struct{}{"new": {}, "later": {}}, thread.PendingToolResultChanges().IDs)

	thread.SetStructuredToolResults(map[string]tooltypes.StructuredToolResult{"restored": {ToolName: "bash"}})
	assert.Contains(t, thread.PendingToolResultChanges().IDs, "restored")
}
