package google

import (
	"context"
	"encoding/json"
	"iter"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
	return map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}
}

func (e echoTool) Name() string { return e.name }

func (e echoTool) Description() string { return "echo " + e.name }

func (e echoTool) ValidateInput(tooltypes.State, string) error { return nil }

func (e echoTool) Execute(ctx context.Context, _ tooltypes.State, input string) tooltypes.ToolResult {
	if strings.Contains(input, "wait") {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		return tooltypes.BaseToolResult{Error: e.name + " timed out"}
	}
	if strings.Contains(input, "fail") {
		return tooltypes.BaseToolResult{Error: e.name + " failed"}
	}
	return tooltypes.BaseToolResult{Result: e.name + " read " + input}
}

func (e echoTool) TracingKVs(string) ([]attribute.KeyValue, error) { return nil, nil }

func newTestThread(t *testing.T, stream *fakeStream, toolNames ...string) *Thread {
	t.Helper()
	config, err := normalizeConfig(llmtypes.Config{
		Provider:        "google",
		Model:           "gemini-4-neon",
		ReasoningEffort: "high",
		AllowedTools:    toolNames,
		Retry:           llmtypes.RetryConfig{Attempts: 3, InitialDelay: 1, MaxDelay: 1},
		Google:          &llmtypes.GoogleConfig{Platform: "vertex"},
	})
	require.NoError(t, err)
	thread := newThread(config, PlatformVertex, stream.generate)
	var extensionTools []tooltypes.Tool
	for _, name := range toolNames {
		extensionTools = append(extensionTools, echoTool{name: name})
	}
	thread.SetState(tools.NewBasicState(t.Context(), tools.WithLLMConfig(config), tools.WithExtensionTools(extensionTools)))
	return thread
}

// toolLoopStream scripts parallel calls, where only the first carries a
// signature and the second lacks an ID, followed by a final answer.
func toolLoopStream() *fakeStream {
	return &fakeStream{responses: [][]*genai.GenerateContentResponse{
		{
			chunkOf(&genai.Part{Text: "Planning", Thought: true}),
			chunkOf(&genai.Part{
				FunctionCall:     &genai.FunctionCall{ID: "call_a", Name: "first_tool", Args: map[string]any{"path": "a"}},
				ThoughtSignature: []byte("signature-a"),
			}),
			chunkOf(&genai.Part{FunctionCall: &genai.FunctionCall{Name: "second_tool", Args: map[string]any{"path": "fail"}}}),
			stopChunk(&genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount:        1000,
				CachedContentTokenCount: 200,
				CandidatesTokenCount:    50,
				ThoughtsTokenCount:      30,
			}, &genai.Part{}),
		},
		{
			chunkOf(&genai.Part{Text: "Done"}),
			stopChunk(&genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1500, CandidatesTokenCount: 10},
				&genai.Part{Text: " now"}, &genai.Part{ThoughtSignature: []byte("signature-b")}),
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
	assert.Equal(t, &genai.ThinkingConfig{IncludeThoughts: true, ThinkingLevel: genai.ThinkingLevelHigh}, config.ThinkingConfig)
	assert.Zero(t, config.MaxOutputTokens)
	require.NotNil(t, config.SystemInstruction)
	require.Len(t, config.Tools, 1)
	assert.Len(t, config.Tools[0].FunctionDeclarations, 2)

	replay := stream.request(t, 1)
	require.Len(t, replay, 3)
	model := replay[1]
	require.Len(t, model.Parts, 3, "the empty stream terminator is not replayed")
	assert.True(t, model.Parts[0].Thought)
	assert.Equal(t, []byte("signature-a"), model.Parts[1].ThoughtSignature)
	assert.Empty(t, model.Parts[2].ThoughtSignature)
	generatedID := model.Parts[2].FunctionCall.ID
	assert.True(t, strings.HasPrefix(generatedID, "call_"))

	results := replay[2]
	assert.Equal(t, genai.RoleUser, results.Role)
	require.Len(t, results.Parts, 2)
	first, second := results.Parts[0].FunctionResponse, results.Parts[1].FunctionResponse
	assert.Equal(t, "call_a", first.ID)
	assert.Equal(t, "first_tool", first.Name)
	assert.Contains(t, first.Response["output"], `first_tool read {"path":"a"}`)
	assert.Equal(t, generatedID, second.ID)
	assert.Contains(t, second.Response["error"], "second_tool failed")

	final := thread.messages[len(thread.messages)-1]
	assert.Equal(t, []*genai.Part{{Text: "Done now", ThoughtSignature: []byte("signature-b")}}, final.Parts)

	usage := thread.GetUsage()
	assert.Equal(t, 2300, usage.InputTokens)
	assert.Equal(t, 200, usage.CacheReadInputTokens)
	assert.Equal(t, 90, usage.OutputTokens, "thinking is billed as output")
	assert.InDelta(t, 2300*0.000003+200*0.00000015+90*0.000015, usage.TotalCost(), 1e-12)
	assert.Equal(t, 1510, usage.CurrentContextWindow)
	assert.Equal(t, 1_048_576, usage.MaxContextWindow)
	require.NotNil(t, usage.ContextBreakdown)
	assert.Len(t, usage.ContextBreakdown.Tools, 2)

	assert.Contains(t, handler.events, `tool-use:call_a:first_tool:{"path":"a"}`)
	assert.Contains(t, handler.events, "tool-result:call_a:first_tool")
	assert.Equal(t, []string{"text-delta:Done", "text-delta: now", "content-end", "done"}, handler.events[len(handler.events)-4:])
}

func TestRecipeRestrictsAdvertisedTools(t *testing.T) {
	stream := &fakeStream{responses: [][]*genai.GenerateContentResponse{{
		stopChunk(nil, &genai.Part{Text: "done"}),
	}}}
	thread := newTestThread(t, stream, "bash", "file_read")
	thread.SetCommandConfig(llmtypes.Config{RecipeName: "limited", AllowedTools: []string{"bash"}, RecipeToolRestriction: true})
	_, err := thread.SendMessage(t.Context(), "restricted", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)
	require.Len(t, stream.configs, 1)
	require.Len(t, stream.configs[0].Tools, 1)
	declarations := stream.configs[0].Tools[0].FunctionDeclarations
	require.Len(t, declarations, 1)
	assert.Equal(t, "bash", declarations[0].Name)
}

func TestSendMessageWithoutStreamingHandler(t *testing.T) {
	stream := &fakeStream{responses: [][]*genai.GenerateContentResponse{{
		chunkOf(&genai.Part{Text: "Considering", Thought: true}),
		stopChunk(nil, &genai.Part{Text: "Answer"}),
	}}}
	thread := newTestThread(t, stream)
	thread.Config.ReasoningEffort = "xhigh"
	thread.Config.WeakModel = "gemini-3.8-flash"
	handler := &llmtypes.StringCollectorHandler{Silent: true}

	output, err := thread.SendMessage(t.Context(), "question", handler, llmtypes.MessageOpt{
		NoToolUse: true, UseWeakModel: true, DisableUsageLog: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "Answer", output)
	assert.Equal(t, "Answer", handler.CollectedText())
	assert.Nil(t, stream.configs[0].Tools)
	assert.Equal(t, []string{"gemini-3.8-flash"}, stream.models)
	assert.Equal(t, genai.ThinkingLevelHigh, stream.configs[0].ThinkingConfig.ThinkingLevel,
		"the level follows the requested model, not the main one")
}

func TestSendMessageReportsUnusableFinishReasons(t *testing.T) {
	text := &genai.Part{Text: "partial"}
	call := &genai.Part{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "first_tool"}}
	for _, tc := range []struct {
		name   string
		reason genai.FinishReason
		parts  []*genai.Part
		expect string
	}{
		{name: "safety", reason: genai.FinishReasonSafety, expect: "finish reason SAFETY: blocked"},
		{name: "token limit without text", reason: genai.FinishReasonMaxTokens, expect: "output token limit"},
		{name: "token limit with a call", reason: genai.FinishReasonMaxTokens, parts: []*genai.Part{text, call}, expect: "output token limit"},
		{name: "token limit after text", reason: genai.FinishReasonMaxTokens, parts: []*genai.Part{text}},
		{name: "unexpected tool call", reason: genai.FinishReasonUnexpectedToolCall, parts: []*genai.Part{call}, expect: "UNEXPECTED_TOOL_CALL"},
		{name: "malformed call after text", reason: genai.FinishReasonMalformedFunctionCall, parts: []*genai.Part{text}, expect: "MALFORMED_FUNCTION_CALL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chunk := chunkOf(tc.parts...)
			chunk.Candidates[0].FinishReason, chunk.Candidates[0].FinishMessage = tc.reason, "blocked"
			stream := &fakeStream{responses: [][]*genai.GenerateContentResponse{{chunk}}}
			handler := &recordingStreamHandler{}
			thread := newTestThread(t, stream, "first_tool")

			output, err := thread.SendMessage(t.Context(), "hi", handler, llmtypes.MessageOpt{DisableUsageLog: true})
			assert.NotContains(t, strings.Join(handler.events, "\n"), "tool-use:", "calls from an unfinished turn never run")
			if tc.expect == "" {
				require.NoError(t, err)
				assert.Equal(t, "partial", output)
				return
			}
			require.ErrorContains(t, err, tc.expect)
			require.Len(t, thread.messages, 1, "a rejected turn is not replayed")
			assert.Equal(t, genai.RoleUser, thread.messages[0].Role)
		})
	}
}

func TestGenerateRetriesOnlyBeforeOutput(t *testing.T) {
	overloaded := genai.APIError{Code: 503, Message: "overloaded"}
	partial := []*genai.GenerateContentResponse{chunkOf(&genai.Part{Text: "partial"})}
	for _, tc := range []struct {
		name         string
		firstAttempt []*genai.GenerateContentResponse
		firstErr     error
		wantRequests int
		wantErr      string
	}{
		{name: "error before output", firstErr: overloaded, wantRequests: 2},
		{name: "error after output", firstAttempt: partial, firstErr: overloaded, wantRequests: 1, wantErr: "overloaded"},
		{
			name:         "truncated before output",
			firstAttempt: []*genai.GenerateContentResponse{chunkOf(&genai.Part{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "bash"}})},
			wantRequests: 2,
		},
		{name: "truncated after output", firstAttempt: partial, wantRequests: 1, wantErr: "ended before a finish reason"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &fakeStream{
				responses: [][]*genai.GenerateContentResponse{tc.firstAttempt, {stopChunk(nil, &genai.Part{Text: "recovered"})}},
				errs:      []error{tc.firstErr},
			}
			handler := &recordingStreamHandler{}
			output, err := newTestThread(t, stream).SendMessage(t.Context(), "hi", handler, llmtypes.MessageOpt{DisableUsageLog: true})
			assert.Len(t, stream.requests, tc.wantRequests)
			assert.NotContains(t, strings.Join(handler.events, "\n"), "tool-use:", "calls from an unfinished turn never run")
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "recovered", output)
		})
	}
}

func TestPreTurnCompactionKeepsIncomingMessage(t *testing.T) {
	stream := &fakeStream{responses: [][]*genai.GenerateContentResponse{
		{stopChunk(nil, &genai.Part{Text: "summary of earlier work"})},
		{stopChunk(nil, &genai.Part{Text: "answer"})},
	}}
	thread := newTestThread(t, stream)
	thread.messages = sampleHistory()
	thread.Usage.CurrentContextWindow, thread.Usage.MaxContextWindow = 900, 1000
	handler := &recordingStreamHandler{}

	_, err := thread.SendMessage(t.Context(), "new question", handler, llmtypes.MessageOpt{
		NoToolUse: true, CompactRatio: 0.8, DisableUsageLog: true,
		Images: []string{"data:image/png;base64,iVBORw0KGgo="},
	})
	require.NoError(t, err)

	require.Len(t, stream.requests, 2)
	assert.NotContains(t, string(stream.requests[0]), "new question", "compaction summarizes only earlier history")
	answer := stream.request(t, 1)
	require.Len(t, answer, 2)
	assert.Equal(t, "summary of earlier work", answer[0].Parts[0].Text)
	assert.Equal(t, []*genai.Part{
		{InlineData: &genai.Blob{MIMEType: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")}},
		{Text: "new question"},
	}, answer[1].Parts)
	assert.Contains(t, handler.events, "compaction:before-current-user=true")
}

func TestFailedExchangeLeavesReplayableHistory(t *testing.T) {
	stream := &fakeStream{responses: [][]*genai.GenerateContentResponse{
		{stopChunk(nil, &genai.Part{
			FunctionCall:     &genai.FunctionCall{ID: "call_1", Name: "first_tool", Args: map[string]any{"path": "wait"}},
			ThoughtSignature: []byte("signature"),
		})},
		{stopChunk(nil, &genai.Part{Text: "recovered"})},
	}}
	thread := newTestThread(t, stream, "first_tool")
	handler := &llmtypes.StringCollectorHandler{Silent: true}
	opt := llmtypes.MessageOpt{DisableUsageLog: true}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := thread.SendMessage(ctx, "first", handler, opt)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	output, err := thread.SendMessage(t.Context(), "second", handler, opt)
	require.NoError(t, err)
	assert.Equal(t, "recovered", output)
	for _, content := range stream.request(t, 1) {
		for _, part := range content.Parts {
			assert.Nil(t, part.FunctionCall, "a call without a result is not replayed")
		}
	}
}

func TestIsRetryableError(t *testing.T) {
	assert.True(t, isRetryableError(genai.APIError{Code: 429}))
	assert.True(t, isRetryableError(errors.Wrap(genai.APIError{Code: 500}, "wrapped")))
	assert.True(t, isRetryableError(errIncompleteStream))
	assert.False(t, isRetryableError(genai.APIError{Code: 400}))
	assert.False(t, isRetryableError(context.Canceled))
	assert.False(t, isRetryableError(errors.New("plain")))
}

type imageToolResult struct {
	tooltypes.BaseToolResult
	parts []tooltypes.ToolResultContentPart
}

func (r imageToolResult) ContentParts() []tooltypes.ToolResultContentPart { return r.parts }

func TestFunctionResponsePartCarriesImages(t *testing.T) {
	part := functionResponsePart(toolCall{id: "call_1", name: "view_image"}, imageToolResult{
		BaseToolResult: tooltypes.BaseToolResult{Result: "Image artifact: chart"},
		parts: []tooltypes.ToolResultContentPart{
			{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: "data:image/png;base64,iVBORw0KGgo="},
			{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: "data:image/gif;base64,R0lGODlh"},
		},
	})

	response := part.FunctionResponse
	assert.Equal(t, "call_1", response.ID)
	assert.Equal(t, []*genai.FunctionResponsePart{{
		InlineData: &genai.FunctionResponseBlob{MIMEType: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")},
	}}, response.Parts)
	assert.Contains(t, response.Response["output"], "Image artifact: chart")
	assert.Contains(t, response.Response["output"], "An image could not be delivered to the model: Gemini does not accept GIF images; use PNG, JPEG or WebP.")
}

func TestUndeliveredImageNotices(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.png")
	const refused = "https://user:pass@127.0.0.1:1/metrics.png?X-Amz-Signature=secret#frag"

	thread := newTestThread(t, &fakeStream{})
	thread.AddUserMessage(t.Context(), "look", "data:image/gif;base64,R0lGODlh", missing, refused)
	// Inline data gets the exact reason; fetch and file errors would reveal the host.
	const generic = " could not be delivered to the model: it could not be loaded, or is not a PNG, JPEG or WebP image."
	assert.Equal(t, []*genai.Part{
		{Text: "look"},
		{Text: "An image could not be delivered to the model: Gemini does not accept GIF images; use PNG, JPEG or WebP."},
		{Text: "Image " + missing + generic},
		{Text: "Image https://127.0.0.1:1/metrics.png" + generic},
	}, thread.messages[0].Parts, "notices follow the user's words, and no GIF is stored for replay")
}

func TestSwapContextArchivesHistory(t *testing.T) {
	thread := newTestThread(t, &fakeStream{})
	thread.messages = sampleHistory()

	require.NoError(t, thread.SwapContext(t.Context(), "summary of work"))

	assert.Equal(t, []*genai.Content{genai.NewContentFromText("summary of work", genai.RoleUser)}, thread.messages)
	history := thread.GetCompactionHistory()
	require.Len(t, history.Segments, 1)
	assert.Equal(t, "summary of work", history.Segments[0].Marker.Summary)
	archived, err := DeserializeMessages(history.Segments[0].RawMessages)
	require.NoError(t, err)
	assert.Len(t, archived, 3)
}

func TestNormalizeConfigDefaults(t *testing.T) {
	config, err := normalizeConfig(llmtypes.Config{})
	require.NoError(t, err)
	assert.Equal(t, "google", config.Provider)
	assert.Equal(t, "gemini-3.8-flash", config.Model)
	assert.Equal(t, "medium", config.ReasoningEffort)
}

// sampleHistory is a question, a model turn with a thought, text and a call,
// and the call's result.
func sampleHistory() []*genai.Content {
	return []*genai.Content{
		genai.NewContentFromText("question", genai.RoleUser),
		{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "\nconsidering", Thought: true},
			{Text: "answer"},
			{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "bash", Args: map[string]any{"command": "ls"}}},
		}},
		{Role: genai.RoleUser, Parts: []*genai.Part{
			{FunctionResponse: &genai.FunctionResponse{ID: "call_1", Name: "bash", Response: map[string]any{"output": "files"}}},
		}},
	}
}

func TestGetMessages(t *testing.T) {
	thread := newTestThread(t, &fakeStream{})
	thread.messages = sampleHistory()

	messages, err := thread.GetMessages()
	require.NoError(t, err)
	assert.Equal(t, []llmtypes.Message{
		{Role: "user", Content: "question"},
		{Role: "assistant", Content: "answer"},
		{Role: "assistant", Content: `{"command":"ls"}`},
		{Role: "assistant", Content: "files"},
	}, messages)
}
