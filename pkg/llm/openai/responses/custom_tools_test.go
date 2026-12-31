package responses

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/auth"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type grammarTestTool struct{ responsesTestTool }

func (grammarTestTool) FreeformInput() tooltypes.FreeformInput {
	return tooltypes.FreeformInput{Field: "source", LarkGrammar: `start: "yes" | "no"`}
}

func TestCustomToolDeclarations(t *testing.T) {
	definitions, fields := toResponsesAPITools([]tooltypes.Tool{
		&tools.CodeExecuteTool{},
		grammarTestTool{responsesTestTool{name: "answer"}},
		responsesTestTool{name: "ordinary"},
	}, true)
	require.Len(t, definitions, 3)
	assert.Equal(t, customToolFields{"code_execute": "code", "answer": "source"}, fields)
	var code map[string]any
	require.NoError(t, json.Unmarshal(mustJSON(t, definitions[0]), &code))
	assert.Equal(t, "custom", code["type"])
	assert.Equal(t, "code_execute", code["name"])
	assert.Equal(t, map[string]any{"type": "text"}, code["format"])
	assert.NotContains(t, code, "parameters")
	assert.JSONEq(t, `{
		"type":"custom", "name":"answer", "description":"responses test tool",
		"format":{"type":"grammar", "syntax":"lark", "definition":"start: \"yes\" | \"no\""}
	}`, string(mustJSON(t, definitions[1])))
	require.NotNil(t, definitions[2].OfFunction)
	assert.Equal(t, "ordinary", definitions[2].OfFunction.Name)
}

func TestCustomToolSelection(t *testing.T) {
	t.Setenv("OPENAI_API_BASE", "")
	for _, tc := range []struct {
		platform, model, baseURL string
		custom                   bool
	}{
		{"openai", "gpt-6.3-astra", "", true},
		{"codex", "gpt-5.3-codex", "", true},
		{"openai", "gpt-4.1", "", false},
		{"openai", "gpt-6.3-astra", "https://example.test/v1", false},
		{"copilot", "gpt-5.5", "", false},
	} {
		t.Run(tc.platform+"/"+tc.model, func(t *testing.T) {
			config := llmtypes.Config{
				Provider: "openai", Model: "gpt-6.3-astra", CodeMode: "only",
				OpenAI:       &llmtypes.OpenAIConfig{Platform: tc.platform, BaseURL: tc.baseURL},
				AllowedTools: []string{"code_execute", "bash"},
			}
			thread := &Thread{Thread: base.NewThread(config, "custom")}
			thread.SetState(tools.NewBasicState(t.Context(), tools.WithLLMConfig(config),
				tools.WithExtensionTools([]tooltypes.Tool{&tools.CodeExecuteTool{}})))
			definitions, fields := thread.requestTools(tc.model, false)
			require.Len(t, definitions, 1)
			if tc.custom {
				require.NotNil(t, definitions[0].OfCustom)
				assert.Contains(t, definitions[0].OfCustom.Description.Value, "bash")
				assert.Equal(t, customToolFields{"code_execute": "code"}, fields)
			} else {
				require.NotNil(t, definitions[0].OfFunction)
				assert.Equal(t, "code_execute", definitions[0].OfFunction.Name)
				assert.Empty(t, fields)
			}
			definitions, fields = thread.requestTools(tc.model, true)
			assert.Empty(t, definitions)
			assert.Empty(t, fields)
		})
	}
}

func TestCustomCodeExecuteStreamAndReplay(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENAI_API_BASE", "")
	config := llmtypes.Config{
		Provider: "openai", Model: "gpt-6.3-astra", CodeMode: "only",
		OpenAI:       &llmtypes.OpenAIConfig{Platform: "openai", APIMode: llmtypes.OpenAIAPIModeResponses},
		AllowedTools: []string{"code_execute", "bash"},
		Retry:        llmtypes.RetryConfig{Attempts: 1},
	}
	local := agentenv.NewLocalEnvironment(t.TempDir(), nil)
	_, err := local.Open(t.Context(), agentenv.RunSpec{Config: config})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, local.Close(context.Background())) })
	env := &codeModeResponsesEnvironment{Environment: local}
	store := conversations.NewConversationStore(dbtest.OpenTemp(t))
	open := func() *Thread {
		thread := newThreadWithUserMessage(config, "custom", "run the script")
		thread.LoadConversation = thread.loadConversation
		thread.SetEnvironment(env)
		thread.SetStorage(base.Storage{Conversations: store})
		require.NoError(t, thread.EnablePersistence(t.Context(), true))
		return thread
	}
	thread := open()
	const source = `
const path = 'a\\b';
return "received: " + path + ' "<ok>"';
`
	var requests []responses.ResponseNewParams
	thread.useWebSocket = true
	thread.webSocket = &fakeResponsesWebSocketStreamer{
		streamFunc: func(_ context.Context, params responses.ResponseNewParams, _ [][2]string, _ auth.HTTPAuthorizer) (*ssestream.Stream[responses.ResponseStreamEventUnion], error) {
			requests = append(requests, params)
			if len(requests) > 1 {
				return completedResponseStream(t), nil
			}
			return responseStreamFromMaps(t, []map[string]any{
				{"type": "response.output_item.added", "item": map[string]any{
					"type": "custom_tool_call", "id": "ctc_1", "call_id": "call_1", "name": "code_execute", "input": "",
				}},
				{"type": "response.custom_tool_call_input.delta", "item_id": "ctc_1", "delta": "const path = "},
				{"type": "response.custom_tool_call_input.done", "item_id": "ctc_1", "input": source},
				{"type": "response.output_item.done", "item": map[string]any{
					"type": "custom_tool_call", "id": "ctc_1", "call_id": "call_1", "name": "code_execute", "input": source,
				}},
				completedEvent("resp_1"),
			}), nil
		},
	}
	opt := llmtypes.MessageOpt{DisableUsageLog: true}
	_, used, _, err := thread.processMessageExchange(t.Context(), &captureStreamHandler{}, config.Model, 256, "system", opt)
	require.NoError(t, err)
	require.True(t, used)
	assert.Equal(t, "call_1", env.request.ToolCallID)
	assert.JSONEq(t, string(mustJSON(t, map[string]string{"code": source})), env.request.Input)
	require.NotNil(t, env.request.CallableTools)
	assert.Equal(t, []string{"bash"}, *env.request.CallableTools)
	require.True(t, thread.GetStructuredToolResults()["call_1"].Success)
	require.Len(t, thread.storedItems, 3)
	assert.Equal(t, "function_call", thread.storedItems[1].Type)
	assert.Equal(t, env.request.Input, thread.storedItems[1].Arguments)
	output := thread.storedItems[2].Output
	assert.Contains(t, output, `received: a\b "<ok>"`)

	_, _, _, err = thread.processMessageExchange(t.Context(), &captureStreamHandler{}, config.Model, 256, "system", opt)
	require.NoError(t, err)
	require.Len(t, requests, 2)
	assert.Equal(t, "resp_1", requests[1].PreviousResponseID.Value)
	delta := requests[1].Input.OfInputItemList
	require.Len(t, delta, 1)
	require.NotNil(t, delta[0].OfCustomToolCallOutput)
	assert.Equal(t, "call_1", delta[0].OfCustomToolCallOutput.CallID)
	assert.Equal(t, output, delta[0].OfCustomToolCallOutput.Output.OfString.Value)

	resumed := open()
	require.Len(t, resumed.inputItems, 4)
	full, _ := captureExchangeParams(t.Context(), t, resumed, opt)
	compact, err := resumed.buildRemoteCompactionV2Params(resumed.inputItems, "system", codexResponsesRequestMetadata{})
	require.NoError(t, err)
	for _, request := range []responses.ResponseNewParams{full, compact} {
		_, history := splitRequestSystemPrompt(t, request)
		require.GreaterOrEqual(t, len(history), 4)
		require.NotNil(t, history[1].OfCustomToolCall)
		assert.Equal(t, source, history[1].OfCustomToolCall.Input)
		assert.Equal(t, "call_1", history[1].OfCustomToolCall.CallID)
		assert.Equal(t, delta[0], history[2])
	}
	assert.NotNil(t, resumed.inputItems[1].OfFunctionCall)
	fallback, _ := captureExchangeParams(t.Context(), t, resumed, llmtypes.MessageOpt{NoToolUse: true})
	_, history := splitRequestSystemPrompt(t, fallback)
	require.NotNil(t, history[1].OfFunctionCall)
	assert.Equal(t, env.request.Input, history[1].OfFunctionCall.Arguments)
	assert.NotNil(t, history[2].OfFunctionCallOutput)
}

func TestCustomToolReplayPreservesMixedCallsAndMedia(t *testing.T) {
	const output = `[{"type":"input_text","text":"chart"},{"type":"input_image","image_url":"data:image/png;base64,YQ==","detail":"auto"}]`
	items := fromStoredItems([]StoredInputItem{
		{Type: "function_call", Name: "code_execute", CallID: "a", Arguments: `{"code":"return 1"}`},
		{Type: "function_call", Name: "ordinary", CallID: "b", Arguments: `{"code":"not a script"}`},
		{Type: "function_call", Name: "code_execute", CallID: "c", Arguments: `{"code":"return 2","extra":true}`},
		{Type: "function_call_output", CallID: "b", Output: "ok"},
		{Type: "function_call_output", CallID: "a", RawOutput: json.RawMessage(output)},
		{Type: "function_call_output", CallID: "c", Output: "invalid arguments"},
	})
	customToolFields{"code_execute": "code"}.encodeHistory(items)
	assert.JSONEq(t, `{"type":"custom_tool_call","name":"code_execute","call_id":"a","input":"return 1"}`, string(mustJSON(t, items[0])))
	assert.JSONEq(t, `{"type":"custom_tool_call_output","call_id":"a","output":`+output+`}`, string(mustJSON(t, items[4])))
	assert.NotNil(t, items[1].OfFunctionCall)
	assert.NotNil(t, items[2].OfFunctionCall)
	assert.NotNil(t, items[3].OfFunctionCallOutput)
	assert.NotNil(t, items[5].OfFunctionCallOutput)
}

func TestCustomToolRejectsUnexpectedOrIncompleteInput(t *testing.T) {
	for _, item := range []map[string]any{
		{"type": "custom_tool_call", "name": "bash", "call_id": "a", "input": "hello"},
		{"type": "custom_tool_call", "name": "code_execute", "call_id": "a"},
		{"type": "custom_tool_call", "name": "code_execute", "call_id": "a", "status": "incomplete", "input": "return 1"},
	} {
		thread := newThreadWithUserMessage(llmtypes.Config{}, "custom", "run the script")
		stream := responseStreamFromMaps(t, []map[string]any{
			{"type": "response.output_item.done", "item": item}, completedEvent("resp_1"),
		})
		result, err := thread.readStream(t.Context(), stream, &captureStreamHandler{}, "gpt-6.3-astra",
			llmtypes.MessageOpt{}, new(false), customToolFields{"code_execute": "code"})
		require.ErrorContains(t, err, "custom tool call")
		assert.Nil(t, result.complete, "invalid input must not reach dispatch")
	}
}
