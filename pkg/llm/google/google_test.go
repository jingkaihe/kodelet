package google

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"sync"
	"testing"

	"github.com/invopop/jsonschema"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"google.golang.org/genai"

	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

// fakeStream replays scripted response streams and records each request.
type fakeStream struct {
	mu        sync.Mutex
	responses [][]*genai.GenerateContentResponse
	errs      []error
	requests  []json.RawMessage
	configs   []*genai.GenerateContentConfig
	models    []string
}

func (f *fakeStream) generate(_ context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig) iter.Seq2[*genai.GenerateContentResponse, error] {
	f.mu.Lock()
	index := len(f.requests)
	raw, _ := json.Marshal(contents)
	f.requests = append(f.requests, raw)
	f.configs = append(f.configs, config)
	f.models = append(f.models, model)
	f.mu.Unlock()
	return func(yield func(*genai.GenerateContentResponse, error) bool) {
		if index >= len(f.responses) {
			yield(nil, errors.Errorf("unexpected request %d", index+1))
			return
		}
		for _, chunk := range f.responses[index] {
			if !yield(chunk, nil) {
				return
			}
		}
		if index < len(f.errs) && f.errs[index] != nil {
			yield(nil, f.errs[index])
		}
	}
}

func (f *fakeStream) request(t *testing.T, index int) []*genai.Content {
	t.Helper()
	require.Less(t, index, len(f.requests))
	var contents []*genai.Content
	require.NoError(t, json.Unmarshal(f.requests[index], &contents))
	return contents
}

type echoTool struct{ name string }

func (e echoTool) GenerateSchema() *jsonschema.Schema { return &jsonschema.Schema{} }
func (e echoTool) RawInputSchema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{"path": map[string]any{"type": "string"}},
		"required":   []any{"path"},
	}
}
func (e echoTool) Name() string                                { return e.name }
func (e echoTool) Description() string                         { return "echo " + e.name }
func (e echoTool) ValidateInput(tooltypes.State, string) error { return nil }
func (e echoTool) Execute(_ context.Context, _ tooltypes.State, input string) tooltypes.ToolResult {
	if strings.Contains(input, "fail") {
		return tooltypes.BaseToolResult{Error: e.name + " failed"}
	}
	return tooltypes.BaseToolResult{Result: e.name + " read " + input}
}
func (e echoTool) TracingKVs(string) ([]attribute.KeyValue, error) { return nil, nil }

func newTestThread(t *testing.T, stream *fakeStream, toolNames ...string) *Thread {
	t.Helper()
	config := llmtypes.Config{
		Provider:        "google",
		Model:           "gemini-4-neon",
		ReasoningEffort: "high",
		AllowedTools:    toolNames,
		Retry:           llmtypes.RetryConfig{Attempts: 3, InitialDelay: 1, MaxDelay: 1},
		Google:          &llmtypes.GoogleConfig{Platform: "vertex"},
	}
	config, err := normalizeConfig(config)
	require.NoError(t, err)
	thread := newThread(config, PlatformVertex, stream.generate)
	extensionTools := make([]tooltypes.Tool, 0, len(toolNames))
	for _, name := range toolNames {
		extensionTools = append(extensionTools, echoTool{name: name})
	}
	thread.SetState(tools.NewBasicState(t.Context(),
		tools.WithLLMConfig(config),
		tools.WithExtensionTools(extensionTools),
	))
	return thread
}

func toolLoopStream() *fakeStream {
	return &fakeStream{responses: [][]*genai.GenerateContentResponse{
		{
			chunkOf(&genai.Part{Text: "Planning", Thought: true}),
			chunkOf(&genai.Part{
				FunctionCall:     &genai.FunctionCall{ID: "call_a", Name: "first_tool", Args: map[string]any{"path": "a"}},
				ThoughtSignature: []byte("signature-a"),
			}),
			chunkOf(&genai.Part{FunctionCall: &genai.FunctionCall{Name: "second_tool", Args: map[string]any{"path": "fail"}}}),
			finishChunk(genai.FinishReasonStop, &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount:        1000,
				CachedContentTokenCount: 200,
				CandidatesTokenCount:    50,
				ThoughtsTokenCount:      30,
			}, &genai.Part{}),
		},
		{
			chunkOf(&genai.Part{Text: "Done"}),
			chunkOf(&genai.Part{Text: " now"}),
			finishChunk(genai.FinishReasonStop, &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount:     1500,
				CandidatesTokenCount: 10,
			}, &genai.Part{ThoughtSignature: []byte("signature-b")}),
		},
	}}
}

func TestSendMessageReplaysThoughtSignaturesAcrossToolCalls(t *testing.T) {
	stream := toolLoopStream()
	thread := newTestThread(t, stream, "first_tool", "second_tool")
	handler := &recordingStreamHandler{}

	output, err := thread.SendMessage(t.Context(), "read both files", handler, llmtypes.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)
	assert.Equal(t, "Done now", output)

	require.Len(t, stream.requests, 2)
	config := stream.configs[0]
	require.NotNil(t, config.ThinkingConfig)
	assert.Equal(t, genai.ThinkingLevelHigh, config.ThinkingConfig.ThinkingLevel)
	assert.True(t, config.ThinkingConfig.IncludeThoughts)
	assert.Nil(t, config.ThinkingConfig.ThinkingBudget, "Gemini 4 rejects a budget combined with a level")
	assert.Zero(t, config.MaxOutputTokens, "thinking counts against the output limit, so none is imposed")
	require.NotNil(t, config.SystemInstruction)
	require.Len(t, config.Tools, 1)
	var names []string
	for _, declaration := range config.Tools[0].FunctionDeclarations {
		names = append(names, declaration.Name)
		assert.Equal(t, "object", declaration.ParametersJsonSchema.(map[string]any)["type"])
	}
	assert.ElementsMatch(t, []string{"first_tool", "second_tool"}, names)
	assert.Equal(t, []string{"gemini-4-neon", "gemini-4-neon"}, stream.models)

	replay := stream.request(t, 1)
	require.Len(t, replay, 3)
	assert.Equal(t, genai.RoleUser, replay[0].Role)
	assert.Equal(t, "read both files", replay[0].Parts[len(replay[0].Parts)-1].Text)

	model := replay[1]
	assert.Equal(t, genai.RoleModel, model.Role)
	require.Len(t, model.Parts, 3, "the empty stream terminator is not replayed")
	assert.True(t, model.Parts[0].Thought)
	assert.Equal(t, []byte("signature-a"), model.Parts[1].ThoughtSignature)
	assert.Equal(t, "call_a", model.Parts[1].FunctionCall.ID)
	assert.Empty(t, model.Parts[2].ThoughtSignature)
	generatedID := model.Parts[2].FunctionCall.ID
	assert.True(t, strings.HasPrefix(generatedID, "call_"))

	results := replay[2]
	assert.Equal(t, genai.RoleUser, results.Role)
	require.Len(t, results.Parts, 2)
	first, second := results.Parts[0].FunctionResponse, results.Parts[1].FunctionResponse
	require.NotNil(t, first)
	require.NotNil(t, second)
	assert.Equal(t, "call_a", first.ID)
	assert.Equal(t, "first_tool", first.Name)
	assert.Contains(t, first.Response["output"], `first_tool read {"path":"a"}`)
	assert.Equal(t, generatedID, second.ID)
	assert.Equal(t, "second_tool", second.Name)
	assert.Contains(t, second.Response["error"], "second_tool failed", "failures use Gemini's error key")

	final := thread.messages[len(thread.messages)-1]
	require.Len(t, final.Parts, 1)
	assert.Equal(t, "Done now", final.Parts[0].Text)
	assert.Equal(t, []byte("signature-b"), final.Parts[0].ThoughtSignature)

	usage := thread.GetUsage()
	assert.Equal(t, 2300, usage.InputTokens)
	assert.Equal(t, 200, usage.CacheReadInputTokens)
	assert.Equal(t, 90, usage.OutputTokens, "thinking is billed as output")
	assert.InDelta(t, 2300*0.000003, usage.InputCost, 1e-12)
	assert.InDelta(t, 200*0.00000015, usage.CacheReadCost, 1e-12)
	assert.InDelta(t, 90*0.000015, usage.OutputCost, 1e-12)
	assert.Equal(t, 1510, usage.CurrentContextWindow)
	assert.Equal(t, 1_048_576, usage.MaxContextWindow)
	require.NotNil(t, usage.ContextBreakdown)
	assert.Len(t, usage.ContextBreakdown.Tools, 2)

	assert.Equal(t, "thinking-start", handler.events[0])
	assert.Contains(t, handler.events, `tool-use:call_a:first_tool:{"path":"a"}`)
	assert.Contains(t, handler.events, "tool-result:call_a:first_tool")
	assert.Equal(t, []string{"text-delta:Done", "text-delta: now", "content-end", "done"}, handler.events[len(handler.events)-4:])
}

func TestSendMessageWithoutStreamingHandler(t *testing.T) {
	stream := &fakeStream{responses: [][]*genai.GenerateContentResponse{{
		chunkOf(&genai.Part{Text: "Considering", Thought: true}),
		finishChunk(genai.FinishReasonStop, nil, &genai.Part{Text: "Answer"}),
	}}}
	thread := newTestThread(t, stream)
	handler := &llmtypes.StringCollectorHandler{Silent: true}

	output, err := thread.SendMessage(t.Context(), "question", handler, llmtypes.MessageOpt{NoToolUse: true, DisableUsageLog: true})
	require.NoError(t, err)
	assert.Equal(t, "Answer", output)
	assert.Equal(t, "Answer", handler.CollectedText())
	assert.Nil(t, stream.configs[0].Tools)
}

func TestSendMessageUsesWeakModel(t *testing.T) {
	stream := &fakeStream{responses: [][]*genai.GenerateContentResponse{{
		finishChunk(genai.FinishReasonStop, nil, &genai.Part{Text: "ok"}),
	}}}
	thread := newTestThread(t, stream)
	thread.Config.WeakModel = "gemini-4-hydrogen"

	_, err := thread.SendMessage(t.Context(), "hi", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{
		UseWeakModel: true, NoToolUse: true, DisableUsageLog: true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"gemini-4-hydrogen"}, stream.models)
}

func TestSendMessageReportsUnusableFinishReasons(t *testing.T) {
	for _, tc := range []struct {
		name   string
		chunk  *genai.GenerateContentResponse
		expect string
	}{
		{
			name:   "safety",
			chunk:  &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{FinishReason: genai.FinishReasonSafety, FinishMessage: "blocked"}}},
			expect: "finish reason SAFETY: blocked",
		},
		{
			name:   "malformed call",
			chunk:  &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{FinishReason: genai.FinishReasonMalformedFunctionCall}}},
			expect: "finish reason MALFORMED_FUNCTION_CALL",
		},
		{
			name:   "output limit",
			chunk:  &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{FinishReason: genai.FinishReasonMaxTokens}}},
			expect: "output token limit",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &fakeStream{responses: [][]*genai.GenerateContentResponse{{tc.chunk}}}
			thread := newTestThread(t, stream)
			_, err := thread.SendMessage(t.Context(), "hi", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{DisableUsageLog: true})
			require.ErrorContains(t, err, tc.expect)
		})
	}
}

func TestGenerateRetriesBeforeOutputIsEmitted(t *testing.T) {
	stream := &fakeStream{
		responses: [][]*genai.GenerateContentResponse{
			{},
			{finishChunk(genai.FinishReasonStop, nil, &genai.Part{Text: "recovered"})},
		},
		errs: []error{genai.APIError{Code: 503, Message: "overloaded"}},
	}
	thread := newTestThread(t, stream)

	output, err := thread.SendMessage(t.Context(), "hi", &recordingStreamHandler{}, llmtypes.MessageOpt{NoToolUse: true, DisableUsageLog: true})
	require.NoError(t, err)
	assert.Equal(t, "recovered", output)
	assert.Len(t, stream.requests, 2)
}

func TestGenerateDoesNotRetryAfterStreamingOutput(t *testing.T) {
	stream := &fakeStream{
		responses: [][]*genai.GenerateContentResponse{
			{chunkOf(&genai.Part{Text: "partial"})},
			{finishChunk(genai.FinishReasonStop, nil, &genai.Part{Text: "duplicate"})},
		},
		errs: []error{genai.APIError{Code: 503, Message: "overloaded"}},
	}
	thread := newTestThread(t, stream)

	_, err := thread.SendMessage(t.Context(), "hi", &recordingStreamHandler{}, llmtypes.MessageOpt{NoToolUse: true, DisableUsageLog: true})
	require.ErrorContains(t, err, "overloaded")
	assert.Len(t, stream.requests, 1, "a retry would repeat text the user already saw")
}

func TestGenerateDoesNotRetryClientErrors(t *testing.T) {
	stream := &fakeStream{
		responses: [][]*genai.GenerateContentResponse{{}},
		errs:      []error{genai.APIError{Code: 400, Message: "Function call is missing a thought_signature"}},
	}
	thread := newTestThread(t, stream)

	_, err := thread.SendMessage(t.Context(), "hi", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{DisableUsageLog: true})
	require.ErrorContains(t, err, "thought_signature")
	assert.Len(t, stream.requests, 1)
}

func TestIsRetryableError(t *testing.T) {
	assert.True(t, isRetryableError(genai.APIError{Code: 429}))
	assert.True(t, isRetryableError(errors.Wrap(genai.APIError{Code: 500}, "wrapped")))
	assert.False(t, isRetryableError(genai.APIError{Code: 404}))
	assert.False(t, isRetryableError(context.Canceled))
	assert.False(t, isRetryableError(errors.New("plain")))
}

type imageToolResult struct {
	tooltypes.BaseToolResult
	parts []tooltypes.ToolResultContentPart
}

func (r imageToolResult) ContentParts() []tooltypes.ToolResultContentPart { return r.parts }

func TestFunctionResponsePartCarriesImages(t *testing.T) {
	call := toolCall{id: "call_1", name: "view_image"}
	part := functionResponsePart(call, imageToolResult{
		BaseToolResult: tooltypes.BaseToolResult{Result: "Image artifact: chart"},
		parts: []tooltypes.ToolResultContentPart{
			{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: "data:image/png;base64,iVBORw0KGgo="},
			{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: "https://example.com/not-inline.png"},
			{Type: tooltypes.ToolResultContentPartTypeText, Text: "ignored"},
		},
	})

	response := part.FunctionResponse
	require.NotNil(t, response)
	assert.Equal(t, "call_1", response.ID)
	assert.Equal(t, "view_image", response.Name)
	require.Len(t, response.Parts, 1)
	assert.Equal(t, "image/png", response.Parts[0].InlineData.MIMEType)
	assert.Equal(t, []byte("\x89PNG\r\n\x1a\n"), response.Parts[0].InlineData.Data)
	output := response.Response["output"].(string)
	assert.Contains(t, output, "Image artifact: chart")
	assert.Contains(t, output, "An image could not be delivered to the model.")
}

func TestSwapContextArchivesHistory(t *testing.T) {
	thread := newTestThread(t, &fakeStream{})
	thread.messages = []*genai.Content{
		genai.NewContentFromText("first", genai.RoleUser),
		genai.NewContentFromText("reply", genai.RoleModel),
	}

	require.NoError(t, thread.SwapContext(t.Context(), "summary of work"))

	require.Len(t, thread.messages, 1)
	assert.Equal(t, genai.RoleUser, thread.messages[0].Role)
	assert.Equal(t, "summary of work", thread.messages[0].Parts[0].Text)
	history := thread.GetCompactionHistory()
	require.NotNil(t, history)
	require.Len(t, history.Segments, 1)
	assert.Equal(t, "summary of work", history.Segments[0].Marker.Summary)
	archived, err := DeserializeMessages(history.Segments[0].RawMessages)
	require.NoError(t, err)
	assert.Len(t, archived, 2)
}

func TestNormalizeConfigValidatesReasoningEffort(t *testing.T) {
	config, err := normalizeConfig(llmtypes.Config{})
	require.NoError(t, err)
	assert.Equal(t, "google", config.Provider)
	assert.Equal(t, "gemini-4-neon", config.Model)
	assert.Equal(t, "medium", config.ReasoningEffort)

	_, err = normalizeConfig(llmtypes.Config{ReasoningEffort: "max"})
	require.ErrorContains(t, err, "not supported by the google provider")
}

func TestGetMessages(t *testing.T) {
	thread := newTestThread(t, &fakeStream{})
	thread.messages = []*genai.Content{
		genai.NewContentFromText("question", genai.RoleUser),
		{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "hidden", Thought: true},
			{Text: "answer"},
			{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "bash", Args: map[string]any{"command": "ls"}}},
		}},
		{Role: genai.RoleUser, Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{ID: "call_1", Name: "bash", Response: map[string]any{"output": "files"}}}}},
	}

	messages, err := thread.GetMessages()
	require.NoError(t, err)
	assert.Equal(t, []llmtypes.Message{
		{Role: "user", Content: "question"},
		{Role: "assistant", Content: "answer"},
		{Role: "assistant", Content: `{"command":"ls"}`},
		{Role: "assistant", Content: "files"},
	}, messages)
}
