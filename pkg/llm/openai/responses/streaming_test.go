package responses

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/invopop/jsonschema"
	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/auth"
	"github.com/jingkaihe/kodelet/pkg/codemode"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/steer"
	"github.com/jingkaihe/kodelet/pkg/telemetry/telemetrytest"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

type fakeDecoder struct {
	events []ssestream.Event
	index  int
	err    error
}

func (d *fakeDecoder) Next() bool {
	if d.err != nil {
		return false
	}
	if d.index >= len(d.events) {
		return false
	}
	d.index++
	return true
}

func (d *fakeDecoder) Event() ssestream.Event {
	if d.index == 0 || d.index > len(d.events) {
		return ssestream.Event{}
	}
	return d.events[d.index-1]
}

func (d *fakeDecoder) Close() error {
	return nil
}

func (d *fakeDecoder) Err() error {
	return d.err
}

type responsesTestTool struct {
	name      string
	rawSchema map[string]any
}

func (t responsesTestTool) GenerateSchema() *jsonschema.Schema {
	return jsonschema.Reflect(map[string]any{})
}

func (t responsesTestTool) RawInputSchema() map[string]any { return t.rawSchema }

func (t responsesTestTool) Name() string { return t.name }

func (t responsesTestTool) Description() string { return "responses test tool" }

func (t responsesTestTool) ValidateInput(tooltypes.State, string) error { return nil }

func (t responsesTestTool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{Result: "ok"}
}

func (t responsesTestTool) TracingKVs(string) ([]attribute.KeyValue, error) { return nil, nil }

type streamingResponsesTestTool struct {
	name     string
	started  chan<- string
	finished chan<- string
	release  <-chan struct{}
}

func (t streamingResponsesTestTool) GenerateSchema() *jsonschema.Schema {
	return jsonschema.Reflect(map[string]any{})
}

func (t streamingResponsesTestTool) Name() string { return t.name }

func (t streamingResponsesTestTool) Description() string { return "streaming responses test tool" }

func (t streamingResponsesTestTool) ValidateInput(tooltypes.State, string) error { return nil }

func (t streamingResponsesTestTool) Execute(ctx context.Context, state tooltypes.State, parameters string) tooltypes.ToolResult {
	return t.ExecuteStreaming(ctx, state, parameters, nil)
}

func (t streamingResponsesTestTool) ExecuteStreaming(
	ctx context.Context,
	_ tooltypes.State,
	_ string,
	onUpdate tooltypes.ToolUpdateCallback,
) tooltypes.ToolResult {
	select {
	case t.started <- t.name:
	case <-ctx.Done():
		return tooltypes.BaseToolResult{Error: ctx.Err().Error()}
	}

	if onUpdate != nil {
		onUpdate(tooltypes.BaseToolResult{Result: "streaming " + t.name})
	}

	select {
	case <-t.release:
	case <-ctx.Done():
		return tooltypes.BaseToolResult{Error: ctx.Err().Error()}
	}

	t.finished <- t.name
	return tooltypes.BaseToolResult{Result: "done " + t.name}
}

func (t streamingResponsesTestTool) TracingKVs(string) ([]attribute.KeyValue, error) {
	return nil, nil
}

type recordingResponsesTestTool struct {
	name     string
	executed chan<- struct{}
}

func (t recordingResponsesTestTool) GenerateSchema() *jsonschema.Schema {
	return jsonschema.Reflect(map[string]any{})
}

func (t recordingResponsesTestTool) Name() string { return t.name }

func (t recordingResponsesTestTool) Description() string { return "recording responses test tool" }

func (t recordingResponsesTestTool) ValidateInput(tooltypes.State, string) error { return nil }

func (t recordingResponsesTestTool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	t.executed <- struct{}{}
	return tooltypes.BaseToolResult{Result: "executed"}
}

func (t recordingResponsesTestTool) TracingKVs(string) ([]attribute.KeyValue, error) {
	return nil, nil
}

func responseStreamFromMaps(t *testing.T, events []map[string]any) *ssestream.Stream[responses.ResponseStreamEventUnion] {
	t.Helper()

	streamEvents := make([]ssestream.Event, 0, len(events))
	for _, event := range events {
		payload, err := json.Marshal(event)
		require.NoError(t, err)
		streamEvents = append(streamEvents, ssestream.Event{Data: payload})
	}

	return ssestream.NewStream[responses.ResponseStreamEventUnion](&fakeDecoder{events: streamEvents}, nil)
}

func completedResponseStream(t *testing.T) *ssestream.Stream[responses.ResponseStreamEventUnion] {
	t.Helper()
	return responseStreamFromMaps(t, []map[string]any{
		{"type": "response.output_item.done", "item": map[string]any{
			"type": "message", "role": "assistant",
			"content": []map[string]any{{"type": "output_text", "text": "done"}},
		}},
		{"type": "response.completed", "response": map[string]any{"id": "done", "status": "completed"}},
	})
}

func TestResponsesTracing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "test-key")
	websocketMode := false
	for _, tc := range []struct {
		name      string
		websocket bool
		retry     bool
		partial   bool
		cancel    bool
		toolErr   error
	}{
		{name: "HTTP with tool"},
		{name: "websocket retry with tool", websocket: true, retry: true},
		{name: "incomplete HTTP", partial: true},
		{name: "cancelled websocket", websocket: true, cancel: true},
		{name: "tool failure preserves successful model", toolErr: assert.AnError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, provider := telemetrytest.NewRecorder(t, false)
			collectMetrics := telemetrytest.NewMetricsRecorder(t)
			thread, err := NewThread(llmtypes.Config{
				Provider: "openai",
				Model:    "primary",
				Retry:    llmtypes.RetryConfig{Attempts: 2, InitialDelay: 1, MaxDelay: 1},
				OpenAI: &llmtypes.OpenAIConfig{
					Platform:      "openai",
					WebSocketMode: &websocketMode,
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, thread.Close()) })
			thread.Usage.InputTokens = 999
			thread.SetState(tools.NewBasicState(t.Context(), tools.WithExtensionTools([]tooltypes.Tool{responsesTestTool{name: "ok_tool"}})))
			if tc.toolErr != nil {
				thread.SetEnvironment(&failingResponsesToolEnvironment{err: tc.toolErr})
			}
			attempts := 0
			var requestSpanIDs []trace.SpanID
			newStream := func(ctx context.Context, params responses.ResponseNewParams) *ssestream.Stream[responses.ResponseStreamEventUnion] {
				attempts++
				assert.Equal(t, "weak", params.Model)
				requestSpanIDs = append(requestSpanIDs, trace.SpanFromContext(ctx).SpanContext().SpanID())
				if tc.cancel {
					return ssestream.NewStream[responses.ResponseStreamEventUnion](&fakeDecoder{err: context.Canceled}, nil)
				}
				if tc.partial || (tc.retry && attempts == 1) {
					return responseStreamFromMaps(t, nil)
				}
				return responseStreamFromMaps(t, []map[string]any{
					{"type": "response.output_item.done", "item": map[string]any{
						"type": "function_call", "call_id": "call-1", "name": "ok_tool", "arguments": "{}",
					}},
					{"type": "response.completed", "response": map[string]any{
						"id": "response-1", "model": "actual", "status": "completed",
						"usage": map[string]any{
							"input_tokens": 20, "output_tokens": 8,
							"input_tokens_details":  map[string]any{"cached_tokens": 7},
							"output_tokens_details": map[string]any{"reasoning_tokens": 3},
						},
					}},
				})
			}
			if tc.websocket {
				thread.useWebSocket = true
				thread.webSocket = &fakeResponsesWebSocketStreamer{streamFunc: func(ctx context.Context, params responses.ResponseNewParams, _ [][2]string, _ auth.HTTPAuthorizer) (*ssestream.Stream[responses.ResponseStreamEventUnion], error) {
					return newStream(ctx, params), nil
				}}
			} else {
				thread.newStreamingFunc = func(ctx context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
					return newStream(ctx, params)
				}
			}
			bufferSearchText := false
			thread.processStreamFunc = func(ctx context.Context, stream *ssestream.Stream[responses.ResponseStreamEventUnion], handler llmtypes.MessageHandler, model string, opt llmtypes.MessageOpt) (processStreamResult, error) {
				result, err := thread.readStream(ctx, stream, handler, model, opt, &bufferSearchText)
				if complete := result.complete; complete != nil && result.response != nil {
					result.complete = func(ctx context.Context) (processStreamResult, error) {
						assert.Equal(t, map[string]int{"response-1": 3}, thread.GetUsage().ContextThinkingByResponse,
							"tool execution and forks must see this response's thinking")
						return complete(ctx)
					}
				}
				return result, err
			}
			ctx, invocation := thread.CreateMessageSpan(t.Context(), provider.Tracer("test"), "private", llmtypes.MessageOpt{})
			_, toolsUsed, completed, err := thread.processMessageExchange(ctx, &captureStreamHandler{}, "weak", 100, "private system", llmtypes.MessageOpt{DisableUsageLog: true})
			thread.FinalizeMessageSpan(invocation, err)
			var model, tool sdktrace.ReadOnlySpan
			modelCount := 0
			toolCount := 0
			for _, span := range recorder.Ended() {
				switch span.Name() {
				case "chat weak":
					model = span
					modelCount++
				case "execute_tool ok_tool":
					tool = span
					toolCount++
				}
			}
			require.Equal(t, 1, modelCount, "all retries share the logical model span")
			assert.Equal(t, invocation.SpanContext().SpanID(), model.Parent().SpanID())
			for _, requestSpanID := range requestSpanIDs {
				assert.Equal(t, model.SpanContext().SpanID(), requestSpanID)
			}
			if tc.cancel || tc.partial {
				require.Error(t, err)
				assert.Equal(t, codes.Error, model.Status().Code)
				assert.Nil(t, tool)
				assert.Nil(t, thread.GetUsage().ContextBreakdown.ThinkingTokens)
			} else {
				if tc.toolErr != nil {
					require.ErrorIs(t, err, tc.toolErr)
					assert.Equal(t, 1, attempts, "tool failures must not retry the model request")
				} else {
					require.NoError(t, err)
					assert.True(t, toolsUsed)
					assert.True(t, completed)
				}
				require.Equal(t, 1, toolCount, "tool completion must execute exactly once")
				require.NotNil(t, tool)
				assert.Equal(t, tc.toolErr != nil, tool.Status().Code == codes.Error)
				assert.Equal(t, codes.Ok, model.Status().Code)
				assert.Equal(t, invocation.SpanContext().SpanID(), tool.Parent().SpanID())
				assert.False(t, tool.StartTime().Before(model.EndTime()), "model span must finish before tool execution")
				assert.Contains(t, model.Attributes(), attribute.Int64("gen_ai.usage.input_tokens", 20))
				assert.Contains(t, model.Attributes(), attribute.Int64("gen_ai.usage.output_tokens", 8))
				assert.Contains(t, model.Attributes(), attribute.Int64("gen_ai.usage.cache_read.input_tokens", 7))
				assert.Contains(t, model.Attributes(), attribute.Int64("gen_ai.usage.reasoning.output_tokens", 3))
				thinking := thread.GetUsage().ContextBreakdown.ThinkingTokens
				require.NotNil(t, thinking)
				assert.Equal(t, 3, *thinking, "HTTP, websocket retries, and tool failures preserve reported thinking")
				assert.Contains(t, model.Attributes(), attribute.String("gen_ai.response.model", "actual"))
			}
			if tc.retry {
				assert.Equal(t, 2, attempts)
			}
			metrics := collectMetrics()
			require.Contains(t, metrics, "kodelet.model.calls")
			calls := metrics["kodelet.model.calls"].Data.(metricdata.Sum[int64])
			require.Len(t, calls.DataPoints, 1)
			assert.EqualValues(t, 1, calls.DataPoints[0].Value, "stream retries share one logical call")
			if tc.toolErr != nil {
				outcome, _ := calls.DataPoints[0].Attributes.Value("outcome")
				assert.Equal(t, "success", outcome.AsString(), "tool failures do not change model outcomes")
			}
		})
	}
}

func TestRemoteCompactionFallbackSharesModelSpan(t *testing.T) {
	recorder, provider := telemetrytest.NewRecorder(t, false)
	collectMetrics := telemetrytest.NewMetricsRecorder(t)
	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{
			Model:  "primary",
			OpenAI: &llmtypes.OpenAIConfig{StreamMaxRetries: new(0)},
		}, "conversation"),
		useWebSocket: true,
	}
	var requests []trace.SpanContext
	thread.webSocket = &fakeResponsesWebSocketStreamer{streamFunc: func(ctx context.Context, _ responses.ResponseNewParams, _ [][2]string, _ auth.HTTPAuthorizer) (*ssestream.Stream[responses.ResponseStreamEventUnion], error) {
		requests = append(requests, trace.SpanFromContext(ctx).SpanContext())
		return responseStreamFromMaps(t, []map[string]any{{
			"type": "response.incomplete", "response": map[string]any{
				"id": "first", "incomplete_details": map[string]any{"reason": "content_filter"},
				"usage": map[string]any{"input_tokens": 10, "output_tokens": 2},
			},
		}}), nil
	}}
	thread.newStreamingFunc = func(ctx context.Context, _ responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
		requests = append(requests, trace.SpanFromContext(ctx).SpanContext())
		return remoteCompactionV2Stream(t, "summary")
	}
	ctx, invocation := thread.CreateMessageSpan(t.Context(), provider.Tracer("test"), "private", llmtypes.MessageOpt{})
	_, err := thread.runRemoteCompactionV2(ctx, responses.ResponseNewParams{Model: "weak"}, codexResponsesRequestMetadata{})
	require.NoError(t, err)
	thread.FinalizeMessageSpan(invocation, nil)
	spans := recorder.Ended()
	require.Len(t, spans, 2)
	model := spans[0]
	assert.Equal(t, "chat weak", model.Name())
	assert.Equal(t, codes.Ok, model.Status().Code)
	assert.Equal(t, invocation.SpanContext().SpanID(), model.Parent().SpanID())
	require.Len(t, requests, 2)
	for _, request := range requests {
		assert.Equal(t, model.SpanContext(), request)
	}
	assert.Contains(t, model.Attributes(), attribute.Int64("gen_ai.usage.input_tokens", 110))
	assert.Contains(t, model.Attributes(), attribute.Int64("gen_ai.usage.output_tokens", 12))
	assert.Contains(t, model.Attributes(), attribute.Int64("gen_ai.usage.cache_read.input_tokens", 20))
	var sawFallback bool
	for _, event := range model.Events() {
		if event.Name == "kodelet.model.transport_fallback" {
			sawFallback = true
		}
	}
	assert.True(t, sawFallback)
	metrics := collectMetrics()
	require.Contains(t, metrics, "kodelet.model.calls")
	calls := metrics["kodelet.model.calls"].Data.(metricdata.Sum[int64])
	require.Len(t, calls.DataPoints, 1)
	assert.EqualValues(t, 1, calls.DataPoints[0].Value, "transport fallback is one logical compaction call")
}

type codeModeResponsesEnvironment struct {
	agentenv.Environment
	request agentenv.ToolRequest
}

func (e *codeModeResponsesEnvironment) ExecuteTool(ctx context.Context, request agentenv.ToolRequest, sink agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
	e.request = request
	// Model the runner boundary: authority comes from the host request, never
	// the model's JSON. The actual tool lifecycle and VM still run locally.
	if request.CallableTools != nil {
		var definitions []codemode.Definition
		for _, name := range *request.CallableTools {
			definition, _ := e.Manifest().ToolDefinition(name)
			definitions = append(definitions, codemode.Definition{
				Name: name, Description: definition.Description, Group: definition.Group,
				InputSchema: definition.InputSchema,
			})
		}
		ctx = tools.ContextWithCodeExecution(ctx, tools.CodeExecutionContext{
			Definitions: definitions,
			Call: func(ctx context.Context, name, input, callID string, _ func(tools.CodeToolReply)) (tools.CodeToolReply, error) {
				child, err := e.Environment.ExecuteTool(ctx, agentenv.ToolRequest{Name: name, Input: input, ToolCallID: callID}, nil)
				if err != nil {
					return tools.CodeToolReply{}, err
				}
				return tools.CodeToolReply{Text: child.Result.GetResult()}, nil
			},
		})
	}
	return e.Environment.ExecuteTool(ctx, request, sink)
}

type codeModeResponsesTool struct{ responsesTestTool }

func (codeModeResponsesTool) ToolGroup() string { return "mcp/test" }

func (codeModeResponsesTool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{Result: "grouped tool ran"}
}

func TestResponsesCodeExecuteAdvertisementAndDispatch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, mode := range []string{"on", "only"} {
		t.Run(mode, func(t *testing.T) {
			config := llmtypes.Config{
				Provider: "openai", CodeMode: mode,
				OpenAI:       &llmtypes.OpenAIConfig{Platform: "openai", APIMode: llmtypes.OpenAIAPIModeResponses},
				AllowedTools: []string{"code_execute", "bash", "search_issues", "delete_issues"},
			}
			local := agentenv.NewLocalEnvironment(t.TempDir(), nil,
				codeModeResponsesTool{responsesTestTool{name: "search_issues"}},
				codeModeResponsesTool{responsesTestTool{name: "delete_issues"}},
			)
			_, err := local.Open(t.Context(), agentenv.RunSpec{Config: config})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, local.Close(context.Background())) })
			environment := &codeModeResponsesEnvironment{Environment: local}
			thread := &Thread{Thread: base.NewThread(config, "code-mode")}
			thread.SetEnvironment(environment)
			thread.SetMetadataValue("allowed_tools", []string{"code_execute", "bash", "search_issues"})

			definitions := thread.requestTools(false)
			var names []string
			var schema map[string]any
			for _, definition := range definitions {
				require.NotNil(t, definition.OfFunction)
				names = append(names, definition.OfFunction.Name)
				if definition.OfFunction.Name == "code_execute" {
					schema = definition.OfFunction.Parameters
				}
			}
			wantNames := []string{"code_execute"}
			if mode == "on" {
				wantNames = append(wantNames, "bash", "search_issues")
			}
			assert.ElementsMatch(t, wantNames, names)
			require.NotNil(t, schema)
			properties := schema["properties"].(map[string]any)
			require.Len(t, properties, 1, "host-owned callable permissions must not appear in the model schema")
			assert.Contains(t, properties, "code")

			input, err := json.Marshal(map[string]any{"code": `
const names = (await catalog.list()).tools.map(tool => tool.name).sort();
const reply = await tools.search_issues({});
const blocked = await tools.delete_issues({}).catch(error => error.kind);
return {names, text: reply.text, blocked};
`})
			require.NoError(t, err)
			results, err := thread.executeFunctionCallsParallel(t.Context(), []functionCallInvocation{{
				name: "code_execute", callID: "parent-code", arguments: string(input),
			}}, &captureStreamHandler{})
			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Equal(t, "code_execute", environment.request.Name)
			assert.Equal(t, "parent-code", environment.request.ToolCallID)
			assert.JSONEq(t, string(input), environment.request.Input)
			require.NotNil(t, environment.request.CallableTools)
			assert.ElementsMatch(t, []string{"bash", "search_issues"}, *environment.request.CallableTools)
			result, ok := results[0].Result.(tools.CodeExecuteResult)
			require.True(t, ok)
			require.False(t, result.IsError(), result.GetError())
			require.Len(t, result.Metadata.Items, 1)
			assert.JSONEq(t, `{"names":["bash","search_issues"],"text":"grouped tool ran","blocked":"blocked"}`, string(result.Metadata.Items[0].Value))
			require.Len(t, result.Metadata.Calls, 2)
			assert.Equal(t, "completed", result.Metadata.Calls[0].Status)
			assert.Equal(t, "blocked", result.Metadata.Calls[1].Status)
		})
	}
}

type failingResponsesToolEnvironment struct {
	agentenv.Environment
	err error
}

func (*failingResponsesToolEnvironment) IsOpen() bool { return true }

func (*failingResponsesToolEnvironment) Manifest() agentenv.Manifest {
	return agentenv.Manifest{}
}

func (e *failingResponsesToolEnvironment) ExecuteTool(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
	result := tooltypes.BaseToolResult{Result: "tool completed"}
	return agentenv.ToolExecution{Result: result, StructuredResult: result.StructuredData()}, e.err
}

func TestResponsesToolFailureTakesPrecedenceOverStreamFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		toolErr error
	}{
		{name: "tool failure stops retries", toolErr: errors.New("runner tool environment unavailable")},
		{name: "successful tool preserves stream retries"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			thread := &Thread{Thread: base.NewThread(llmtypes.Config{
				Model: "model", Retry: llmtypes.RetryConfig{Attempts: 3, InitialDelay: 1, MaxDelay: 1},
			}, "conversation")}
			thread.SetEnvironment(&failingResponsesToolEnvironment{err: tc.toolErr})
			requests := 0
			newStream := func(context.Context, responses.ResponseNewParams) (*responsesStreamAttempt, error) {
				requests++
				if requests > 1 {
					return &responsesStreamAttempt{stream: responseStreamFromMaps(t, []map[string]any{
						{"type": "response.completed", "response": map[string]any{"id": "done", "status": "completed"}},
					})}, nil
				}
				return &responsesStreamAttempt{stream: responseStreamFromMaps(t, []map[string]any{
					{"type": "response.output_item.done", "item": map[string]any{
						"type": "function_call", "call_id": "call-1", "name": "test_tool", "arguments": "{}",
					}},
					{"type": "error", "code": "server_error", "message": "retryable stream failure"},
				})}, nil
			}
			ctx := t.Context()
			_, _, _, err := thread.processMessageExchangeWithStreamRetries(
				ctx, &captureStreamHandler{}, "model", responses.ResponseNewParams{Model: "model"}, "system", nil,
				responsesStreamTransports{https: newStream},
				func(ctx context.Context, stream *ssestream.Stream[responses.ResponseStreamEventUnion], handler llmtypes.MessageHandler, model string, opt llmtypes.MessageOpt) (processStreamResult, error) {
					return thread.readStream(ctx, stream, handler, model, opt, new(false))
				}, llmtypes.MessageOpt{DisableUsageLog: true}, func() {},
			)
			if tc.toolErr != nil {
				assert.ErrorIs(t, err, tc.toolErr)
				assert.Equal(t, 1, requests, "tool failure must not retry the model request")
			} else {
				assert.NoError(t, err)
				assert.Equal(t, 2, requests, "successful tool completion must preserve stream retries")
			}
			assert.NoError(t, ctx.Err(), "tool error precedence must not rely on cancellation")
		})
	}
}

type captureStreamHandler struct {
	events []string
}

func (h *captureStreamHandler) HandleText(_ string) {}

func (h *captureStreamHandler) HandleToolUse(_ string, _ string, _ string) {}

func (h *captureStreamHandler) HandleToolResult(_, _ string, _ tooltypes.ToolResult) {}

func (h *captureStreamHandler) HandleThinking(_ string) {}

func (h *captureStreamHandler) HandleDone() {}

func (h *captureStreamHandler) HandleTextDelta(delta string) {
	h.events = append(h.events, "text_delta:"+delta)
}

func (h *captureStreamHandler) HandleThinkingStart() {
	h.events = append(h.events, "thinking_start")
}

func (h *captureStreamHandler) HandleThinkingDelta(delta string) {
	h.events = append(h.events, "thinking_delta:"+delta)
}

func (h *captureStreamHandler) HandleThinkingBlockEnd() {
	h.events = append(h.events, "thinking_block_end")
}

func (h *captureStreamHandler) HandleContentBlockEnd() {
	h.events = append(h.events, "content_block_end")
}

type searchTextHandler struct {
	captureStreamHandler
	blocks []webSearchTextBlock
}

func (h *searchTextHandler) HandleStructuredText(text string, data any) {
	h.events = append(h.events, "structured_text:"+text)
	h.blocks = append(h.blocks, data.(webSearchTextBlock))
}

type parallelToolCaptureHandler struct {
	mu          sync.Mutex
	toolUses    []string
	toolResults []string
	updates     chan string
	results     chan string
}

func (h *parallelToolCaptureHandler) HandleText(string) {}

func (h *parallelToolCaptureHandler) HandleToolUse(toolCallID string, _ string, _ string) {
	h.mu.Lock()
	h.toolUses = append(h.toolUses, toolCallID)
	h.mu.Unlock()
}

func (h *parallelToolCaptureHandler) HandleToolUpdate(toolCallID string, _ string, result tooltypes.ToolResult) {
	h.updates <- toolCallID + ":" + result.GetResult()
}

func (h *parallelToolCaptureHandler) HandleToolResult(toolCallID string, _ string, _ tooltypes.ToolResult) {
	h.mu.Lock()
	h.toolResults = append(h.toolResults, toolCallID)
	h.mu.Unlock()
	h.results <- toolCallID
}

func (h *parallelToolCaptureHandler) HandleThinking(string) {}

func (h *parallelToolCaptureHandler) HandleDone() {}

func (h *parallelToolCaptureHandler) snapshot() ([]string, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.toolUses...), append([]string(nil), h.toolResults...)
}

type cancelOnToolUseHandler struct {
	cancel context.CancelFunc
}

func (h *cancelOnToolUseHandler) HandleText(string) {}

func (h *cancelOnToolUseHandler) HandleToolUse(string, string, string) {
	h.cancel()
}

func (h *cancelOnToolUseHandler) HandleToolResult(string, string, tooltypes.ToolResult) {}

func (h *cancelOnToolUseHandler) HandleThinking(string) {}

func (h *cancelOnToolUseHandler) HandleDone() {}

func receiveTestEvent(t *testing.T, events <-chan string) string {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for test event")
		return ""
	}
}

type fakeMultiModalToolResult struct {
	tooltypes.BaseToolResult
	parts []tooltypes.ToolResultContentPart
}

func (r fakeMultiModalToolResult) ContentParts() []tooltypes.ToolResultContentPart {
	return r.parts
}

func TestBuildStoredFunctionCallOutputPreservesMultimodalContent(t *testing.T) {
	const descriptor = "Artifact ID: art_test"
	const imageURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	for _, tc := range []struct {
		name, text, detail, suffix, wantJSON string
	}{
		{
			name:     "image only",
			wantJSON: `[{"type":"input_image","image_url":"` + imageURL + `","detail":"auto"}]`,
		},
		{
			name:     "artifact and image",
			text:     descriptor,
			detail:   "original",
			wantJSON: `[{"type":"input_text","text":"Artifact ID: art_test"},{"type":"input_image","image_url":"` + imageURL + `","detail":"original"}]`,
		},
		{
			name: "ordered mixed output", text: descriptor, suffix: "after image",
			wantJSON: `[{"type":"input_text","text":"Artifact ID: art_test"},{"type":"input_image","image_url":"` + imageURL + `","detail":"auto"},{"type":"input_text","text":"after image"}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := fakeMultiModalToolResult{
				BaseToolResult: tooltypes.BaseToolResult{Result: descriptor},
				parts: []tooltypes.ToolResultContentPart{
					{Type: tooltypes.ToolResultContentPartTypeText, Text: "   "},
					{Type: tooltypes.ToolResultContentPartTypeText, Text: tc.text},
					{Type: tooltypes.ToolResultContentPartTypeImage},
					{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: imageURL, MimeType: "image/png", Detail: tc.detail},
					{Type: tooltypes.ToolResultContentPartTypeText, Text: tc.suffix},
				},
			}

			output, storedOutput, rawOutput := buildStoredFunctionCallOutput(result)

			encoded, err := json.Marshal(output)
			require.NoError(t, err)
			assert.JSONEq(t, tc.wantJSON, string(encoded), "provider output must preserve text and pixels while filtering empty parts")
			assert.JSONEq(t, tc.wantJSON, string(rawOutput), "persisted output must retain multimodal content")
			assert.Equal(t, tooltypes.StringifyToolResult(descriptor, ""), storedOutput)
		})
	}
}

func TestStructuredResultToolResultMethods(t *testing.T) {
	structured := tooltypes.StructuredToolResult{
		ToolName: "unknown_for_fallback",
		Success:  false,
		Error:    "boom",
	}

	result := structuredToolResultToToolResult(structured)

	assert.True(t, result.IsError())
	assert.Equal(t, "boom", result.GetError())
	assert.Contains(t, result.GetResult(), "boom")
	assert.Contains(t, result.AssistantFacing(), "boom")
	assert.Equal(t, structured, result.StructuredData())
}

func TestProcessStreamCompletesFunctionCallAndStoresToolOutput(t *testing.T) {
	usage := map[string]any{
		"input_tokens":  1,
		"output_tokens": 1,
		"input_tokens_details": map[string]any{
			"cached_tokens": 0,
		},
	}
	completedEvent := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     "resp_1",
			"status": "completed",
			"usage":  usage,
		},
	}
	events := []map[string]any{
		{"type": "response.output_text.delta", "delta": "Before tool"},
		{
			"type": "response.output_item.done",
			"item": map[string]any{
				"type":      "function_call",
				"call_id":   "call_1",
				"name":      "ok_tool",
				"arguments": `{}`,
			},
		},
		completedEvent,
	}

	stream := responseStreamFromMaps(t, events)
	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}
	thread.SetState(tools.NewBasicState(context.Background(), tools.WithExtensionTools([]tooltypes.Tool{responsesTestTool{name: "ok_tool"}})))
	handler := &captureStreamHandler{}

	streamResult, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.True(t, streamResult.toolsUsed)
	assert.True(t, streamResult.responseCompleted)
	assert.Equal(t, "resp_1", streamResult.responseID)
	require.Len(t, streamResult.serverKnownItems, 1)
	require.NotNil(t, streamResult.serverKnownItems[0].OfFunctionCall)
	assert.Equal(t, "call_1", streamResult.serverKnownItems[0].OfFunctionCall.CallID)
	assert.Contains(t, handler.events, "text_delta:Before tool")
	assert.Contains(t, handler.events, "content_block_end")
	require.Len(t, thread.storedItems, 2)
	assert.Equal(t, "function_call", thread.storedItems[0].Type)
	assert.Equal(t, "call_1", thread.storedItems[0].CallID)
	assert.Equal(t, "function_call_output", thread.storedItems[1].Type)
	assert.Equal(t, "call_1", thread.storedItems[1].CallID)
	assert.True(t, strings.Contains(thread.storedItems[1].Output, "ok"))
	require.Len(t, thread.inputItems, 2)
	require.NotNil(t, thread.inputItems[0].OfFunctionCall)
	require.NotNil(t, thread.inputItems[1].OfFunctionCallOutput)
	assert.Contains(t, thread.GetStructuredToolResults(), "call_1")
	assert.Equal(t, 2+approximateResponseInputItemTokens(thread.inputItems[1]), thread.GetUsage().CurrentContextWindow)
}

func TestProcessStreamExecutesFunctionCallsInParallelAndStreamsUpdates(t *testing.T) {
	releaseFirst := make(chan struct{})
	releaseSecond := make(chan struct{})
	var releaseFirstOnce sync.Once
	var releaseSecondOnce sync.Once
	releaseFirstTool := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
	releaseSecondTool := func() { releaseSecondOnce.Do(func() { close(releaseSecond) }) }
	defer releaseFirstTool()
	defer releaseSecondTool()

	started := make(chan string, 2)
	finished := make(chan string, 2)
	handler := &parallelToolCaptureHandler{
		updates: make(chan string, 2),
		results: make(chan string, 2),
	}
	stream := responseStreamFromMaps(t, []map[string]any{
		{
			"type":         "response.output_item.done",
			"output_index": 1,
			"item": map[string]any{
				"type":      "function_call",
				"call_id":   "call_2",
				"name":      "tool_2",
				"arguments": `{}`,
			},
		},
		{
			"type":         "response.output_item.done",
			"output_index": 0,
			"item": map[string]any{
				"type":      "function_call",
				"call_id":   "call_1",
				"name":      "tool_1",
				"arguments": `{}`,
			},
		},
		{
			"type": "response.completed",
			"response": map[string]any{
				"id":     "resp_parallel",
				"status": "completed",
				"usage": map[string]any{
					"input_tokens":  1,
					"output_tokens": 1,
					"input_tokens_details": map[string]any{
						"cached_tokens": 0,
					},
				},
			},
		},
	})

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}
	thread.SetState(tools.NewBasicState(context.Background(), tools.WithExtensionTools([]tooltypes.Tool{
		streamingResponsesTestTool{name: "tool_1", started: started, finished: finished, release: releaseFirst},
		streamingResponsesTestTool{name: "tool_2", started: started, finished: finished, release: releaseSecond},
	})))

	type processResult struct {
		result processStreamResult
		err    error
	}
	processDone := make(chan processResult, 1)
	go func() {
		result, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
		processDone <- processResult{result: result, err: err}
	}()

	startedTools := []string{receiveTestEvent(t, started), receiveTestEvent(t, started)}
	assert.ElementsMatch(t, []string{"tool_1", "tool_2"}, startedTools)

	updates := []string{receiveTestEvent(t, handler.updates), receiveTestEvent(t, handler.updates)}
	assert.ElementsMatch(t, []string{"call_1:streaming tool_1", "call_2:streaming tool_2"}, updates)

	releaseSecondTool()
	assert.Equal(t, "tool_2", receiveTestEvent(t, finished))
	assert.Equal(t, "call_2", receiveTestEvent(t, handler.results))
	releaseFirstTool()
	assert.Equal(t, "tool_1", receiveTestEvent(t, finished))
	assert.Equal(t, "call_1", receiveTestEvent(t, handler.results))

	var processed processResult
	select {
	case processed = <-processDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream processing")
	}
	require.NoError(t, processed.err)
	assert.True(t, processed.result.toolsUsed)
	assert.True(t, processed.result.responseCompleted)
	require.Len(t, processed.result.serverKnownItems, 2)
	assert.Equal(t, "call_1", processed.result.serverKnownItems[0].OfFunctionCall.CallID)
	assert.Equal(t, "call_2", processed.result.serverKnownItems[1].OfFunctionCall.CallID)

	toolUses, toolResults := handler.snapshot()
	assert.Equal(t, []string{"call_1", "call_2"}, toolUses)
	assert.Equal(t, []string{"call_2", "call_1"}, toolResults)

	require.Len(t, thread.storedItems, 4)
	assert.Equal(t, "function_call", thread.storedItems[0].Type)
	assert.Equal(t, "call_1", thread.storedItems[0].CallID)
	assert.Equal(t, "function_call", thread.storedItems[1].Type)
	assert.Equal(t, "call_2", thread.storedItems[1].CallID)
	assert.Equal(t, "function_call_output", thread.storedItems[2].Type)
	assert.Equal(t, "call_1", thread.storedItems[2].CallID)
	assert.Contains(t, thread.storedItems[2].Output, "done tool_1")
	assert.Equal(t, "function_call_output", thread.storedItems[3].Type)
	assert.Equal(t, "call_2", thread.storedItems[3].CallID)
	assert.Contains(t, thread.storedItems[3].Output, "done tool_2")

	require.Len(t, thread.inputItems, 4)
	require.NotNil(t, thread.inputItems[0].OfFunctionCall)
	require.NotNil(t, thread.inputItems[1].OfFunctionCall)
	require.NotNil(t, thread.inputItems[2].OfFunctionCallOutput)
	require.NotNil(t, thread.inputItems[3].OfFunctionCallOutput)
	assert.Equal(t, "call_1", thread.inputItems[2].OfFunctionCallOutput.CallID.Value)
	assert.Equal(t, "call_2", thread.inputItems[3].OfFunctionCallOutput.CallID.Value)

	structuredResults := thread.GetStructuredToolResults()
	assert.Contains(t, structuredResults, "call_1")
	assert.Contains(t, structuredResults, "call_2")
}

// Both interruption paths run the same two calls. Control the order at the
// environment boundary so neither test depends on goroutine scheduling.
type clockBatchEnvironment struct {
	*agentenv.LocalEnvironment
	before func(context.Context, string) error
}

func (e *clockBatchEnvironment) ExecuteTool(ctx context.Context, req agentenv.ToolRequest, sink agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
	if err := e.before(ctx, req.Name); err != nil {
		return agentenv.ToolExecution{}, err
	}
	return e.LocalEnvironment.ExecuteTool(ctx, req, sink)
}

func clockBatchStream(t *testing.T) *ssestream.Stream[responses.ResponseStreamEventUnion] {
	t.Helper()
	return responseStreamFromMaps(t, []map[string]any{
		{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{
			"type": "function_call", "call_id": "wait", "name": "clock_sleep", "arguments": `{"seconds":600}`,
		}},
		{"type": "response.output_item.done", "output_index": 1, "item": map[string]any{
			"type": "function_call", "call_id": "now", "name": "clock_now", "arguments": "{}",
		}},
		{"type": "response.completed", "response": map[string]any{"id": "done", "status": "completed"}},
	})
}

func TestSteeringWakesOnlyClockSleep(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	thread := persistentTestThread(t)
	store := steer.NewStore(dbtest.OpenTemp(t))
	thread.SetStorage(base.Storage{Steering: store})
	handler := &parallelToolCaptureHandler{results: make(chan string, 2)}
	thread.SetEnvironment(&clockBatchEnvironment{
		LocalEnvironment: agentenv.NewLocalEnvironmentFromState(thread.GetState(), nil),
		before: func(ctx context.Context, name string) error {
			if name != "clock_now" {
				return nil
			}
			// Only let the sibling run after steering has interrupted the wait.
			if _, err := store.Enqueue(ctx, thread.ConversationID, "change direction", nil); err != nil {
				return err
			}
			select {
			case id := <-handler.results:
				assert.Equal(t, "wait", id)
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
	requests := 0
	thread.newStreamingFunc = func(_ context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
		requests++
		if requests == 1 {
			return clockBatchStream(t)
		}
		items := params.Input.OfInputItemList
		assert.Equal(t, "change direction", extractInputItemText(items[len(items)-1]))
		return completedResponseStream(t)
	}
	_, err := thread.SendMessage(ctx, "begin", handler, llmtypes.MessageOpt{DisableUsageLog: true, MaxTurns: 2})
	require.NoError(t, err)
	require.NoError(t, ctx.Err())
	assert.Equal(t, 2, requests)
	results := thread.GetStructuredToolResults()
	assert.Equal(t, tooltypes.OutcomeInterruptedByUser, results["wait"].Outcome)
	assert.True(t, results["now"].Success)
}

func TestInterruptedParallelBatchSurvivesSQLiteResume(t *testing.T) {
	for _, failure := range []error{context.Canceled, context.DeadlineExceeded, errors.New("private runner connection error")} {
		t.Run(failure.Error(), func(t *testing.T) {
			store := conversations.NewConversationStore(dbtest.OpenTemp(t))
			open := func() *Thread {
				thread := persistentTestThread(t)
				thread.SetConversationID("interrupted-batch")
				thread.SetStorage(base.Storage{Conversations: store})
				require.NoError(t, thread.EnablePersistence(t.Context(), true))
				return thread
			}
			thread := open()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			handler := &parallelToolCaptureHandler{results: make(chan string, 2)}
			thread.SetEnvironment(&clockBatchEnvironment{
				LocalEnvironment: agentenv.NewLocalEnvironmentFromState(thread.GetState(), nil),
				before: func(ctx context.Context, name string) error {
					if name != "clock_sleep" {
						return nil
					}
					select {
					case id := <-handler.results:
						assert.Equal(t, "now", id)
					case <-time.After(3 * time.Second):
						t.Error("timed out waiting for completed sibling")
					}
					assert.NoError(t, thread.SaveConversation(ctx), "checkpoint during execution")
					if failure == context.Canceled {
						cancel()
					}
					return failure
				},
			})
			requests := 0
			thread.newStreamingFunc = func(context.Context, responses.ResponseNewParams, ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
				requests++
				require.Equal(t, 1, requests, "never retry a batch after dispatch")
				return clockBatchStream(t)
			}
			_, err := thread.SendMessage(ctx, "start", handler, llmtypes.MessageOpt{DisableUsageLog: true})
			if failure == context.Canceled {
				require.NoError(t, err, "user cancellation ends the turn normally")
			} else {
				require.ErrorIs(t, err, failure)
			}
			_, results := handler.snapshot()
			assert.Equal(t, []string{"now", "wait"}, results)
			resumed := open()
			items := resumed.inputItemsSnapshot()
			require.GreaterOrEqual(t, len(items), 4)
			batch := items[len(items)-4:]
			for i, id := range []string{"wait", "now"} {
				require.NotNil(t, batch[i].OfFunctionCall)
				assert.Equal(t, id, batch[i].OfFunctionCall.CallID)
				require.NotNil(t, batch[i+2].OfFunctionCallOutput)
				assert.Equal(t, id, batch[i+2].OfFunctionCallOutput.CallID.Value)
			}
			assert.Contains(t, batch[2].OfFunctionCallOutput.Output.OfString.Value, "Tool outcome unknown. Check for side effects before retrying.")
			assert.NotContains(t, batch[2].OfFunctionCallOutput.Output.OfString.Value, failure.Error())
			structured := resumed.GetStructuredToolResults()
			assert.Equal(t, "Tool outcome unknown.", structured["wait"].Error)
			assert.Equal(t, tooltypes.OutcomeUnknown, structured["wait"].Outcome)
			assert.Equal(t, "clock_sleep", structured["wait"].ToolName)
			assert.True(t, structured["now"].Success)
			assert.Contains(t, batch[3].OfFunctionCallOutput.Output.OfString.Value, structured["now"].Timestamp.UTC().Format(time.RFC3339))
		})
	}
}

func TestProcessStreamDoesNotExecuteQueuedFunctionCallsAfterCancellation(t *testing.T) {
	executed := make(chan struct{}, 1)
	stream := responseStreamFromMaps(t, []map[string]any{
		{
			"type":         "response.output_item.done",
			"output_index": 0,
			"item": map[string]any{
				"type":      "function_call",
				"call_id":   "call_cancelled",
				"name":      "recording_tool",
				"arguments": `{}`,
			},
		},
		{
			"type": "response.completed",
			"response": map[string]any{
				"id":     "resp_cancelled",
				"status": "completed",
				"usage": map[string]any{
					"input_tokens":  1,
					"output_tokens": 1,
					"input_tokens_details": map[string]any{
						"cached_tokens": 0,
					},
				},
			},
		},
	})

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}
	thread.SetState(tools.NewBasicState(context.Background(), tools.WithExtensionTools([]tooltypes.Tool{
		recordingResponsesTestTool{name: "recording_tool", executed: executed},
	})))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	streamResult, err := thread.processStream(ctx, stream, &captureStreamHandler{}, "gpt-5.5", llmtypes.MessageOpt{})
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, streamResult.toolsUsed)
	assert.True(t, streamResult.responseCompleted)
	assert.Empty(t, streamResult.serverKnownItems)
	assert.Empty(t, thread.inputItems)
	assert.Empty(t, thread.storedItems)
	assert.Empty(t, thread.GetStructuredToolResults())
	select {
	case <-executed:
		t.Fatal("queued function call executed after cancellation")
	default:
	}
}

func TestProcessStreamRechecksCancellationBeforeEachFunctionCall(t *testing.T) {
	executed := make(chan struct{}, 1)
	stream := responseStreamFromMaps(t, []map[string]any{
		{
			"type":         "response.output_item.done",
			"output_index": 0,
			"item": map[string]any{
				"type":      "function_call",
				"call_id":   "call_cancelled_during_launch",
				"name":      "recording_tool",
				"arguments": `{}`,
			},
		},
		{
			"type": "response.completed",
			"response": map[string]any{
				"id":     "resp_cancelled_during_launch",
				"status": "completed",
				"usage": map[string]any{
					"input_tokens":  1,
					"output_tokens": 1,
					"input_tokens_details": map[string]any{
						"cached_tokens": 0,
					},
				},
			},
		},
	})

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}
	thread.SetState(tools.NewBasicState(context.Background(), tools.WithExtensionTools([]tooltypes.Tool{
		recordingResponsesTestTool{name: "recording_tool", executed: executed},
	})))

	ctx, cancel := context.WithCancel(context.Background())
	streamResult, err := thread.processStream(ctx, stream, &cancelOnToolUseHandler{cancel: cancel}, "gpt-5.5", llmtypes.MessageOpt{})
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, streamResult.toolsUsed)
	assert.True(t, streamResult.responseCompleted)
	require.Len(t, streamResult.serverKnownItems, 1)
	require.Len(t, thread.inputItems, 2)
	require.NotNil(t, thread.inputItems[0].OfFunctionCall)
	require.NotNil(t, thread.inputItems[1].OfFunctionCallOutput)
	require.Len(t, thread.storedItems, 2)
	assert.Equal(t, "function_call", thread.storedItems[0].Type)
	assert.Equal(t, "function_call_output", thread.storedItems[1].Type)
	assert.Contains(t, thread.storedItems[1].Output, context.Canceled.Error())
	assert.Contains(t, thread.storedItems[1].Output, "not started")
	structuredResult, ok := thread.GetStructuredToolResults()["call_cancelled_during_launch"]
	require.True(t, ok)
	assert.Equal(t, tooltypes.OutcomeCancelledBeforeExecution, structuredResult.Outcome)
	assert.False(t, structuredResult.Success)
	assert.Equal(t, "recording_tool", structuredResult.ToolName)
	select {
	case <-executed:
		t.Fatal("function call executed after cancellation during launch")
	default:
	}
}

func TestProcessStreamThinkingEndsBeforeText(t *testing.T) {
	usage := map[string]any{
		"input_tokens":  1,
		"output_tokens": 1,
		"input_tokens_details": map[string]any{
			"cached_tokens": 0,
		},
	}
	completedEvent := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     "resp_1",
			"status": "completed",
			"usage":  usage,
		},
	}

	events := []map[string]any{
		{"type": "response.reasoning_text.delta", "delta": "Thought"},
		{"type": "response.reasoning_text.done"},
		{"type": "response.output_text.delta", "delta": "Answer"},
		completedEvent,
	}

	stream := responseStreamFromMaps(t, events)

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}

	handler := &captureStreamHandler{}

	streamResult, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.False(t, streamResult.toolsUsed)
	assert.True(t, streamResult.responseCompleted)
	assert.Equal(t, []string{
		"thinking_start",
		"thinking_delta:Thought",
		"thinking_block_end",
		"text_delta:Answer",
		"content_block_end",
	}, handler.events)
	require.Len(t, thread.storedItems, 1)
	assert.Equal(t, "reasoning", thread.storedItems[0].Type)
	assert.Equal(t, "Thought", thread.storedItems[0].Content)
}

func TestProcessStreamPersistsMultipleReasoningBlocksSeparately(t *testing.T) {
	usage := map[string]any{
		"input_tokens":  1,
		"output_tokens": 1,
		"input_tokens_details": map[string]any{
			"cached_tokens": 0,
		},
	}
	completedEvent := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     "resp_1",
			"status": "completed",
			"usage":  usage,
		},
	}

	events := []map[string]any{
		{"type": "response.reasoning_text.delta", "delta": "First thought"},
		{"type": "response.reasoning_text.done"},
		{"type": "response.reasoning_text.delta", "delta": "Second thought"},
		{"type": "response.reasoning_text.done"},
		{"type": "response.reasoning_text.delta", "delta": "Third thought"},
		{"type": "response.reasoning_text.done"},
		{"type": "response.output_text.delta", "delta": "Done"},
		completedEvent,
	}

	stream := responseStreamFromMaps(t, events)

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}

	handler := &captureStreamHandler{}

	streamResult, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.False(t, streamResult.toolsUsed)
	assert.True(t, streamResult.responseCompleted)
	assert.Equal(t, []string{
		"thinking_start",
		"thinking_delta:First thought",
		"thinking_block_end",
		"thinking_start",
		"thinking_delta:Second thought",
		"thinking_block_end",
		"thinking_start",
		"thinking_delta:Third thought",
		"thinking_block_end",
		"text_delta:Done",
		"content_block_end",
	}, handler.events)
	require.Len(t, thread.storedItems, 3)
	assert.Equal(t, "reasoning", thread.storedItems[0].Type)
	assert.Equal(t, "First thought", thread.storedItems[0].Content)
	assert.Equal(t, "reasoning", thread.storedItems[1].Type)
	assert.Equal(t, "Second thought", thread.storedItems[1].Content)
	assert.Equal(t, "reasoning", thread.storedItems[2].Type)
	assert.Equal(t, "Third thought", thread.storedItems[2].Content)
}

func TestProcessStreamThinkingEndsBeforeTextWithoutDoneEvent(t *testing.T) {
	usage := map[string]any{
		"input_tokens":  1,
		"output_tokens": 1,
		"input_tokens_details": map[string]any{
			"cached_tokens": 0,
		},
	}
	completedEvent := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     "resp_1",
			"status": "completed",
			"usage":  usage,
		},
	}

	events := []map[string]any{
		{"type": "response.reasoning_text.delta", "delta": "Thought"},
		{"type": "response.output_text.delta", "delta": "Answer"},
		completedEvent,
	}

	streamEvents := make([]ssestream.Event, 0, len(events))
	for _, event := range events {
		payload, err := json.Marshal(event)
		require.NoError(t, err)
		streamEvents = append(streamEvents, ssestream.Event{Data: payload})
	}

	decoder := &fakeDecoder{events: streamEvents}
	stream := ssestream.NewStream[responses.ResponseStreamEventUnion](decoder, nil)

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}

	handler := &captureStreamHandler{}

	streamResult, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.False(t, streamResult.toolsUsed)
	assert.True(t, streamResult.responseCompleted)
	assert.Equal(t, []string{
		"thinking_start",
		"thinking_delta:Thought",
		"thinking_block_end",
		"text_delta:Answer",
		"content_block_end",
	}, handler.events)
}

func TestUsageMetricsRecordPerResponseIncrements(t *testing.T) {
	for _, mode := range []string{"ordinary", "local input", "compaction"} {
		t.Run(mode, func(t *testing.T) {
			collectMetrics := telemetrytest.NewMetricsRecorder(t)
			thread := &Thread{
				Thread: base.NewThread(llmtypes.Config{Model: "primary"}, "private-conversation"),
				customPricing: map[string]llmtypes.ModelPricing{
					"call-model": {
						Input:                      1,
						CachedInput:                0.1,
						CacheWriteInput:            1.25,
						Output:                     2,
						LongContextInput:           3,
						LongContextCachedInput:     0.3,
						LongContextCacheWriteInput: 3.75,
						LongContextOutput:          4,
						LongContextThreshold:       80,
					},
				},
			}
			thread.Usage.InputTokens = 10000
			thread.Usage.InputCost = 1000
			usage := responses.ResponseUsage{
				InputTokens:  100,
				OutputTokens: 10,
				InputTokensDetails: responses.ResponseUsageInputTokensDetails{
					CachedTokens:     20,
					CacheWriteTokens: 30,
				},
			}
			for range 2 {
				switch mode {
				case "ordinary":
					thread.updateUsage(usage, "call-model")
				case "local input":
					thread.updateUsageWithLocalInput(usage, "call-model", "", 4000)
				case "compaction":
					thread.updateUsageTotals(usage, "call-model", "")
				}
			}
			thread.AggregateSubagentUsage(llmtypes.Usage{
				InputTokens: 5000,
				InputCost:   500,
			})

			metrics := collectMetrics()
			require.Contains(t, metrics, "kodelet.model.tokens")
			sum := metrics["kodelet.model.tokens"].Data.(metricdata.Sum[int64])
			tokens := map[string]int64{}
			for _, point := range sum.DataPoints {
				tokenType, _ := point.Attributes.Value("token.type")
				provider, _ := point.Attributes.Value("gen_ai.provider.name")
				model, _ := point.Attributes.Value("gen_ai.request.model")
				assert.Equal(t, "openai", provider.AsString())
				assert.Equal(t, "call-model", model.AsString())
				tokens[tokenType.AsString()] += point.Value
			}
			assert.Equal(t, map[string]int64{
				"input":       100,
				"output":      20,
				"cache_read":  40,
				"cache_write": 60,
			}, tokens)
			require.Contains(t, metrics, "kodelet.model.cost")
			cost := metrics["kodelet.model.cost"].Data.(metricdata.Sum[float64])
			require.Len(t, cost.DataPoints, 1)
			assert.InDelta(t, 2*(50*3+20*0.3+30*3.75+10*4), cost.DataPoints[0].Value, 1e-12)
		})
	}
}

func TestUpdateUsageAccumulatesCachedTokensLikeCodexTotals(t *testing.T) {
	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		customPricing: map[string]llmtypes.ModelPricing{
			"gpt-4.1": {
				Input:         1,
				Output:        1,
				CachedInput:   1,
				ContextWindow: 200000,
			},
		},
	}

	thread.updateUsage(responses.ResponseUsage{
		InputTokens:  100,
		OutputTokens: 10,
		InputTokensDetails: responses.ResponseUsageInputTokensDetails{
			CachedTokens: 2400,
		},
	}, "gpt-4.1")
	thread.updateUsage(responses.ResponseUsage{
		InputTokens:  120,
		OutputTokens: 20,
		InputTokensDetails: responses.ResponseUsageInputTokensDetails{
			CachedTokens: 143900,
		},
	}, "gpt-4.1")

	assert.Equal(t, 220, thread.Usage.InputTokens)
	assert.Equal(t, 30, thread.Usage.OutputTokens)
	assert.Equal(t, 146300, thread.Usage.CacheReadInputTokens)
	assert.Equal(t, 140, thread.Usage.CurrentContextWindow)
}

func TestUpdateUsageUsesLongContextPricing(t *testing.T) {
	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{Provider: "openai", Model: "test-model"}, "test"),
		customPricing: map[string]llmtypes.ModelPricing{
			"test-model": {
				Input:                      1,
				CachedInput:                0.1,
				CacheWriteInput:            1.25,
				Output:                     2,
				LongContextInput:           3,
				LongContextCachedInput:     0.3,
				LongContextCacheWriteInput: 3.75,
				LongContextOutput:          4,
				LongContextThreshold:       272_000,
				ContextWindow:              1_050_000,
			},
		},
	}

	usageJSON := `{
		"input_tokens": 272001,
		"output_tokens": 10,
		"input_tokens_details": {
			"cached_tokens": 1,
			"cache_write_tokens": 2
		}
	}`
	var usage responses.ResponseUsage
	require.NoError(t, json.Unmarshal([]byte(usageJSON), &usage))

	thread.updateUsage(usage, "test-model")

	assert.Equal(t, 271999, thread.Usage.InputTokens)
	assert.Equal(t, 1, thread.Usage.CacheReadInputTokens)
	assert.Equal(t, 2, thread.Usage.CacheCreationInputTokens)
	assert.Equal(t, 10, thread.Usage.OutputTokens)
	assert.Equal(t, 272012, thread.Usage.TotalTokens())
	assert.Equal(t, 272011, thread.Usage.CurrentContextWindow)
	assert.Equal(t, float64(271998)*3, thread.Usage.InputCost)
	assert.Equal(t, 0.3, thread.Usage.CacheReadCost)
	assert.Equal(t, 7.5, thread.Usage.CacheCreationCost)
	assert.Equal(t, 40.0, thread.Usage.OutputCost)
	assert.Equal(t, 1_050_000, thread.Usage.MaxContextWindow)
}

func TestUpdateUsageAccountsCacheWriteTokensOnlyWithConfiguredRate(t *testing.T) {
	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{Provider: "openai", Model: "test-model"}, "test"),
		customPricing: map[string]llmtypes.ModelPricing{
			"test-model": {
				Input:         1,
				CachedInput:   0.1,
				Output:        2,
				ContextWindow: 128_000,
			},
		},
	}

	usageJSON := `{
		"input_tokens": 100,
		"output_tokens": 10,
		"input_tokens_details": {
			"cached_tokens": 20,
			"cache_write_tokens": 30
		}
	}`
	var usage responses.ResponseUsage
	require.NoError(t, json.Unmarshal([]byte(usageJSON), &usage))

	thread.updateUsage(responses.ResponseUsage{
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		InputTokensDetails: responses.ResponseUsageInputTokensDetails{
			CachedTokens: usage.InputTokensDetails.CachedTokens,
		},
	}, "test-model")

	assert.Equal(t, 100, thread.Usage.InputTokens)
	assert.Equal(t, 20, thread.Usage.CacheReadInputTokens)
	assert.Equal(t, 0, thread.Usage.CacheCreationInputTokens)
	assert.Equal(t, float64(80), thread.Usage.InputCost)
	assert.Equal(t, 2.0, thread.Usage.CacheReadCost)
	assert.Equal(t, 0.0, thread.Usage.CacheCreationCost)
	assert.Equal(t, 130, thread.Usage.TotalTokens())

	thread = &Thread{
		Thread: base.NewThread(llmtypes.Config{Provider: "openai", Model: "test-model"}, "test"),
		customPricing: map[string]llmtypes.ModelPricing{
			"test-model": {
				Input:         1,
				CachedInput:   0.1,
				Output:        2,
				ContextWindow: 128_000,
			},
		},
	}

	thread.updateUsage(usage, "test-model")

	assert.Equal(t, 70, thread.Usage.InputTokens)
	assert.Equal(t, 20, thread.Usage.CacheReadInputTokens)
	assert.Equal(t, 30, thread.Usage.CacheCreationInputTokens)
	assert.Equal(t, 10, thread.Usage.OutputTokens)
	assert.Equal(t, 130, thread.Usage.TotalTokens())
	assert.Equal(t, 110, thread.Usage.CurrentContextWindow)
	assert.Equal(t, float64(50), thread.Usage.InputCost)
	assert.Equal(t, 2.0, thread.Usage.CacheReadCost)
	assert.Equal(t, 0.0, thread.Usage.CacheCreationCost)
	assert.Equal(t, 20.0, thread.Usage.OutputCost)
	assert.Equal(t, 128_000, thread.Usage.MaxContextWindow)
}

func TestProcessStreamUsesCallModelForLongContextPricing(t *testing.T) {
	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{Provider: "openai", Model: "main-model"}, "test"),
		customPricing: map[string]llmtypes.ModelPricing{
			"main-model": {
				Input:                  10,
				CachedInput:            1,
				Output:                 20,
				LongContextInput:       30,
				LongContextCachedInput: 3,
				LongContextOutput:      40,
				LongContextThreshold:   100,
				ContextWindow:          1_000_000,
			},
			"weak-model": {
				Input:                  0.5,
				CachedInput:            0.05,
				Output:                 0.75,
				LongContextInput:       1.5,
				LongContextCachedInput: 0.15,
				LongContextOutput:      2.5,
				LongContextThreshold:   100,
				ContextWindow:          200_000,
			},
		},
	}

	completedEvent := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     "resp_weak_usage",
			"status": "completed",
			"usage": map[string]any{
				"input_tokens":  101,
				"output_tokens": 10,
				"input_tokens_details": map[string]any{
					"cached_tokens": 1,
				},
			},
		},
	}

	payload, err := json.Marshal(completedEvent)
	require.NoError(t, err)

	decoder := &fakeDecoder{events: []ssestream.Event{{Data: payload}}}
	stream := ssestream.NewStream[responses.ResponseStreamEventUnion](decoder, nil)

	handler := &captureStreamHandler{}
	streamResult, err := thread.processStream(context.Background(), stream, handler, "weak-model", llmtypes.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)
	assert.False(t, streamResult.toolsUsed)
	assert.True(t, streamResult.responseCompleted)

	assert.Equal(t, 101, thread.Usage.InputTokens)
	assert.Equal(t, 1, thread.Usage.CacheReadInputTokens)
	assert.Equal(t, 10, thread.Usage.OutputTokens)
	assert.Equal(t, float64(100)*1.5, thread.Usage.InputCost)
	assert.Equal(t, 0.15, thread.Usage.CacheReadCost)
	assert.Equal(t, 25.0, thread.Usage.OutputCost)
	assert.Equal(t, 200_000, thread.Usage.MaxContextWindow)
}

func TestProcessStreamUsesReturnedServiceTierForPricing(t *testing.T) {
	tests := []struct {
		name                  string
		configuredTier        llmtypes.OpenAIServiceTier
		returnedTier          string
		expectedInputCost     float64
		expectedCacheReadCost float64
		expectedOutputCost    float64
	}{
		{
			name:                  "auto served as priority",
			configuredTier:        llmtypes.OpenAIServiceTierAuto,
			returnedTier:          "priority",
			expectedInputCost:     80 * 0.00001,
			expectedCacheReadCost: 20 * 0.000001,
			expectedOutputCost:    10 * 0.00006,
		},
		{
			name:                  "priority served as default",
			configuredTier:        llmtypes.OpenAIServiceTierPriority,
			returnedTier:          "default",
			expectedInputCost:     80 * 0.000005,
			expectedCacheReadCost: 20 * 0.0000005,
			expectedOutputCost:    10 * 0.00003,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := llmtypes.Config{
				Provider: "openai",
				Model:    "gpt-5.6-sol",
				OpenAI: &llmtypes.OpenAIConfig{
					Platform:    "openai",
					ServiceTier: tt.configuredTier,
				},
			}
			_, configuredPricing := loadCustomConfiguration(config)
			thread := &Thread{
				Thread:        base.NewThread(config, "test"),
				customPricing: configuredPricing,
			}

			stream := responseStreamFromMaps(t, []map[string]any{
				{
					"type": "response.completed",
					"response": map[string]any{
						"id":           "resp_tier_usage",
						"status":       "completed",
						"service_tier": tt.returnedTier,
						"usage": map[string]any{
							"input_tokens":  100,
							"output_tokens": 10,
							"input_tokens_details": map[string]any{
								"cached_tokens": 20,
							},
						},
					},
				},
			})

			streamResult, err := thread.processStream(
				context.Background(),
				stream,
				&captureStreamHandler{},
				"gpt-5.6-sol",
				llmtypes.MessageOpt{DisableUsageLog: true},
			)
			require.NoError(t, err)
			assert.True(t, streamResult.responseCompleted)
			assert.InDelta(t, tt.expectedInputCost, thread.Usage.InputCost, 1e-12)
			assert.InDelta(t, tt.expectedCacheReadCost, thread.Usage.CacheReadCost, 1e-12)
			assert.InDelta(t, tt.expectedOutputCost, thread.Usage.OutputCost, 1e-12)
			assert.Equal(t, 1_050_000, thread.Usage.MaxContextWindow)
		})
	}
}

func TestGetPricingForServiceTierPreservesConfiguredOverride(t *testing.T) {
	override := llmtypes.ModelPricing{
		Input:         1,
		CachedInput:   2,
		Output:        3,
		ContextWindow: 4,
	}
	config := llmtypes.Config{
		Provider: "openai",
		Model:    "gpt-5.6-sol",
		OpenAI: &llmtypes.OpenAIConfig{
			Platform: "openai",
			Pricing: map[string]llmtypes.ModelPricing{
				"gpt-5.6-sol": override,
			},
		},
	}
	_, configuredPricing := loadCustomConfiguration(config)
	thread := &Thread{
		Thread:        base.NewThread(config, "test"),
		customPricing: configuredPricing,
	}

	assert.Equal(t, override, thread.getPricingForServiceTier("gpt-5.6-sol", llmtypes.OpenAIServiceTierPriority))
}

func TestProcessStreamReturnsErrorOnIncompleteResponse(t *testing.T) {
	usage := map[string]any{
		"input_tokens":  1,
		"output_tokens": 1,
		"input_tokens_details": map[string]any{
			"cached_tokens": 0,
		},
	}
	incompleteEvent := map[string]any{
		"type": "response.incomplete",
		"response": map[string]any{
			"id":     "resp_2",
			"status": "incomplete",
			"incomplete_details": map[string]any{
				"reason": "max_output_tokens",
			},
			"usage": usage,
		},
	}

	events := []map[string]any{
		{"type": "response.output_text.delta", "delta": "Partial"},
		incompleteEvent,
	}

	streamEvents := make([]ssestream.Event, 0, len(events))
	for _, event := range events {
		payload, err := json.Marshal(event)
		require.NoError(t, err)
		streamEvents = append(streamEvents, ssestream.Event{Data: payload})
	}

	decoder := &fakeDecoder{events: streamEvents}
	stream := ssestream.NewStream[responses.ResponseStreamEventUnion](decoder, nil)

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}

	handler := &captureStreamHandler{}

	streamResult, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "response incomplete")
	assert.False(t, streamResult.toolsUsed)
	assert.False(t, streamResult.responseCompleted)
	assert.Equal(t, []string{
		"text_delta:Partial",
		"content_block_end",
	}, handler.events)
}

func TestProcessStreamIncompleteResponseRetriesOnlyContentFilter(t *testing.T) {
	for reason, retryable := range map[string]bool{"max_output_tokens": false, "content_filter": true} {
		t.Run(reason, func(t *testing.T) {
			stream := responseStreamFromMaps(t, []map[string]any{
				{
					"type": "response.incomplete",
					"response": map[string]any{
						"id":     "resp_incomplete",
						"status": "incomplete",
						"incomplete_details": map[string]any{
							"reason": reason,
						},
					},
				},
			})
			thread := &Thread{Thread: base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test")}
			handler := &captureStreamHandler{}

			_, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "response incomplete: "+reason)
			assert.Equal(t, retryable, isRetryableResponsesStreamError(err))
		})
	}
}

func TestProcessStreamEndsCommittedMessageBeforeRetryableFailure(t *testing.T) {
	stream := responseStreamFromMaps(t, []map[string]any{
		{"type": "response.output_text.delta", "delta": "Committed"},
		{
			"type": "response.output_item.done",
			"item": map[string]any{
				"id":     "msg_1",
				"type":   "message",
				"role":   "assistant",
				"status": "completed",
				"phase":  "commentary",
				"content": []map[string]any{{
					"type": "output_text",
					"text": "Committed",
				}},
			},
		},
		{
			"type": "response.failed",
			"response": map[string]any{
				"id":     "resp_failed",
				"status": "failed",
				"error": map[string]any{
					"code":    "server_error",
					"message": "retry me",
				},
			},
		},
	})
	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}
	handler := &captureStreamHandler{}

	_, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.Error(t, err)
	assert.True(t, retry.IsRecoverable(err))
	assert.Equal(t, []string{"text_delta:Committed", "content_block_end"}, handler.events)
	require.Len(t, thread.storedItems, 1)
	assert.Equal(t, "message", thread.storedItems[0].Type)
	assert.Equal(t, "Committed", thread.storedItems[0].Content)
	assert.Contains(t, string(thread.storedItems[0].RawItem), `"id":"msg_1"`)
	require.Len(t, thread.inputItems, 1)
	require.NotNil(t, thread.inputItems[0].OfOutputMessage)
	assert.Equal(t, "msg_1", thread.inputItems[0].OfOutputMessage.ID)
	assert.Equal(t, responses.ResponseOutputMessageStatusCompleted, thread.inputItems[0].OfOutputMessage.Status)
	assert.Equal(t, responses.ResponseOutputMessagePhaseCommentary, thread.inputItems[0].OfOutputMessage.Phase)
}

func TestProcessStreamEndsEachAssistantMessageItem(t *testing.T) {
	stream := responseStreamFromMaps(t, []map[string]any{
		{"type": "response.output_text.delta", "delta": "Commentary"},
		{
			"type": "response.output_item.done",
			"item": map[string]any{
				"id":     "msg_commentary",
				"type":   "message",
				"role":   "assistant",
				"status": "completed",
				"phase":  "commentary",
				"content": []map[string]any{{
					"type": "output_text",
					"text": "Commentary",
				}},
			},
		},
		{"type": "response.output_text.delta", "delta": "Final"},
		{
			"type": "response.output_item.done",
			"item": map[string]any{
				"id":     "msg_final",
				"type":   "message",
				"role":   "assistant",
				"status": "completed",
				"phase":  "final_answer",
				"content": []map[string]any{{
					"type": "output_text",
					"text": "Final",
				}},
			},
		},
		{
			"type": "response.completed",
			"response": map[string]any{
				"id":     "resp_1",
				"status": "completed",
				"usage": map[string]any{
					"input_tokens":  1,
					"output_tokens": 1,
					"input_tokens_details": map[string]any{
						"cached_tokens": 0,
					},
				},
			},
		},
	})
	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}
	handler := &captureStreamHandler{}

	streamResult, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.True(t, streamResult.responseCompleted)
	assert.Equal(t, []string{
		"text_delta:Commentary",
		"content_block_end",
		"text_delta:Final",
		"content_block_end",
	}, handler.events)
	require.Len(t, thread.storedItems, 2)
	require.Len(t, thread.inputItems, 2)
	require.NotNil(t, thread.inputItems[0].OfOutputMessage)
	require.NotNil(t, thread.inputItems[1].OfOutputMessage)
	assert.Equal(t, "msg_commentary", thread.inputItems[0].OfOutputMessage.ID)
	assert.Equal(t, responses.ResponseOutputMessagePhaseCommentary, thread.inputItems[0].OfOutputMessage.Phase)
	assert.Equal(t, "msg_final", thread.inputItems[1].OfOutputMessage.ID)
	assert.Equal(t, responses.ResponseOutputMessagePhaseFinalAnswer, thread.inputItems[1].OfOutputMessage.Phase)
}

func TestProcessStreamResponseFailedErrorRetryability(t *testing.T) {
	tests := []struct {
		name        string
		code        string
		retryable   bool
		errorString string
	}{
		{name: "generic failure retries", code: "server_error", retryable: true, errorString: "temporary"},
		{name: "invalid prompt does not retry", code: "invalid_prompt", retryable: false, errorString: "bad prompt"},
		{name: "context window does not retry", code: "context_length_exceeded", retryable: false, errorString: "too long"},
		{name: "quota does not retry", code: "insufficient_quota", retryable: false, errorString: "quota"},
		{name: "usage not included does not retry", code: "usage_not_included", retryable: false, errorString: "usage"},
		{name: "cyber policy does not retry", code: "cyber_policy", retryable: false, errorString: "policy"},
		{name: "server overloaded retries", code: "server_is_overloaded", retryable: true, errorString: "overloaded"},
		{name: "slow down retries", code: "slow_down", retryable: true, errorString: "slow down"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := responseStreamFromMaps(t, []map[string]any{
				{
					"type": "response.failed",
					"response": map[string]any{
						"id":     "resp_failed",
						"status": "failed",
						"error": map[string]any{
							"code":    tt.code,
							"message": tt.errorString,
						},
					},
				},
			})
			thread := &Thread{Thread: base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test")}
			handler := &captureStreamHandler{}

			_, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
			require.Error(t, err)
			var eventErr *responseStreamEventError
			require.ErrorAs(t, err, &eventErr)
			assert.Equal(t, tt.code, eventErr.code)
			assert.Equal(t, tt.retryable, retry.IsRecoverable(err))
		})
	}
}

func TestProcessStreamWebSearchCitations(t *testing.T) {
	for _, searchEvent := range []string{"response.output_item.added", "response.output_item.done"} {
		t.Run(searchEvent, func(t *testing.T) {
			stream := responseStreamFromMaps(t, []map[string]any{
				{"type": "response.output_text.delta", "delta": "Looking it up."},
				{
					"type": "response.output_item.done",
					"item": map[string]any{
						"type":    "message",
						"role":    "assistant",
						"id":      "commentary",
						"content": []map[string]any{{"type": "output_text", "text": "Looking it up."}},
					},
				},
				{
					"type": searchEvent,
					"item": map[string]any{
						"type":   "web_search_call",
						"id":     "search",
						"status": "completed",
						"action": map[string]any{"type": "search", "query": "release"},
					},
				},
				{"type": "response.output_text.delta", "delta": "Café shipped."},
				{
					"type": "response.output_item.done",
					"item": map[string]any{
						"type": "message",
						"role": "assistant",
						"id":   "answer",
						"content": []map[string]any{{
							"type": "output_text",
							"text": "Café shipped.",
							"annotations": []map[string]any{{
								"type":        "url_citation",
								"url":         "https://example.com/release",
								"title":       "Release notes",
								"start_index": 0,
								"end_index":   13,
							}},
						}},
					},
				},
				{
					"type": "response.output_item.done",
					"item": map[string]any{
						"type":    "message",
						"role":    "assistant",
						"id":      "caveat",
						"content": []map[string]any{{"type": "output_text", "text": "No further evidence."}},
					},
				},
				{"type": "response.completed", "response": map[string]any{"id": "resp", "status": "completed"}},
			})
			thread := &Thread{Thread: base.NewThread(llmtypes.Config{Provider: "openai"}, "test")}
			handler := &searchTextHandler{}
			result, err := thread.processStream(t.Context(), stream, handler, "gpt-6-luna", llmtypes.MessageOpt{})
			require.NoError(t, err)
			assert.True(t, result.responseCompleted)
			assert.False(t, result.toolsUsed, "native search must not trigger a follow-up turn")
			assert.Equal(t, []string{
				"text_delta:Looking it up.",
				"content_block_end",
				"structured_text:Café shipped. [source](<https://example.com/release>)",
				"content_block_end",
				"structured_text:No further evidence.",
				"content_block_end",
			}, handler.events, "answers must be emitted once, including when text deltas are absent")
			data, err := json.Marshal(handler.blocks)
			require.NoError(t, err)
			assert.JSONEq(t, `[
				{"text":"Café shipped.","citations":[{"url":"https://example.com/release","title":"Release notes"}]},
				{"text":"No further evidence.","citations":[]}
			]`, string(data))
			answer := thread.storedItems[len(thread.storedItems)-2]
			assert.Equal(t, "Café shipped.", answer.Content)
			assert.Contains(t, string(answer.RawItem), `"url_citation"`, "native annotations remain in replay state")
		})
	}
}

func TestWebSearchTextSurvivesRetryButDoesNotAffectNextExchange(t *testing.T) {
	thread := &Thread{Thread: base.NewThread(llmtypes.Config{
		Provider: "openai",
		Model:    "gpt-6-luna",
		Retry:    llmtypes.RetryConfig{Attempts: 2, InitialDelay: 1, MaxDelay: 1},
	}, "test")}
	requests := 0
	thread.newStreamingFunc = func(_ context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
		requests++
		if requests == 1 {
			return responseStreamFromMaps(t, []map[string]any{
				{"type": "response.output_item.done", "item": map[string]any{
					"type":   "web_search_call",
					"id":     "search",
					"status": "completed",
					"action": map[string]any{"type": "search", "query": "release"},
				}},
				{"type": "error", "code": "server_error", "message": "retry me"},
			})
		}
		if requests == 2 {
			_, history := splitRequestSystemPrompt(t, params)
			require.Len(t, history, 1)
			require.NotNil(t, history[0].OfWebSearchCall)
		}
		return responseStreamFromMaps(t, []map[string]any{
			{"type": "response.output_text.delta", "delta": "Answer"},
			{"type": "response.output_item.done", "item": map[string]any{
				"type": "message",
				"role": "assistant",
				"content": []map[string]any{{
					"type": "output_text",
					"text": "Answer",
					"annotations": []map[string]any{{
						"type": "url_citation",
						"url":  "https://example.com",
					}},
				}},
			}},
			{"type": "response.completed", "response": map[string]any{"id": "resp", "status": "completed"}},
		})
	}
	handler := &searchTextHandler{}
	for range 2 {
		_, _, complete, err := thread.processMessageExchange(t.Context(), handler, "gpt-6-luna", 4096, "system", llmtypes.MessageOpt{})
		require.NoError(t, err)
		assert.True(t, complete)
	}
	assert.Equal(t, 3, requests)
	require.Len(t, handler.blocks, 1, "search delivery state must reset for the next exchange")
	assert.Equal(t, []webSearchCitation{{URL: "https://example.com"}}, handler.blocks[0].Citations)
	assert.Equal(t, []string{
		"structured_text:Answer [source](<https://example.com>)",
		"content_block_end",
		"text_delta:Answer",
		"content_block_end",
	}, handler.events)
}

func TestProcessStreamFlushesInterruptedWebSearchText(t *testing.T) {
	for _, termination := range []string{"response.incomplete", "error", "EOF", "cancellation"} {
		t.Run(termination, func(t *testing.T) {
			events := []map[string]any{
				{"type": "response.output_item.added", "item": map[string]any{"type": "web_search_call"}},
				{"type": "response.output_text.delta", "delta": "Partial"},
			}
			switch termination {
			case "response.incomplete":
				events = append(events, map[string]any{
					"type": "response.incomplete",
					"response": map[string]any{
						"incomplete_details": map[string]any{"reason": "max_output_tokens"},
					},
				})
			case "error":
				events = append(events, map[string]any{"type": "error", "code": "server_error", "message": "interrupted"})
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if termination == "cancellation" {
				cancel()
			}
			thread := &Thread{Thread: base.NewThread(llmtypes.Config{Provider: "openai"}, "test")}
			handler := &searchTextHandler{}
			result, err := thread.processStream(ctx, responseStreamFromMaps(t, events), handler, "gpt-6-luna", llmtypes.MessageOpt{})
			assert.Error(t, err)
			assert.False(t, result.responseCompleted)
			assert.Empty(t, handler.blocks, "partial answers must not masquerade as complete cited blocks")
			assert.Equal(t, []string{"text_delta:Partial", "content_block_end"}, handler.events)
		})
	}
}

func TestProcessStreamWebSearchDoesNotTriggerFollowUpTurn(t *testing.T) {
	usage := map[string]any{
		"input_tokens":  1,
		"output_tokens": 1,
		"input_tokens_details": map[string]any{
			"cached_tokens": 0,
		},
	}
	completedEvent := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     "resp_search",
			"status": "completed",
			"usage":  usage,
		},
	}

	events := []map[string]any{
		{
			"type": "response.output_item.done",
			"item": map[string]any{
				"id":     "ws_123",
				"type":   "web_search_call",
				"status": "completed",
				"action": map[string]any{
					"type":    "search",
					"query":   "kodelet web search loop",
					"queries": []string{"kodelet web search loop"},
					"sources": []map[string]any{{"type": "url", "url": "https://example.com/result"}},
				},
			},
		},
		completedEvent,
	}

	streamEvents := make([]ssestream.Event, 0, len(events))
	for _, event := range events {
		payload, err := json.Marshal(event)
		require.NoError(t, err)
		streamEvents = append(streamEvents, ssestream.Event{Data: payload})
	}

	decoder := &fakeDecoder{events: streamEvents}
	stream := ssestream.NewStream[responses.ResponseStreamEventUnion](decoder, nil)

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}

	handler := &captureStreamHandler{}

	streamResult, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.False(t, streamResult.toolsUsed)
	assert.True(t, streamResult.responseCompleted)
	require.Len(t, thread.storedItems, 1)
	assert.Equal(t, "web_search_call", thread.storedItems[0].Type)
	assert.Equal(t, "ws_123", thread.storedItems[0].CallID)
	require.Len(t, thread.inputItems, 1)
	require.NotNil(t, thread.inputItems[0].OfWebSearchCall)
	restoredItems := fromStoredItems(thread.storedItems)
	require.Len(t, restoredItems, 1)
	require.NotNil(t, restoredItems[0].OfWebSearchCall)
}

func TestProcessStreamWebSearchOpenPagePreservesURL(t *testing.T) {
	usage := map[string]any{
		"input_tokens":  1,
		"output_tokens": 1,
		"input_tokens_details": map[string]any{
			"cached_tokens": 0,
		},
	}
	completedEvent := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     "resp_open_page",
			"status": "completed",
			"usage":  usage,
		},
	}

	events := []map[string]any{
		{
			"type": "response.output_item.done",
			"item": map[string]any{
				"id":     "ws_open_page",
				"type":   "web_search_call",
				"status": "completed",
				"action": map[string]any{
					"type": "open_page",
					"url":  "https://example.com/story",
				},
			},
		},
		completedEvent,
	}

	streamEvents := make([]ssestream.Event, 0, len(events))
	for _, event := range events {
		payload, err := json.Marshal(event)
		require.NoError(t, err)
		streamEvents = append(streamEvents, ssestream.Event{Data: payload})
	}

	decoder := &fakeDecoder{events: streamEvents}
	stream := ssestream.NewStream[responses.ResponseStreamEventUnion](decoder, nil)

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}

	handler := &captureStreamHandler{}

	streamResult, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.False(t, streamResult.toolsUsed)
	require.Len(t, thread.storedItems, 1)
	assert.Equal(t, "https://example.com/story", thread.storedItems[0].Content)
	assert.JSONEq(t, `{"status":"completed","type":"open_page","url":"https://example.com/story"}`, webSearchStoredInput(thread.storedItems[0]))

	result, ok := thread.GetStructuredToolResults()["ws_open_page"]
	require.True(t, ok)
	meta, ok := result.Metadata.(tooltypes.OpenAIWebSearchMetadata)
	require.True(t, ok)
	assert.Equal(t, "https://example.com/story", meta.URL)
}

func TestProcessStreamWebSearchFlushesReasoningIntoReplayState(t *testing.T) {
	usage := map[string]any{
		"input_tokens":  1,
		"output_tokens": 1,
		"input_tokens_details": map[string]any{
			"cached_tokens": 0,
		},
	}
	completedEvent := map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     "resp_search_reasoning",
			"status": "completed",
			"usage":  usage,
		},
	}

	events := []map[string]any{
		{"type": "response.reasoning_text.delta", "delta": "Need to look this up."},
		{
			"type": "response.output_item.done",
			"item": map[string]any{
				"id":     "ws_reasoning",
				"type":   "web_search_call",
				"status": "completed",
				"action": map[string]any{
					"type":    "search",
					"query":   "kodelet replay state",
					"queries": []string{"kodelet replay state"},
					"sources": []map[string]any{{"type": "url", "url": "https://example.com/replay"}},
				},
			},
		},
		completedEvent,
	}

	streamEvents := make([]ssestream.Event, 0, len(events))
	for _, event := range events {
		payload, err := json.Marshal(event)
		require.NoError(t, err)
		streamEvents = append(streamEvents, ssestream.Event{Data: payload})
	}

	decoder := &fakeDecoder{events: streamEvents}
	stream := ssestream.NewStream[responses.ResponseStreamEventUnion](decoder, nil)

	thread := &Thread{
		Thread:      base.NewThread(llmtypes.Config{Provider: "openai", Model: "gpt-5.5"}, "test"),
		storedItems: make([]StoredInputItem, 0),
		inputItems:  make([]responses.ResponseInputItemUnionParam, 0),
	}

	handler := &captureStreamHandler{}

	streamResult, err := thread.processStream(context.Background(), stream, handler, "gpt-5.5", llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.False(t, streamResult.toolsUsed)
	assert.True(t, streamResult.responseCompleted)
	assert.Equal(t, []string{
		"thinking_start",
		"thinking_delta:Need to look this up.",
		"thinking_block_end",
	}, handler.events)

	require.Len(t, thread.storedItems, 2)
	assert.Equal(t, "reasoning", thread.storedItems[0].Type)
	assert.Equal(t, "Need to look this up.", thread.storedItems[0].Content)
	assert.Equal(t, "web_search_call", thread.storedItems[1].Type)
	assert.Equal(t, "kodelet replay state", thread.storedItems[1].Content)
	assert.Empty(t, thread.pendingReasoning.String())

	require.Len(t, thread.inputItems, 1)
	require.NotNil(t, thread.inputItems[0].OfWebSearchCall)
	assert.Equal(t, "ws_reasoning", thread.inputItems[0].OfWebSearchCall.ID)
}
