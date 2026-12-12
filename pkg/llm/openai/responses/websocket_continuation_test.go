package responses

import (
	"context"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/auth"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/packages/ssestream"
	openairesponses "github.com/openai/openai-go/v4/responses"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesWebSocketContinuationUsesIncrementalClientItems(t *testing.T) {
	user := responseMessageItem(openairesponses.EasyInputMessageRoleUser, "run the tools")
	firstCall := responseFunctionCallItem("call_1", "first")
	firstOutput := responseFunctionCallOutputItem("call_1", "first result")
	secondCall := responseFunctionCallItem("call_2", "second")
	secondOutput := responseFunctionCallOutputItem("call_2", "second result")

	initialParams := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{user})
	continuation := responsesWebSocketContinuation{}
	continuation.commit(7, initialParams, processStreamResult{
		responseCompleted: true,
		responseID:        "resp_1",
		serverKnownItems:  []openairesponses.ResponseInputItemUnionParam{firstCall, secondCall},
	})

	currentParams := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{
		user,
		firstCall,
		secondCall,
		firstOutput,
		secondOutput,
	})
	prepared := continuation.prepare(currentParams, 7)

	require.True(t, prepared.PreviousResponseID.Valid())
	assert.Equal(t, "resp_1", prepared.PreviousResponseID.Value)
	require.Len(t, prepared.Input.OfInputItemList, 2)
	assert.True(t, responsesInputItemEqual(firstOutput, prepared.Input.OfInputItemList[0]))
	assert.True(t, responsesInputItemEqual(secondOutput, prepared.Input.OfInputItemList[1]))
}

func TestResponsesWebSocketContinuationIgnoresClientMetadataChanges(t *testing.T) {
	user := responseMessageItem(openairesponses.EasyInputMessageRoleUser, "hello")
	nextUser := responseMessageItem(openairesponses.EasyInputMessageRoleUser, "again")
	initialParams := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{user})
	initialParams.SetExtraFields(map[string]any{
		"client_metadata": map[string]string{"turn_id": "turn-1"},
	})

	continuation := responsesWebSocketContinuation{}
	continuation.commit(7, initialParams, processStreamResult{
		responseCompleted: true,
		responseID:        "resp_1",
	})

	currentParams := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{user, nextUser})
	currentParams.SetExtraFields(map[string]any{
		"client_metadata": map[string]string{"turn_id": "turn-2"},
	})
	prepared := continuation.prepare(currentParams, 7)

	require.True(t, prepared.PreviousResponseID.Valid())
	assert.Equal(t, "resp_1", prepared.PreviousResponseID.Value)
	require.Len(t, prepared.Input.OfInputItemList, 1)
	assert.True(t, responsesInputItemEqual(nextUser, prepared.Input.OfInputItemList[0]))
}

func TestResponsesWebSocketContinuationFallsBackToFullInput(t *testing.T) {
	user := responseMessageItem(openairesponses.EasyInputMessageRoleUser, "hello")
	assistant := responseMessageItem(openairesponses.EasyInputMessageRoleAssistant, "hi")
	nextUser := responseMessageItem(openairesponses.EasyInputMessageRoleUser, "again")
	initialParams := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{user})

	continuation := responsesWebSocketContinuation{}
	continuation.commit(3, initialParams, processStreamResult{
		responseCompleted: true,
		responseID:        "resp_1",
		serverKnownItems:  []openairesponses.ResponseInputItemUnionParam{assistant},
	})
	fullParams := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{user, assistant, nextUser})

	t.Run("new connection generation", func(t *testing.T) {
		prepared := continuation.prepare(fullParams, 4)
		assert.False(t, prepared.PreviousResponseID.Valid())
		assert.Equal(t, fullParams.Input.OfInputItemList, prepared.Input.OfInputItemList)
	})

	t.Run("request properties changed", func(t *testing.T) {
		changed := fullParams
		changed.Model = "gpt-5.6"
		prepared := continuation.prepare(changed, 3)
		assert.False(t, prepared.PreviousResponseID.Valid())
		assert.Equal(t, changed.Input.OfInputItemList, prepared.Input.OfInputItemList)
	})

	for _, property := range []string{"instructions", "tools"} {
		t.Run("reloaded "+property, func(t *testing.T) {
			changed := fullParams
			if property == "instructions" {
				changed.Instructions = param.NewOpt("reloaded context")
			} else {
				changed.Tools = []openairesponses.ToolUnionParam{{OfFunction: &openairesponses.FunctionToolParam{
					Name: "new_tool", Parameters: map[string]any{"type": "object"},
				}}}
			}
			prepared := continuation.prepare(changed, 3)
			assert.False(t, prepared.PreviousResponseID.Valid())
			assert.Equal(t, changed.Input.OfInputItemList, prepared.Input.OfInputItemList)
		})
	}

	t.Run("local history is incompatible", func(t *testing.T) {
		incompatible := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{nextUser})
		prepared := continuation.prepare(incompatible, 3)
		assert.False(t, prepared.PreviousResponseID.Valid())
		assert.Equal(t, incompatible.Input.OfInputItemList, prepared.Input.OfInputItemList)
	})
}

func TestResponsesWebSocketContinuationResendsChangedSystemPrompt(t *testing.T) {
	oldSystem := responseMessageItem(openairesponses.EasyInputMessageRoleDeveloper, "old system")
	newSystem := responseMessageItem(openairesponses.EasyInputMessageRoleDeveloper, "new system")
	user := responseMessageItem(openairesponses.EasyInputMessageRoleUser, "hello")
	nextUser := responseMessageItem(openairesponses.EasyInputMessageRoleUser, "again")
	initialParams := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{oldSystem, user})
	initialParams.Instructions = param.Opt[string]{}

	continuation := responsesWebSocketContinuation{}
	continuation.commit(3, initialParams, processStreamResult{
		responseCompleted: true,
		responseID:        "resp_1",
	})

	unchanged := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{oldSystem, user, nextUser})
	unchanged.Instructions = param.Opt[string]{}
	prepared := continuation.prepare(unchanged, 3)
	require.True(t, prepared.PreviousResponseID.Valid())
	require.Len(t, prepared.Input.OfInputItemList, 1)
	assert.True(t, responsesInputItemEqual(nextUser, prepared.Input.OfInputItemList[0]))

	changed := responseContinuationTestParams([]openairesponses.ResponseInputItemUnionParam{newSystem, user, nextUser})
	changed.Instructions = param.Opt[string]{}
	prepared = continuation.prepare(changed, 3)
	assert.False(t, prepared.PreviousResponseID.Valid())
	assert.Equal(t, changed.Input.OfInputItemList, prepared.Input.OfInputItemList)
}

func TestProcessMessageExchangeUsesIncrementalWebSocketContinuation(t *testing.T) {
	config := llmtypes.Config{
		Provider: "openai",
		Model:    "gpt-5.5",
		Retry:    llmtypes.RetryConfig{Attempts: 1},
		OpenAI:   &llmtypes.OpenAIConfig{Platform: "openai"},
	}
	thread := &Thread{
		Thread:       base.NewThread(config, "conv-test"),
		useWebSocket: true,
		inputItems: []openairesponses.ResponseInputItemUnionParam{
			responseMessageItem(openairesponses.EasyInputMessageRoleUser, "run a command"),
		},
		storedItems: []StoredInputItem{{Type: "message", Role: "user", Content: "run a command"}},
	}
	thread.SetState(tools.NewBasicState(context.Background()))

	var requests []openairesponses.ResponseNewParams
	fakeStreamer := &fakeResponsesWebSocketStreamer{
		generation: 11,
		streamFunc: func(_ context.Context, params openairesponses.ResponseNewParams, _ [][2]string, _ auth.HTTPAuthorizer) (*ssestream.Stream[openairesponses.ResponseStreamEventUnion], error) {
			requests = append(requests, params)
			return ssestream.NewStream[openairesponses.ResponseStreamEventUnion](emptyResponsesStreamDecoder{}, nil), nil
		},
	}
	thread.webSocket = fakeStreamer

	functionCall := responseFunctionCallItem("call_1", "shell")
	functionOutput := responseFunctionCallOutputItem("call_1", "ok")
	attempt := 0
	thread.processStreamFunc = func(context.Context, *ssestream.Stream[openairesponses.ResponseStreamEventUnion], llmtypes.MessageHandler, string, llmtypes.MessageOpt) (processStreamResult, error) {
		attempt++
		if attempt == 1 {
			thread.inputItems = append(thread.inputItems, functionCall, functionOutput)
			return processStreamResult{
				responseCompleted: true,
				responseID:        "resp_1",
				serverKnownItems:  []openairesponses.ResponseInputItemUnionParam{functionCall},
			}, nil
		}
		return processStreamResult{responseCompleted: true, responseID: "resp_2"}, nil
	}

	handler := &llmtypes.StringCollectorHandler{Silent: true}
	_, _, _, err := thread.processMessageExchange(context.Background(), handler, "gpt-5.5", 256, "system", llmtypes.MessageOpt{NoToolUse: true})
	require.NoError(t, err)
	_, _, _, err = thread.processMessageExchange(context.Background(), handler, "gpt-5.5", 256, "system", llmtypes.MessageOpt{NoToolUse: true})
	require.NoError(t, err)

	require.Len(t, requests, 2)
	assert.False(t, requests[0].PreviousResponseID.Valid())
	systemPrompt, firstHistory := splitRequestSystemPrompt(t, requests[0])
	assert.Equal(t, "system", systemPrompt)
	require.Len(t, firstHistory, 1)
	require.True(t, requests[1].PreviousResponseID.Valid())
	assert.Equal(t, "resp_1", requests[1].PreviousResponseID.Value)
	require.Len(t, requests[1].Input.OfInputItemList, 1)
	assert.True(t, responsesInputItemEqual(functionOutput, requests[1].Input.OfInputItemList[0]))
}

func TestProcessMessageExchangeResendsFullInputWhenSystemPromptChanges(t *testing.T) {
	config := llmtypes.Config{
		Provider: "openai",
		Model:    "gpt-6.2-sol",
		Retry:    llmtypes.RetryConfig{Attempts: 1},
		OpenAI:   &llmtypes.OpenAIConfig{Platform: "openai"},
	}
	thread := &Thread{
		Thread:       base.NewThread(config, "conv-test"),
		useWebSocket: true,
		inputItems: []openairesponses.ResponseInputItemUnionParam{
			responseMessageItem(openairesponses.EasyInputMessageRoleUser, "hello"),
		},
		storedItems: []StoredInputItem{{Type: "message", Role: "user", Content: "hello"}},
	}
	thread.SetState(tools.NewBasicState(context.Background()))

	var requests []openairesponses.ResponseNewParams
	thread.webSocket = &fakeResponsesWebSocketStreamer{
		generation: 9,
		streamFunc: func(_ context.Context, params openairesponses.ResponseNewParams, _ [][2]string, _ auth.HTTPAuthorizer) (*ssestream.Stream[openairesponses.ResponseStreamEventUnion], error) {
			requests = append(requests, params)
			return ssestream.NewStream[openairesponses.ResponseStreamEventUnion](emptyResponsesStreamDecoder{}, nil), nil
		},
	}
	assistant := responseMessageItem(openairesponses.EasyInputMessageRoleAssistant, "hi")
	thread.processStreamFunc = func(context.Context, *ssestream.Stream[openairesponses.ResponseStreamEventUnion], llmtypes.MessageHandler, string, llmtypes.MessageOpt) (processStreamResult, error) {
		if len(requests) == 1 {
			thread.inputItems = append(thread.inputItems, assistant)
			return processStreamResult{
				responseCompleted: true,
				responseID:        "resp_1",
				serverKnownItems:  []openairesponses.ResponseInputItemUnionParam{assistant},
			}, nil
		}
		return processStreamResult{responseCompleted: true, responseID: "resp_2"}, nil
	}

	handler := &llmtypes.StringCollectorHandler{Silent: true}
	_, _, _, err := thread.processMessageExchange(context.Background(), handler, "gpt-6.2-sol", 256, "old system", llmtypes.MessageOpt{NoToolUse: true})
	require.NoError(t, err)
	thread.AddUserMessage(context.Background(), "again")
	_, _, _, err = thread.processMessageExchange(context.Background(), handler, "gpt-6.2-sol", 256, "new system", llmtypes.MessageOpt{NoToolUse: true})
	require.NoError(t, err)

	require.Len(t, requests, 2)
	firstPrompt, _ := splitRequestSystemPrompt(t, requests[0])
	assert.Equal(t, "old system", firstPrompt)
	assert.False(t, requests[1].PreviousResponseID.Valid(), "a changed system prompt must not continue the previous response")
	secondPrompt, history := splitRequestSystemPrompt(t, requests[1])
	assert.Equal(t, "new system", secondPrompt)
	require.Len(t, history, 3)
	assert.Equal(t, "hello", extractInputItemText(history[0]))
	assert.Equal(t, "hi", extractInputItemText(history[1]))
	assert.Equal(t, "again", extractInputItemText(history[2]))
}

func TestProcessMessageExchangeRetriesMissingContinuationWithFullInput(t *testing.T) {
	config := llmtypes.Config{
		Provider: "openai",
		Model:    "gpt-5.5",
		Retry: llmtypes.RetryConfig{
			Attempts:     2,
			InitialDelay: 1,
			MaxDelay:     1,
			BackoffType:  "fixed",
		},
		OpenAI: &llmtypes.OpenAIConfig{Platform: "openai"},
	}
	firstUser := responseMessageItem(openairesponses.EasyInputMessageRoleUser, "hello")
	assistant := responseMessageItem(openairesponses.EasyInputMessageRoleAssistant, "hi")
	thread := &Thread{
		Thread:       base.NewThread(config, "conv-test"),
		useWebSocket: true,
		inputItems:   []openairesponses.ResponseInputItemUnionParam{firstUser},
		storedItems:  []StoredInputItem{{Type: "message", Role: "user", Content: "hello"}},
	}
	thread.SetState(tools.NewBasicState(context.Background()))

	var requests []openairesponses.ResponseNewParams
	thread.webSocket = &fakeResponsesWebSocketStreamer{
		generation: 5,
		streamFunc: func(_ context.Context, params openairesponses.ResponseNewParams, _ [][2]string, _ auth.HTTPAuthorizer) (*ssestream.Stream[openairesponses.ResponseStreamEventUnion], error) {
			requests = append(requests, params)
			return ssestream.NewStream[openairesponses.ResponseStreamEventUnion](emptyResponsesStreamDecoder{}, nil), nil
		},
	}

	thread.processStreamFunc = func(context.Context, *ssestream.Stream[openairesponses.ResponseStreamEventUnion], llmtypes.MessageHandler, string, llmtypes.MessageOpt) (processStreamResult, error) {
		thread.inputItems = append(thread.inputItems, assistant)
		return processStreamResult{
			responseCompleted: true,
			responseID:        "resp_1",
			serverKnownItems:  []openairesponses.ResponseInputItemUnionParam{assistant},
		}, nil
	}
	handler := &llmtypes.StringCollectorHandler{Silent: true}
	_, _, _, err := thread.processMessageExchange(context.Background(), handler, "gpt-5.5", 256, "system", llmtypes.MessageOpt{NoToolUse: true})
	require.NoError(t, err)

	thread.AddUserMessage(context.Background(), "again")
	secondAttempt := 0
	thread.processStreamFunc = func(context.Context, *ssestream.Stream[openairesponses.ResponseStreamEventUnion], llmtypes.MessageHandler, string, llmtypes.MessageOpt) (processStreamResult, error) {
		secondAttempt++
		if secondAttempt == 1 {
			return processStreamResult{}, &responsesWebSocketEventError{
				statusCode: 400,
				code:       "previous_response_not_found",
				message:    "previous response is no longer available",
			}
		}
		return processStreamResult{responseCompleted: true, responseID: "resp_2"}, nil
	}
	_, _, _, err = thread.processMessageExchange(context.Background(), handler, "gpt-5.5", 256, "system", llmtypes.MessageOpt{NoToolUse: true})
	require.NoError(t, err)

	require.Len(t, requests, 3)
	require.True(t, requests[1].PreviousResponseID.Valid())
	assert.Equal(t, "resp_1", requests[1].PreviousResponseID.Value)
	require.Len(t, requests[1].Input.OfInputItemList, 1)
	assert.Equal(t, "again", extractInputItemText(requests[1].Input.OfInputItemList[0]))
	assert.False(t, requests[2].PreviousResponseID.Valid())
	_, fullHistory := splitRequestSystemPrompt(t, requests[2])
	require.Len(t, fullHistory, 3)
}

func responseContinuationTestParams(input []openairesponses.ResponseInputItemUnionParam) openairesponses.ResponseNewParams {
	return openairesponses.ResponseNewParams{
		Model:        "gpt-5.5",
		Instructions: param.NewOpt("system"),
		Store:        param.NewOpt(false),
		Input: openairesponses.ResponseNewParamsInputUnion{
			OfInputItemList: input,
		},
	}
}

func responseMessageItem(role openairesponses.EasyInputMessageRole, text string) openairesponses.ResponseInputItemUnionParam {
	return openairesponses.ResponseInputItemUnionParam{
		OfMessage: &openairesponses.EasyInputMessageParam{
			Role:    role,
			Content: openairesponses.EasyInputMessageContentUnionParam{OfString: param.NewOpt(text)},
		},
	}
}

func responseFunctionCallItem(callID, name string) openairesponses.ResponseInputItemUnionParam {
	return openairesponses.ResponseInputItemUnionParam{
		OfFunctionCall: &openairesponses.ResponseFunctionToolCallParam{
			CallID:    callID,
			Name:      name,
			Arguments: `{}`,
		},
	}
}

func responseFunctionCallOutputItem(callID, output string) openairesponses.ResponseInputItemUnionParam {
	return openairesponses.ResponseInputItemUnionParam{
		OfFunctionCallOutput: &openairesponses.ResponseInputItemFunctionCallOutputParam{
			CallID: param.NewOpt(callID),
			Output: openairesponses.ResponseInputItemFunctionCallOutputOutputUnionParam{
				OfString: param.NewOpt(output),
			},
		},
	}
}
