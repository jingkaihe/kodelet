package extensions

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/telemetry"
	"github.com/jingkaihe/kodelet/pkg/telemetry/telemetrytest"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

func TestObservationalEventsAndSubscriptions(t *testing.T) {
	runtime := EmptyRuntime()
	runtime.subs = []Subscription{{Event: EventTurnStart, Priority: 1}}
	runtime.eventHandlersByName[EventAgentStart] = []eventHandler{{sub: Subscription{Event: EventAgentStart}}}
	runtime.eventHandlersByName[EventTurnStart] = []eventHandler{{sub: Subscription{Event: EventTurnStart}}}

	runtime.DispatchAgentStart(context.Background(), ExtensionCallContext{})
	runtime.DispatchTurnStart(context.Background(), ExtensionCallContext{}, 2)
	runtime.DispatchAgentFinished(t.Context(), ExtensionCallContext{}, llmtypes.AgentRunOutcome{Status: "succeeded"})
	subs := runtime.Subscriptions()

	require.Len(t, subs, 1)
	assert.Equal(t, EventTurnStart, subs[0].Event)
}

func TestDispatchAgentFinishedObservesOutcomeAndIgnoresResultsAndErrors(t *testing.T) {
	outcome := llmtypes.NewAgentRunOutcome(context.Canceled, "")
	process, sdk, reader := newEventTraceProcess(t)
	runtime := EmptyRuntime()
	runtime.eventHandlersByName[EventAgentFinished] = []eventHandler{
		{process: process}, {process: process}, {process: process},
	}
	callContext := ExtensionCallContext{ConversationID: "conv-finished", CWD: "/workspace"}
	completed := make(chan struct{})
	go func() {
		defer close(completed)
		runtime.DispatchAgentFinished(t.Context(), callContext, outcome)
	}()
	for index := range 3 {
		request, err := readIncomingMessage(reader)
		require.NoError(t, err)
		assert.Equal(t, "extension.event.handle", request.Method)
		var params struct {
			Event   string               `json:"event"`
			Payload json.RawMessage      `json:"payload"`
			Context ExtensionCallContext `json:"context"`
		}
		require.NoError(t, json.Unmarshal(request.Params, &params))
		assert.Equal(t, "agent.finished", params.Event)
		assert.JSONEq(t, `{"status":"canceled","reason":"canceled","error":"context canceled"}`, string(params.Payload))
		assert.Equal(t, callContext, params.Context)
		response := map[string]any{
			"jsonrpc": "2.0",
			"id":      request.ID,
			"result": map[string]any{
				"block":            map[string]any{"reason": "ignored"},
				"message":          "ignored",
				"followUpMessages": []string{"must not continue"},
				"systemPrompt":     map[string]any{"replace": "ignored"},
			},
		}
		if index == 1 {
			delete(response, "result")
			response["error"] = &rpcError{Code: -32000, Message: "observer failed"}
		}
		sendEventTraceMessage(t, sdk, response)
	}
	select {
	case <-completed:
	case <-time.After(time.Second):
		t.Fatal("agent.finished dispatch did not complete")
	}
}

func TestDispatchAgentFinishedTimeoutDoesNotStarveLaterHandlers(t *testing.T) {
	slow, _, slowReader := newEventTraceProcess(t)
	healthy, sdk, reader := newEventTraceProcess(t)
	slowTimeout, healthyTimeout := 0.05, 1.0
	runtime := EmptyRuntime()
	runtime.eventHandlersByName[EventAgentFinished] = []eventHandler{
		{process: slow, sub: Subscription{TimeoutInSec: &slowTimeout}},
		{process: healthy, sub: Subscription{TimeoutInSec: &healthyTimeout}},
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	completed := make(chan struct{})
	go func() {
		defer close(completed)
		runtime.DispatchAgentFinished(ctx, ExtensionCallContext{}, llmtypes.NewAgentRunOutcome(ctx.Err(), ""))
	}()

	request, err := readIncomingMessage(slowReader)
	require.NoError(t, err)
	assert.Equal(t, "extension.event.handle", request.Method)
	// Leave the first handler unanswered until its own SDK timeout expires.
	notification, err := readIncomingMessage(slowReader)
	require.NoError(t, err)
	assert.Equal(t, "$/cancelRequest", notification.Method)
	request, err = readIncomingMessage(reader)
	require.NoError(t, err)
	assert.Equal(t, "extension.event.handle", request.Method)
	sendEventTraceMessage(t, sdk, map[string]any{
		"jsonrpc": "2.0", "id": request.ID, "result": EventResult{},
	})
	select {
	case <-completed:
	case <-time.After(time.Second):
		t.Fatal("agent.finished dispatch did not complete")
	}
}

func TestApplySystemPromptPatchVariants(t *testing.T) {
	replacement := "replacement"
	prepend := "pre"
	appendix := "post"

	assert.Equal(t, "base", applySystemPromptPatch("base", nil))
	assert.Equal(t, "pre\nreplacement\npost", applySystemPromptPatch("base", &SystemPromptPatch{Replace: &replacement, Prepend: &prepend, Append: &appendix}))
	assert.Equal(t, "only", joinPromptParts("", "only"))
	assert.Equal(t, "only", joinPromptParts("only", ""))
}

func TestApplyToolListPatchTrimsDeduplicatesAndPreservesOrder(t *testing.T) {
	patched := applyToolListPatch([]string{"bash", "file_read", "grep_tool"}, &ToolListPatch{
		Disable: []string{" bash ", ""},
		Enable:  []string{"get_weather", "file_read", " "},
	})

	assert.Equal(t, []string{"file_read", "grep_tool", "get_weather"}, patched)
}

func TestEventHandlersSortByPriorityThenRegistrationOrder(t *testing.T) {
	runtime := EmptyRuntime()
	runtime.eventHandlersByName[EventToolCall] = []eventHandler{
		{sub: Subscription{Event: EventToolCall, Priority: 1}, order: 2},
		{sub: Subscription{Event: EventToolCall, Priority: 3}, order: 3},
		{sub: Subscription{Event: EventToolCall, Priority: 3}, order: 1},
	}

	handlers := runtime.eventHandlers(EventToolCall)

	require.Len(t, handlers, 3)
	assert.Equal(t, 1, handlers[0].order)
	assert.Equal(t, 3, handlers[1].order)
	assert.Equal(t, 2, handlers[2].order)
}

func TestToolUpdateHandlersExcludeTheProvidingProcess(t *testing.T) {
	provider := &Process{Extension: Extension{ID: "provider"}}
	observer := &Process{Extension: Extension{ID: "observer"}}
	runtime := EmptyRuntime()
	runtime.eventHandlersByName[EventToolUpdate] = []eventHandler{
		{process: provider},
		{process: observer},
	}
	extensionOutput := tooltypes.StructuredToolResult{
		Metadata: &tooltypes.ExtensionToolMetadata{ExtensionID: "provider"},
	}

	handlers := runtime.toolOutputEventHandlers(EventToolUpdate, extensionOutput)

	require.Len(t, handlers, 1)
	assert.Same(t, observer, handlers[0].process)
	require.Len(t, runtime.toolOutputEventHandlers(EventToolResult, extensionOutput), 0)
}

func TestToolUpdateHandlersDoNotInferProviderFromCollidingToolName(t *testing.T) {
	shadowed := &Process{Extension: Extension{ID: "shadowed-bash"}}
	observer := &Process{Extension: Extension{ID: "observer"}}
	runtime := EmptyRuntime()
	runtime.tools["bash"] = &Tool{process: shadowed}
	runtime.eventHandlersByName[EventToolUpdate] = []eventHandler{
		{process: shadowed},
		{process: observer},
	}
	builtinOutput := tooltypes.StructuredToolResult{Metadata: &tooltypes.BashMetadata{}}

	handlers := runtime.toolOutputEventHandlers(EventToolUpdate, builtinOutput)

	require.Len(t, handlers, 2)
	assert.Same(t, shadowed, handlers[0].process)
	assert.Same(t, observer, handlers[1].process)
}

func TestEventTimeoutUsesSpecificAndDefaultTimeouts(t *testing.T) {
	sdkTimeoutInSec := 3.0

	assert.Equal(t, 3*time.Second, eventTimeout(EventToolCall, eventHandler{sub: Subscription{TimeoutInSec: &sdkTimeoutInSec}}))
	assert.Equal(t, 30*time.Second, eventTimeout(EventToolCall, eventHandler{}))
	assert.Equal(t, 30*time.Second, eventTimeout(EventAgentFinished, eventHandler{}))
	for _, test := range []struct {
		seconds float64
		want    time.Duration
	}{
		{0, 30 * time.Second},
		{3, 3 * time.Second},
		{60, 30 * time.Second},
	} {
		handler := eventHandler{sub: Subscription{TimeoutInSec: &test.seconds}}
		assert.Equal(t, test.want, eventTimeout(EventAgentFinished, handler), "timeoutInSec=%g", test.seconds)
	}
}

func TestNilRuntimeDispatchersReturnDefaults(t *testing.T) {
	var runtime *Runtime
	toolResult := tooltypes.StructuredToolResult{ToolName: "tool", Success: true}

	runtime.DispatchAgentFinished(t.Context(), ExtensionCallContext{}, llmtypes.AgentRunOutcome{Status: "succeeded"})
	assert.Equal(t, UserMessageDecision{Message: "hello"}, runtime.DispatchUserMessage(context.Background(), ExtensionCallContext{}, "hello"))
	assert.Equal(t, AgentInitDecision{SystemPrompt: "base", AllowedTools: []string{"bash"}}, runtime.DispatchAgentInitDecision(context.Background(), ExtensionCallContext{}, "base", []string{"bash"}))
	assert.Equal(t, ToolCallDecision{Input: `{"x":1}`}, runtime.DispatchToolCall(context.Background(), ExtensionCallContext{}, "tool", `{"x":1}`, "call"))
	modifiedResult, changed := runtime.DispatchToolResult(context.Background(), ExtensionCallContext{}, "tool", `{"x":1}`, "call", toolResult)
	assert.False(t, changed)
	assert.Equal(t, toolResult, modifiedResult)
	modifiedUpdate, changed, accepted := runtime.DispatchToolUpdate(context.Background(), ExtensionCallContext{}, "tool", `{"x":1}`, "call", toolResult)
	assert.False(t, changed)
	assert.True(t, accepted)
	assert.Equal(t, toolResult, modifiedUpdate)
}

func TestToolOutputHooksClearMachineDataOnReplacement(t *testing.T) {
	for _, eventName := range []string{EventToolResult, EventToolUpdate} {
		for _, replace := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/replace=%v", eventName, replace), func(t *testing.T) {
				process, sdk, reader := newEventTraceProcess(t)
				runtime := EmptyRuntime()
				runtime.eventHandlersByName[eventName] = []eventHandler{{process: process}, {process: process}}
				original := tooltypes.StructuredToolResult{
					ToolName: "bash",
					Outcome:  tooltypes.OutcomeUnknown,
					Data:     map[string]any{"output": "secret"},
					Metadata: tooltypes.BashMetadata{Output: "secret"},
				}
				type result struct {
					output             tooltypes.StructuredToolResult
					modified, accepted bool
				}
				completed := make(chan result, 1)
				go func() {
					output, modified, accepted := runtime.dispatchToolOutput(
						t.Context(), eventName, ExtensionCallContext{}, "bash", `{}`, "child-1", original, true,
					)
					completed <- result{output, modified, accepted}
				}()
				for index := range 2 {
					request, err := readIncomingMessage(reader)
					require.NoError(t, err)
					var params struct {
						Payload toolResultPayload `json:"payload"`
					}
					require.NoError(t, json.Unmarshal(request.Params, &params))
					if replace && index == 1 {
						assert.Nil(t, params.Payload.Tool.Output.Data, "later hooks must not receive the original machine copy")
					} else {
						assert.Equal(t, original.Data, params.Payload.Tool.Output.Data)
					}
					response := EventResult{}
					if replace && index == 0 {
						redacted := original
						redacted.Outcome = tooltypes.OutcomeCancelledBeforeExecution
						redacted.Metadata = tooltypes.BashMetadata{Output: "redacted"}
						response.Output, err = json.Marshal(redacted)
						require.NoError(t, err)
					}
					sendEventTraceMessage(t, sdk, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": response})
				}
				got := <-completed
				assert.True(t, got.accepted)
				assert.Equal(t, replace, got.modified)
				assert.Equal(t, tooltypes.OutcomeUnknown, got.output.Outcome)
				if replace {
					assert.Nil(t, got.output.Data)
					assert.Equal(t, tooltypes.BashMetadata{Output: "redacted"}, got.output.Metadata)
				} else {
					assert.Equal(t, original.Data, got.output.Data)
				}
				assert.Equal(t, map[string]any{"output": "secret"}, original.Data)
			})
		}
	}
}

func TestCanStreamToolUpdatesRequiresMatchingResultExtensionSubscription(t *testing.T) {
	resultProcess := &Process{}
	otherProcess := &Process{}

	runtime := EmptyRuntime()
	runtime.eventHandlersByName[EventToolResult] = []eventHandler{{process: resultProcess}}
	assert.False(t, runtime.CanStreamToolUpdates())

	runtime.eventHandlersByName[EventToolUpdate] = []eventHandler{{process: otherProcess}}
	assert.False(t, runtime.CanStreamToolUpdates())

	runtime.eventHandlersByName[EventToolUpdate] = append(runtime.eventHandlersByName[EventToolUpdate], eventHandler{process: resultProcess})
	assert.True(t, runtime.CanStreamToolUpdates())
}

func TestEventTracingSkipsNoopDispatch(t *testing.T) {
	recorder, _ := telemetrytest.NewRecorder(t, false)
	t.Run("nil runtime", func(t *testing.T) {
		var runtime *Runtime
		runtime.DispatchAgentStart(t.Context(), ExtensionCallContext{})
		assert.Empty(t, recorder.Ended())
	})
	t.Run("no subscribers", func(t *testing.T) {
		runtime := EmptyRuntime()
		runtime.DispatchAgentStart(t.Context(), ExtensionCallContext{})
		assert.Empty(t, recorder.Ended())
	})
	t.Run("nil handler", func(t *testing.T) {
		runtime := EmptyRuntime()
		runtime.eventHandlersByName[EventAgentStart] = []eventHandler{{}}
		runtime.DispatchAgentStart(t.Context(), ExtensionCallContext{})
		assert.Empty(t, recorder.Ended())
	})
	t.Run("session end does not restart stopped handler", func(t *testing.T) {
		process := &Process{Extension: Extension{ID: "stopped"}, closed: true}
		runtime := EmptyRuntime()
		runtime.eventHandlersByName[EventSessionEnd] = []eventHandler{{process: process}}
		runtime.DispatchSessionEnd(t.Context(), ExtensionCallContext{})
		assert.Empty(t, recorder.Ended())
		assert.Zero(t, process.failures)
		assert.Nil(t, process.cmd)
	})
}

func TestEventTracingHandlerSetupFailures(t *testing.T) {
	for _, name := range []string{"disconnected session", "failed restart", "missing rpc session", "startup cancellation", "startup deadline"} {
		t.Run(name, func(t *testing.T) {
			recorder, _ := telemetrytest.NewRecorder(t, false)
			ctx, parent := telemetry.Tracer("test").Start(t.Context(), "invoke_agent kodelet")
			defer parent.End()
			process := &Process{Extension: Extension{ID: "unavailable"}}
			errorType := ""
			switch name {
			case "disconnected session":
				process, _, _ = newEventTraceProcess(t)
				process.failClientGeneration(process.client)
			case "failed restart":
				process.closed = true
				process.Extension.ExecPath = filepath.Join(t.TempDir(), "private-missing-executable")
			case "startup cancellation", "startup deadline":
				process.closed = true
				completionErr := context.Canceled
				errorType = "cancelled"
				if name == "startup deadline" {
					completionErr = context.DeadlineExceeded
					errorType = "timeout"
				}
				done := make(chan struct{})
				close(done)
				ctx = completedCallContext{Context: ctx, done: done, err: completionErr}
			}
			runtime := EmptyRuntime()
			runtime.eventHandlersByName[EventAgentStart] = []eventHandler{{process: process}}
			// Observational dispatch logs and swallows handler errors. The failed
			// attempt must remain visible even though the lifecycle RPC succeeds.
			runtime.DispatchAgentStart(ctx, ExtensionCallContext{})
			spans := recorder.Ended()
			require.Len(t, spans, 1)
			assert.Equal(t, "extension "+process.Extension.ID+" agent.start", spans[0].Name())
			assert.Equal(t, parent.SpanContext().SpanID(), spans[0].Parent().SpanID())
			assert.Equal(t, codes.Error, spans[0].Status().Code)
			assert.Empty(t, spans[0].Events())
			assert.NotContains(t, fmt.Sprint(spans[0].Attributes(), spans[0].Status()), "private")
			if errorType != "" {
				assert.Contains(t, spans[0].Attributes(), attribute.String("error.type", errorType))
				assert.Nil(t, process.cmd, "cancelled startup must not launch a process")
			}
		})
	}
}

func TestEventTracingHandlerParentageAndReverseCalls(t *testing.T) {
	recorder, _ := telemetrytest.NewRecorder(t, false)
	process, sdk, reader := newEventTraceProcess(t)
	runtime := EmptyRuntime()
	runtime.eventHandlersByName[EventUserMessage] = []eventHandler{{process: process}}
	ctx, parent := telemetry.Tracer("test").Start(t.Context(), "invoke_agent kodelet")
	ctx = ContextWithUIInputBroker(ctx, eventTraceInputBroker{})
	completed := make(chan UserMessageDecision, 1)
	go func() {
		completed <- runtime.DispatchUserMessage(ctx, ExtensionCallContext{CWD: "/private/workspace"}, "private prompt")
	}()
	request, err := readIncomingMessage(reader)
	require.NoError(t, err)
	assert.Equal(t, "extension.event.handle", request.Method)
	sendEventTraceMessage(t, sdk, map[string]any{
		"jsonrpc":  "2.0",
		"id":       100,
		"parentId": request.ID,
		"method":   "kodelet.ui.input",
		"params":   UIInputRequest{Title: "private question"},
	})
	response, err := readIncomingMessage(reader)
	require.NoError(t, err)
	require.Nil(t, response.Error)
	sendEventTraceMessage(t, sdk, map[string]any{
		"jsonrpc": "2.0",
		"id":      request.ID,
		"result":  map[string]any{"message": "private replacement"},
	})
	assert.Equal(t, UserMessageDecision{Message: "private replacement"}, <-completed)
	parent.End()

	spans := recorder.Ended()
	require.Len(t, spans, 3)
	assert.Equal(t, "reverse request", spans[0].Name())
	handler := spans[1]
	assert.Equal(t, "extension session:traced user.message", handler.Name())
	assert.Equal(t, trace.SpanKindInternal, handler.SpanKind())
	assert.Equal(t, parent.SpanContext().SpanID(), handler.Parent().SpanID())
	assert.Equal(t, parent.SpanContext().TraceID(), handler.SpanContext().TraceID())
	assert.Equal(t, handler.SpanContext().SpanID(), spans[0].Parent().SpanID())
	assert.Equal(t, handler.SpanContext().TraceID(), spans[0].SpanContext().TraceID())
	assert.ElementsMatch(t, []attribute.KeyValue{
		attribute.String("kodelet.extension.id", "session:traced"),
		attribute.String("kodelet.extension.event", EventUserMessage),
	}, handler.Attributes())
	assert.NotEqual(t, codes.Error, handler.Status().Code)
	assert.Empty(t, handler.Events())
	assert.NotContains(t, fmt.Sprint(handler.Attributes(), handler.Events(), handler.Status()), "private")
}

func TestEventTracingFailuresPreservePolicyAndPrivacy(t *testing.T) {
	for _, test := range []struct {
		name           string
		event          string
		result         any
		rpcErr         *rpcError
		captureContent bool
	}{
		{
			name:   "rpc error",
			event:  EventToolUpdate,
			rpcErr: &rpcError{Code: -32000, Message: "private failure"},
		},
		{
			name:           "rpc error with content opt-in",
			event:          EventToolUpdate,
			rpcErr:         &rpcError{Code: -32000, Message: "private failure"},
			captureContent: true,
		},
		{
			name:   "invalid response",
			event:  EventToolUpdate,
			result: "private invalid response",
		},
		{
			name:   "invalid update output fails closed",
			event:  EventToolUpdate,
			result: EventResult{Output: json.RawMessage(`"private invalid output"`)},
		},
		{
			name:   "invalid result output remains best effort",
			event:  EventToolResult,
			result: EventResult{Output: json.RawMessage(`"private invalid output"`)},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder, _ := telemetrytest.NewRecorder(t, test.captureContent)
			process, sdk, reader := newEventTraceProcess(t)
			runtime := EmptyRuntime()
			runtime.eventHandlersByName[test.event] = []eventHandler{{process: process}}
			original := tooltypes.StructuredToolResult{ToolName: "bash", Success: true}
			completed := make(chan bool, 1)
			go func() {
				output, modified, accepted := runtime.dispatchToolOutput(
					t.Context(), test.event, ExtensionCallContext{},
					"bash", `{"command":"private input"}`, "call-1",
					original, test.event == EventToolUpdate,
				)
				assert.Equal(t, original, output)
				assert.False(t, modified)
				completed <- accepted
			}()
			request, err := readIncomingMessage(reader)
			require.NoError(t, err)
			sendEventTraceMessage(t, sdk, map[string]any{
				"jsonrpc": "2.0",
				"id":      request.ID,
				"result":  test.result,
				"error":   test.rpcErr,
			})
			assert.Equal(t, test.event == EventToolResult, <-completed)
			spans := recorder.Ended()
			require.Len(t, spans, 1)
			assert.Equal(t, "extension session:traced "+test.event, spans[0].Name())
			assert.Equal(t, codes.Error, spans[0].Status().Code)
			if test.captureContent {
				assert.Contains(t, spans[0].Status().Description, "private failure")
				assert.NotEmpty(t, spans[0].Events())
			} else {
				assert.Empty(t, spans[0].Events())
				assert.NotContains(t, fmt.Sprint(spans[0].Attributes(), spans[0].Status()), "private")
			}
		})
	}
}

func TestCodeModePolicyFailsClosed(t *testing.T) {
	for _, test := range []struct {
		name   string
		event  string
		rpcErr *rpcError
		result any
	}{
		{name: "call hook failure", event: EventToolCall, rpcErr: &rpcError{Code: -32000, Message: "private failure"}},
		{name: "result hook failure", event: EventToolResult, rpcErr: &rpcError{Code: -32000, Message: "private failure"}},
		{name: "invalid redaction", event: EventToolResult, result: EventResult{Output: json.RawMessage(`"private malformed result"`)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			process, sdk, reader := newEventTraceProcess(t)
			runtime := EmptyRuntime()
			runtime.eventHandlersByName[test.event] = []eventHandler{{process: process}}
			ctx := ContextWithStrictToolPolicy(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				if test.event == EventToolCall {
					decision := runtime.DispatchToolCall(ctx, ExtensionCallContext{}, "bash", `{}`, "child")
					assert.True(t, decision.Blocked)
					assert.NotContains(t, decision.Reason, "private")
					return
				}
				output, modified := runtime.DispatchToolResult(ctx, ExtensionCallContext{}, "bash", `{}`, "child", tooltypes.StructuredToolResult{
					ToolName: "bash", Success: true, Data: "private data", Metadata: tooltypes.BashMetadata{Output: "private output"},
					Attachments: []tooltypes.ToolAttachment{{ArtifactID: "private artifact"}},
				})
				assert.True(t, modified)
				assert.False(t, output.Success)
				assert.Contains(t, output.Error, "output was withheld")
				assert.NotContains(t, output.Error, "private")
				assert.Nil(t, output.Data)
				assert.Nil(t, output.Metadata)
				assert.Empty(t, output.Attachments)
			}()
			request, err := readIncomingMessage(reader)
			require.NoError(t, err)
			sendEventTraceMessage(t, sdk, map[string]any{
				"jsonrpc": "2.0", "id": request.ID, "result": test.result, "error": test.rpcErr,
			})
			<-done
		})
	}
}

func TestEventTracingCancellation(t *testing.T) {
	for _, completionErr := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(completionErr.Error(), func(t *testing.T) {
			recorder, _ := telemetrytest.NewRecorder(t, false)
			process, _, reader := newEventTraceProcess(t)
			done := make(chan struct{})
			ctx := completedCallContext{Context: t.Context(), done: done, err: completionErr}
			completed := make(chan error, 1)
			go func() {
				_, err := process.HandleEvent(ctx, "event-1", EventAgentStart, agentStartPayload{}, ExtensionCallContext{})
				completed <- err
			}()
			request, err := readIncomingMessage(reader)
			require.NoError(t, err)
			assert.Equal(t, "extension.event.handle", request.Method)
			close(done)
			notification, err := readIncomingMessage(reader)
			require.NoError(t, err)
			assert.Equal(t, "$/cancelRequest", notification.Method)
			require.ErrorIs(t, <-completed, completionErr)
			spans := recorder.Ended()
			require.Len(t, spans, 1)
			assert.Equal(t, codes.Error, spans[0].Status().Code)
			errorType := "cancelled"
			if completionErr == context.DeadlineExceeded {
				errorType = "timeout"
			}
			assert.Contains(t, spans[0].Attributes(), attribute.String("error.type", errorType))
			assert.Empty(t, spans[0].Events())
		})
	}
}

type eventTraceInputBroker struct{}

func (eventTraceInputBroker) Input(ctx context.Context, _ UIInputRequest) (UIInputResponse, error) {
	_, span := telemetry.Tracer("test").Start(ctx, "reverse request")
	defer span.End()
	return UIInputResponse{Status: UIInputStatusSubmitted, Value: "private answer"}, nil
}

func newEventTraceProcess(t *testing.T) (*Process, net.Conn, *bufio.Reader) {
	t.Helper()
	local, sdk := net.Pipe()
	t.Cleanup(func() { _ = sdk.Close() })
	require.NoError(t, sdk.SetDeadline(time.Now().Add(5*time.Second)))
	process, err := AttachProcess(
		t.Context(), Extension{ID: "session:traced", Kind: SourceKindSession},
		DefaultConfig(), t.TempDir(), local,
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, process.Close()) })
	return process, sdk, bufio.NewReader(sdk)
}

func sendEventTraceMessage(t *testing.T, sdk net.Conn, message any) {
	t.Helper()
	payload, err := json.Marshal(message)
	require.NoError(t, err)
	require.NoError(t, writeFrame(sdk, payload))
}
