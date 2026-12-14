package anthropic

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/invopop/jsonschema"
	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/auth"
	"github.com/jingkaihe/kodelet/pkg/codemode"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/db/migrations"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/steer"
	"github.com/jingkaihe/kodelet/pkg/telemetry/telemetrytest"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/jingkaihe/kodelet/pkg/llm/base"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

func TestGetMediaTypeFromExtension(t *testing.T) {
	tests := []struct {
		ext      string
		expected anthropic.Base64ImageSourceMediaType
		hasError bool
	}{
		{".jpg", anthropic.Base64ImageSourceMediaTypeImageJPEG, false},
		{".jpeg", anthropic.Base64ImageSourceMediaTypeImageJPEG, false},
		{".JPG", anthropic.Base64ImageSourceMediaTypeImageJPEG, false},
		{".JPEG", anthropic.Base64ImageSourceMediaTypeImageJPEG, false},
		{".png", anthropic.Base64ImageSourceMediaTypeImagePNG, false},
		{".PNG", anthropic.Base64ImageSourceMediaTypeImagePNG, false},
		{".gif", anthropic.Base64ImageSourceMediaTypeImageGIF, false},
		{".GIF", anthropic.Base64ImageSourceMediaTypeImageGIF, false},
		{".webp", anthropic.Base64ImageSourceMediaTypeImageWebP, false},
		{".WEBP", anthropic.Base64ImageSourceMediaTypeImageWebP, false},
		{".bmp", "", true},
		{".svg", "", true},
		{".txt", "", true},
		{"", "", true},
	}

	for _, test := range tests {
		t.Run(test.ext, func(t *testing.T) {
			result, err := getMediaTypeFromExtension(test.ext)
			if test.hasError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, test.expected, result)
			}
		})
	}
}

func TestNewMessageTracing(t *testing.T) {
	const streamStart = `event: message_start
data: {"type":"message_start","message":{"id":"msg_trace","type":"message","role":"assistant","model":"actual-model","content":[],"usage":{"input_tokens":10,"output_tokens":0,"cache_creation_input_tokens":3,"cache_read_input_tokens":7}}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}

`
	for _, tc := range []struct {
		name     string
		content  bool
		partial  bool
		thinking string
	}{
		{name: "metadata only"},
		{name: "content opted in", content: true},
		{name: "truncated stream", partial: true},
		{name: "reported thinking", thinking: "3"},
		{name: "reported zero thinking", thinking: "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, provider := telemetrytest.NewRecorder(t, tc.content)
			collectMetrics := telemetrytest.NewMetricsRecorder(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				stream := streamStart
				if tc.thinking != "" {
					stream = strings.Replace(stream, `"output_tokens":5`, fmt.Sprintf(`"output_tokens":5,"output_tokens_details":{"thinking_tokens":%s}`, tc.thinking), 1)
				}
				_, _ = io.WriteString(w, stream)
				if !tc.partial {
					_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
				}
			}))
			defer server.Close()
			thread := &Thread{
				Thread: base.NewThread(llmtypes.Config{Model: "primary"}, "conv-trace"),
				client: anthropic.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test")),
			}
			thread.Usage.InputTokens = 999
			ctx, invocation := thread.CreateMessageSpan(t.Context(), provider.Tracer("test"), "secret", llmtypes.MessageOpt{})
			_, err := thread.NewMessage(ctx, anthropic.MessageNewParams{
				Model: "requested-model", MaxTokens: 100,
				System:   []anthropic.TextBlockParam{{Text: "private system"}},
				Messages: []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("private input"))},
			}, &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{})
			thread.FinalizeMessageSpan(invocation, err)
			spans := recorder.Ended()
			require.Len(t, spans, 2)
			model := spans[0]
			assert.Equal(t, "chat requested-model", model.Name())
			assert.Equal(t, invocation.SpanContext().SpanID(), model.Parent().SpanID())
			attrs := make(map[attribute.Key]attribute.Value)
			for _, attr := range model.Attributes() {
				attrs[attr.Key] = attr.Value
			}
			_, systemCaptured := attrs["system.0"]
			_, inputCaptured := attrs["message.0.content"]
			assert.Equal(t, tc.content, systemCaptured)
			assert.Equal(t, tc.content, inputCaptured)
			if tc.partial {
				require.ErrorContains(t, err, "message_stop")
				assert.Equal(t, codes.Error, model.Status().Code)
			} else {
				require.NoError(t, err)
				assert.Equal(t, codes.Ok, model.Status().Code)
				assert.Equal(t, int64(20), attrs["gen_ai.usage.input_tokens"].AsInt64())
				assert.Equal(t, int64(5), attrs["gen_ai.usage.output_tokens"].AsInt64())
				assert.Equal(t, int64(7), attrs["gen_ai.usage.cache_read.input_tokens"].AsInt64())
				assert.Equal(t, int64(3), attrs["gen_ai.usage.cache_write.input_tokens"].AsInt64())
				assert.Equal(t, "actual-model", attrs["gen_ai.response.model"].AsString())
				assert.Equal(t, "msg_trace", attrs["gen_ai.response.id"].AsString())
				thinking, reported := attrs["gen_ai.usage.reasoning.output_tokens"]
				assert.Equal(t, tc.thinking != "", reported)
				if reported {
					assert.Equal(t, tc.thinking, strconv.FormatInt(thinking.AsInt64(), 10))
				}
			}
			metrics := collectMetrics()
			require.Contains(t, metrics, "kodelet.model.calls")
			calls := metrics["kodelet.model.calls"].Data.(metricdata.Sum[int64])
			require.Len(t, calls.DataPoints, 1)
			assert.EqualValues(t, 1, calls.DataPoints[0].Value)
		})
	}
}

func TestClientBaseURL(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "")
	config := llmtypes.Config{}
	assert.Empty(t, GetConfiguredBaseURL(config))
	assert.Empty(t, resolveClientBaseURL(config, false))
	assert.Equal(t, "https://api.githubcopilot.com", resolveClientBaseURL(config, true))

	config.Anthropic = &llmtypes.AnthropicConfig{
		Platform: "copilot",
		BaseURL:  "https://custom.example",
	}
	assert.Equal(t, "https://custom.example", GetConfiguredBaseURL(config))
	assert.Equal(t, "https://custom.example", resolveClientBaseURL(config, true))

	t.Setenv("ANTHROPIC_BASE_URL", "https://env.example")
	assert.Equal(t, "https://env.example", GetConfiguredBaseURL(config))
	assert.Equal(t, "https://env.example", resolveClientBaseURL(config, true))
}

func TestAnthropicThreadDeterministicHelpers(t *testing.T) {
	thread, err := NewAnthropicThread(llmtypes.Config{})
	require.NoError(t, err)
	assert.Equal(t, anthropic.ModelClaudeOpus4_7, thread.Config.Model)
	assert.Equal(t, "anthropic", thread.Provider())

	assert.False(t, isMessageToolUse(anthropic.NewUserMessage()))
	assert.False(t, isMessageToolUse(anthropic.NewUserMessage(anthropic.NewTextBlock("hello"))))
	assert.True(t, isMessageToolUse(anthropic.NewAssistantMessage(anthropic.NewToolUseBlock("toolu_1", map[string]any{"command": "pwd"}, "bash"))))
}

func TestAnthropicPromptCachePolicyUsesExplicitBreakpoints(t *testing.T) {
	params := anthropic.MessageNewParams{
		Tools: toAnthropicTools([]tooltypes.Tool{
			testTool{name: "file_read"},
			testTool{name: "bash"},
		}, false),
		System: []anthropic.TextBlockParam{
			{Text: "first system"},
			{Text: "last system"},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock("first user")),
			anthropic.NewAssistantMessage(anthropic.NewTextBlock("assistant")),
			anthropic.NewUserMessage(anthropic.NewToolResultBlock("toolu_1", "tool result", false)),
		},
	}
	params.Tools[0].OfTool.CacheControl = anthropic.NewCacheControlEphemeralParam()
	params.System[0].CacheControl = anthropic.NewCacheControlEphemeralParam()
	params.Messages[0].Content[0].OfText.CacheControl = anthropic.NewCacheControlEphemeralParam()
	params.Messages[2].Content[0].OfToolResult.CacheControl = anthropic.NewCacheControlEphemeralParam()

	applyAnthropicPromptCachePolicy(&params)

	assert.Empty(t, params.CacheControl.Type)
	assert.Empty(t, params.CacheControl.TTL)

	assert.Empty(t, params.Tools[0].OfTool.CacheControl.Type)
	assert.Equal(t, "ephemeral", string(params.Tools[1].OfTool.CacheControl.Type))

	assert.Empty(t, params.System[0].CacheControl.Type)
	assert.Equal(t, "ephemeral", string(params.System[1].CacheControl.Type))

	assert.Empty(t, params.Messages[0].Content[0].OfText.CacheControl.Type)
	assert.Empty(t, params.Messages[1].Content[0].OfText.CacheControl.Type)
	assert.Equal(t, "ephemeral", string(params.Messages[2].Content[0].OfToolResult.CacheControl.Type))
}

func TestAnthropicPromptCachePolicyCachesLastCacheableMessageBlock(t *testing.T) {
	params := anthropic.MessageNewParams{
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock("first"), anthropic.NewToolResultBlock("toolu_old", "old", false)),
			anthropic.NewAssistantMessage(anthropic.ContentBlockParamUnion{OfThinking: &anthropic.ThinkingBlockParam{Thinking: "uncacheable thinking", Signature: "sig"}}),
		},
	}
	params.Messages[0].Content[0].OfText.CacheControl = anthropic.NewCacheControlEphemeralParam()
	params.Messages[0].Content[1].OfToolResult.CacheControl = anthropic.NewCacheControlEphemeralParam()

	applyAnthropicPromptCachePolicy(&params)

	assert.Empty(t, params.Messages[0].Content[0].OfText.CacheControl.Type)
	assert.Equal(t, "ephemeral", string(params.Messages[0].Content[1].OfToolResult.CacheControl.Type))
	assert.Nil(t, params.Messages[1].Content[0].GetCacheControl())
}

func TestAnthropicProcessMessageExchangeUsesManualPromptCaching(t *testing.T) {
	var capturedRequest struct {
		CacheControl struct {
			Type string `json:"type"`
			TTL  string `json:"ttl"`
		} `json:"cache_control"`
		Tools []struct {
			Name         string `json:"name"`
			CacheControl struct {
				Type string `json:"type"`
				TTL  string `json:"ttl"`
			} `json:"cache_control"`
		} `json:"tools"`
		System []struct {
			Text         string `json:"text"`
			CacheControl struct {
				Type string `json:"type"`
				TTL  string `json:"ttl"`
			} `json:"cache_control"`
		} `json:"system"`
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type         string `json:"type"`
				Text         string `json:"text"`
				CacheControl struct {
					Type string `json:"type"`
					TTL  string `json:"ttl"`
				} `json:"cache_control"`
			} `json:"content"`
		} `json:"messages"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, r.Body.Close())
		require.NoError(t, json.Unmarshal(data, &capturedRequest))

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message_start\n" +
			`data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}` + "\n\n" +
			"event: content_block_start\n" +
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
			"event: content_block_delta\n" +
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"done"}}` + "\n\n" +
			"event: content_block_stop\n" +
			`data: {"type":"content_block_stop","index":0}` + "\n\n" +
			"event: message_delta\n" +
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":1,"output_tokens":1}}` + "\n\n" +
			"event: message_stop\n" +
			`data: {"type":"message_stop"}` + "\n\n"))
	}))
	defer server.Close()

	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{Provider: "anthropic", Model: "claude-sonnet-4-6"}, "conv-test"),
		client: anthropic.NewClient(
			option.WithBaseURL(server.URL),
			option.WithAPIKey("test-key"),
		),
		messages: []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("hello"))},
	}
	thread.SetState(tools.NewBasicState(
		context.Background(),
		tools.WithExtensionTools([]tooltypes.Tool{testTool{name: "first_tool"}, testTool{name: "second_tool"}}),
	))

	handler := &llmtypes.StringCollectorHandler{Silent: true}
	_, _, err := thread.processMessageExchange(context.Background(), handler, "claude-sonnet-4-6", 256, "system", llmtypes.MessageOpt{PromptCache: true, DisableUsageLog: true})
	require.NoError(t, err)

	assert.Empty(t, capturedRequest.CacheControl.Type)
	assert.Empty(t, capturedRequest.CacheControl.TTL)

	require.NotEmpty(t, capturedRequest.Tools)
	for _, tool := range capturedRequest.Tools[:len(capturedRequest.Tools)-1] {
		assert.Empty(t, tool.CacheControl.Type, "tool %s should not have an earlier cache breakpoint", tool.Name)
	}
	assert.Equal(t, "second_tool", capturedRequest.Tools[len(capturedRequest.Tools)-1].Name)
	assert.Equal(t, "ephemeral", capturedRequest.Tools[len(capturedRequest.Tools)-1].CacheControl.Type)

	require.Len(t, capturedRequest.System, 1)
	assert.Equal(t, "system", capturedRequest.System[0].Text)
	assert.Equal(t, "ephemeral", capturedRequest.System[0].CacheControl.Type)

	require.Len(t, capturedRequest.Messages, 1)
	require.Len(t, capturedRequest.Messages[0].Content, 1)
	assert.Equal(t, "hello", capturedRequest.Messages[0].Content[0].Text)
	assert.Equal(t, "ephemeral", capturedRequest.Messages[0].Content[0].CacheControl.Type)
	breakdown := thread.GetUsage().ContextBreakdown
	require.NotNil(t, breakdown)
	assert.Equal(t, 2, breakdown.SystemPromptTokens)
	assert.Greater(t, breakdown.ToolDefinitionTokens, 0)
	assert.Equal(t, 2, breakdown.InputTextTokens)
	assert.Equal(t, 1, breakdown.OutputTextTokens)
}

func TestAnthropicContextBreakdownIncludesFinalToolResult(t *testing.T) {
	thread, requests := newNativeCompactionTestThread(t, compactionTestStream(
		`{"type":"tool_use","id":"call-1","name":"test_tool","input":{}}`,
		"tool_use", `{"input_tokens":10,"output_tokens":12,"output_tokens_details":{"thinking_tokens":10}}`,
	))
	thread.Usage.CurrentContextWindow = 0
	thread.messages = []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("user"))}
	thread.SetState(tools.NewBasicState(t.Context(), tools.WithExtensionTools([]tooltypes.Tool{
		codeModeAnthropicTool{testTool{name: "test_tool"}},
	})))
	handler := &captureAnthropicToolHandler{}
	_, used, err := thread.processMessageExchange(t.Context(), handler, "claude-sonnet-4-6", 256, "system", llmtypes.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)
	assert.True(t, used)
	request := <-requests
	breakdown := thread.GetUsage().ContextBreakdown
	require.NotNil(t, breakdown)
	expected := base.EstimateContextBreakdown(request.params["system"], request.params["tools"], thread.messages, "off")
	thinking := 10
	expected.ThinkingTokens = &thinking
	expected.TotalTokens += thinking
	assert.Equal(t, expected, breakdown)
	require.Len(t, breakdown.Tools, 1)
	assert.Equal(t, "test_tool", breakdown.Tools[0].Name)
	assert.Equal(t, 1, breakdown.Tools[0].Calls)
	assert.Greater(t, breakdown.Tools[0].OutputTokens, 0)
	require.Len(t, handler.usage, 2)
	assert.Zero(t, handler.usage[0].ContextBreakdown.Tools[0].OutputTokens)
	require.NotNil(t, handler.usage[0].ContextBreakdown.ThinkingTokens)
	assert.Equal(t, thinking, *handler.usage[0].ContextBreakdown.ThinkingTokens)
	assert.Equal(t, breakdown, handler.usage[1].ContextBreakdown)
	assert.Equal(t, map[string]int{"msg-compact": 10}, thread.GetUsage().ContextThinkingByResponse,
		"refreshing after tool results must not count the response twice")
}

func TestAnthropicContextBreakdownAccumulatesReportedThinking(t *testing.T) {
	cases := []struct {
		name, responseID, details string
		tokens                    int
	}{
		{name: "reported", responseID: "first", details: `,"output_tokens_details":{"thinking_tokens":120}`, tokens: 120},
		{name: "accumulated", responseID: "second", details: `,"output_tokens_details":{"thinking_tokens":7}`, tokens: 127},
		{name: "explicit zero preserves total", responseID: "third", details: `,"output_tokens_details":{"thinking_tokens":0}`, tokens: 127},
		{name: "not reported preserves total", responseID: "fourth", tokens: 127},
		{name: "repeated response is not counted twice", responseID: "second", details: `,"output_tokens_details":{"thinking_tokens":7}`, tokens: 127},
	}
	var replies []string
	for _, tc := range cases {
		stream := compactionTestStream(
			`{"type":"thinking","thinking":"brief summary","signature":"opaque-full-thinking"}`,
			"end_turn", fmt.Sprintf(`{"input_tokens":10,"output_tokens":200%s}`, tc.details),
		)
		replies = append(replies, strings.Replace(stream, "msg-compact", tc.responseID, 1))
	}
	thread, requests := newNativeCompactionTestThread(t, replies...)
	thread.Usage.CurrentContextWindow = 0
	thread.messages = []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("user"))}
	handler := &captureAnthropicToolHandler{}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if i > 0 {
				before := thread.GetUsage().ContextThinkingByResponse
				thread.AddUserMessage(t.Context(), "continue")
				assert.Equal(t, before, thread.GetUsage().ContextThinkingByResponse, "new user input preserves accumulated thinking")
			}
			_, used, err := thread.processMessageExchange(t.Context(), handler, "claude-sonnet-4-6", 256, "system", llmtypes.MessageOpt{NoToolUse: true, DisableUsageLog: true})
			require.NoError(t, err)
			assert.False(t, used)
			request := <-requests
			usage := thread.GetUsage()
			breakdown := usage.ContextBreakdown
			require.NotNil(t, breakdown)
			expected := base.EstimateContextBreakdown(request.params["system"], request.params["tools"], thread.messages, "off")
			tokens := tc.tokens
			expected.ThinkingTokens = &tokens
			expected.TotalTokens += tokens
			assert.Equal(t, expected, breakdown)
			assert.Zero(t, breakdown.OtherTokens, "thinking summaries must not be counted again")
			assert.Zero(t, breakdown.OutputTextTokens)
			assert.Equal(t, 200*(i+1), usage.OutputTokens, "thinking is already included in output usage")
			assert.Equal(t, 210, usage.CurrentContextWindow)
			require.Len(t, handler.usage, i+1)
			assert.Equal(t, breakdown, handler.usage[i].ContextBreakdown)
		})
	}
	require.NotNil(t, handler.usage[0].ContextBreakdown.ThinkingTokens)
	assert.Equal(t, 120, *handler.usage[0].ContextBreakdown.ThinkingTokens, "prior snapshots remain unchanged")
	assert.Equal(t, map[string]int{"first": 120, "second": 7, "third": 0}, thread.GetUsage().ContextThinkingByResponse)
}

func TestAnthropicToolResultBlockUsesMultimodalPartsWhenAvailable(t *testing.T) {
	const descriptor = "Artifact ID: art_test"
	imageBase64 := encodedPNG(t, 1, 1)
	result := fakeAnthropicMultiModalToolResult{
		BaseToolResult: tooltypes.BaseToolResult{Result: "fallback"},
		parts: []tooltypes.ToolResultContentPart{
			{Type: tooltypes.ToolResultContentPartTypeText, Text: "  "},
			{Type: tooltypes.ToolResultContentPartTypeText, Text: descriptor},
			{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: "data:image/bmp;base64,ignored"},
			{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: "data:image/png;base64," + imageBase64, MimeType: "image/png"},
			{Type: tooltypes.ToolResultContentPartTypeText, Text: "after image"},
		},
	}

	block := anthropicToolResultBlock("toolu_1", result)

	require.NotNil(t, block.OfToolResult)
	assert.Equal(t, "toolu_1", block.OfToolResult.ToolUseID)
	assert.False(t, block.OfToolResult.IsError.Value)
	require.Len(t, block.OfToolResult.Content, 4)
	require.NotNil(t, block.OfToolResult.Content[0].OfText)
	assert.Equal(t, descriptor, block.OfToolResult.Content[0].OfText.Text)
	require.NotNil(t, block.OfToolResult.Content[1].OfText)
	assert.Equal(t, "An image could not be delivered to the model.", block.OfToolResult.Content[1].OfText.Text)
	require.NotNil(t, block.OfToolResult.Content[2].OfImage)
	source := block.OfToolResult.Content[2].OfImage.Source.OfBase64
	require.NotNil(t, source)
	assert.Equal(t, imageBase64, source.Data)
	assert.Equal(t, anthropic.Base64ImageSourceMediaTypeImagePNG, source.MediaType)
	assert.Equal(t, "after image", block.OfToolResult.Content[3].OfText.Text)
}

func TestAnthropicToolResultBlockReportsUnmaterializedImages(t *testing.T) {
	result := fakeAnthropicMultiModalToolResult{
		BaseToolResult: tooltypes.BaseToolResult{Result: "fallback"},
		parts: []tooltypes.ToolResultContentPart{
			{Type: tooltypes.ToolResultContentPartTypeText, Text: "Image artifact: art_local"},
			{Type: tooltypes.ToolResultContentPartTypeImage, ArtifactID: "art_local", MimeType: "image/png"},
		},
	}

	block := anthropicToolResultBlock("toolu_local", result)

	require.NotNil(t, block.OfToolResult)
	require.Len(t, block.OfToolResult.Content, 2)
	require.NotNil(t, block.OfToolResult.Content[1].OfText)
	assert.Equal(t, "Image art_local could not be delivered to the model.", block.OfToolResult.Content[1].OfText.Text)
}

func TestAnthropicToolResultBlockFallsBackToAssistantFacing(t *testing.T) {
	block := anthropicToolResultBlock("toolu_err", tooltypes.BaseToolResult{Error: "boom"})

	require.NotNil(t, block.OfToolResult)
	assert.True(t, block.OfToolResult.IsError.Value)
	require.Len(t, block.OfToolResult.Content, 1)
	assert.Contains(t, block.OfToolResult.Content[0].OfText.Text, "boom")
}

func TestAnthropicToolResultBlockErrorImagesBecomeText(t *testing.T) {
	imageBase64 := encodedPNG(t, 1, 1)
	for _, tc := range []struct {
		name       string
		artifactID string
		notice     string
	}{
		{name: "artifact", artifactID: "art_partial", notice: "Image art_partial could not be delivered to the model."},
		{name: "inline image", notice: "An image could not be delivered to the model."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := fakeAnthropicMultiModalToolResult{
				BaseToolResult: tooltypes.BaseToolResult{Error: "screenshot failed"},
				parts: []tooltypes.ToolResultContentPart{
					{Type: tooltypes.ToolResultContentPartTypeText, Text: "screenshot failed"},
					{Type: tooltypes.ToolResultContentPartTypeImage, ArtifactID: tc.artifactID, ImageURL: "data:image/png;base64," + imageBase64},
					{Type: tooltypes.ToolResultContentPartTypeText, Text: "partial output retained"},
				},
			}

			block := anthropicToolResultBlock("toolu_partial", result)

			require.NotNil(t, block.OfToolResult)
			assert.Equal(t, "toolu_partial", block.OfToolResult.ToolUseID)
			assert.True(t, block.OfToolResult.IsError.Value)
			require.Len(t, block.OfToolResult.Content, 3)
			for _, part := range block.OfToolResult.Content {
				require.NotNil(t, part.OfText, "Anthropic error tool results must contain only text")
				assert.Nil(t, part.OfImage)
			}
			assert.Equal(t, "screenshot failed", block.OfToolResult.Content[0].OfText.Text)
			assert.Equal(t, tc.notice, block.OfToolResult.Content[1].OfText.Text)
			assert.Equal(t, "partial output retained", block.OfToolResult.Content[2].OfText.Text)
		})
	}
}

func TestModelPricing(t *testing.T) {
	// Rates in dollars per million tokens, not per token.
	for _, tt := range []struct {
		model                  anthropic.Model
		input, output          float64
		write5m, write1h, read float64
		window                 int
	}{
		{anthropic.ModelClaudeHaiku5_5, 0.10, 0.50, 0.125, 0.20, 0.01, 1_000_000},
		{anthropic.ModelClaudeSonnet5_5, 2, 10, 2.50, 4, 0.20, 1_000_000},
		{anthropic.ModelClaudeSonnet5, 2, 10, 2.50, 4, 0.20, 1_000_000},
		{anthropic.ModelClaudeOpus5_5, 4, 20, 5, 8, 0.20, 1_000_000},
		{anthropic.ModelClaudeOpus5, 5, 25, 6.25, 10, 0.50, 1_000_000},
		{modelClaudeMythos52, 8, 40, 10, 16, 0.20, 1_000_000},
		{modelClaudeFable52, 8, 40, 10, 16, 0.20, 1_000_000},
		{anthropic.ModelClaudeFable5_1, 10, 50, 12.50, 20, 0.25, 1_000_000},
		{anthropic.ModelClaudeFable5, 10, 50, 12.50, 20, 1, 1_000_000},
		{anthropic.ModelClaudeOpus4_8, 5, 25, 6.25, 10, 0.50, 1_000_000},
		{anthropic.ModelClaudeOpus4_7, 5, 25, 6.25, 10, 0.50, 1_000_000},
		{anthropic.ModelClaudeOpus4_6, 5, 25, 6.25, 10, 0.50, 1_000_000},
		{anthropic.ModelClaudeOpus4_5, 5, 25, 6.25, 10, 0.50, 200_000},
		{anthropic.ModelClaudeSonnet4_6, 3, 15, 3.75, 6, 0.30, 1_000_000},
		{modelClaudeSonnet45, 3, 15, 3.75, 6, 0.30, 200_000},
		{anthropic.ModelClaudeHaiku4_5, 1, 5, 1.25, 2, 0.10, 200_000},
		{modelClaude35Haiku, 0.80, 4, 1, 1.60, 0.08, 200_000},
	} {
		t.Run(tt.model, func(t *testing.T) {
			p, ok := ModelPricingMap[tt.model]
			require.True(t, ok)
			assert.InDelta(t, tt.input, p.Input*1e6, 1e-12)
			assert.InDelta(t, tt.output, p.Output*1e6, 1e-12)
			assert.InDelta(t, tt.write5m, p.PromptCachingWrite5m*1e6, 1e-12)
			assert.InDelta(t, tt.write1h, p.PromptCachingWrite1h*1e6, 1e-12)
			assert.InDelta(t, tt.read, p.PromptCachingRead*1e6, 1e-12)
			assert.Equal(t, tt.window, p.ContextWindow)

			assert.Equal(t, p, getModelPricing(tt.model))
			assert.Equal(t, p, getModelPricing(tt.model+"-latest"))
			assert.Equal(t, p, getModelPricing(strings.ToUpper(tt.model)+"-custom"))
		})
	}
}

func TestModelPricingAliasesAndFallback(t *testing.T) {
	assert.Equal(t, ModelPricingMap[modelClaude35Haiku], getModelPricing("claude-3-5-haiku-20241022"))
	assert.Equal(t, ModelPricingMap[anthropic.ModelClaudeOpus4_5_20251101], getModelPricing("claude-opus-4-5-custom"))

	for _, model := range []anthropic.Model{
		"unknown-model",
		"claude-opus-4-20250514",
		"claude-opus-4-1-20250805",
		"claude-sonnet-4-20250514",
	} {
		assert.Equal(t, ModelPricingMap[anthropic.ModelClaudeSonnet4_6], getModelPricing(model), model)
	}
}

func TestUsageMetricsRecordPerResponseIncrements(t *testing.T) {
	for _, mode := range []string{"message", "compaction"} {
		t.Run(mode, func(t *testing.T) {
			collectMetrics := telemetrytest.NewMetricsRecorder(t)
			thread := &Thread{
				Thread:          base.NewThread(llmtypes.Config{Model: "primary"}, "private-conversation"),
				useSubscription: true,
			}
			thread.Usage.InputTokens = 10000
			thread.Usage.InputCost = 1000
			const model = anthropic.ModelClaudeSonnet4_6
			const usageJSON = `{
				"type": "compaction",
				"input_tokens": 100,
				"output_tokens": 40,
				"cache_read_input_tokens": 60,
				"cache_creation_input_tokens": 30,
				"cache_creation": {
					"ephemeral_5m_input_tokens": 10,
					"ephemeral_1h_input_tokens": 20
				}
			}`
			for range 2 {
				if mode == "message" {
					var usage anthropic.Usage
					require.NoError(t, json.Unmarshal([]byte(usageJSON), &usage))
					thread.updateUsage(&anthropic.Message{Usage: usage}, model)
				} else {
					var message anthropic.BetaMessage
					raw := fmt.Sprintf(`{
						"usage": {
							"iterations": [%s]
						}
					}`, usageJSON)
					require.NoError(t, json.Unmarshal([]byte(raw), &message))
					thread.recordCompactionUsage(t.Context(), message, model)
				}
			}
			thread.AggregateSubagentUsage(llmtypes.Usage{
				InputTokens: 5000,
				InputCost:   500,
			})

			metrics := collectMetrics()
			require.Contains(t, metrics, "kodelet.model.tokens")
			usage := metrics["kodelet.model.tokens"].Data.(metricdata.Sum[int64])
			tokens := map[string]int64{}
			for _, point := range usage.DataPoints {
				tokenType, _ := point.Attributes.Value("token.type")
				provider, _ := point.Attributes.Value("gen_ai.provider.name")
				requestModel, _ := point.Attributes.Value("gen_ai.request.model")
				assert.Equal(t, "anthropic", provider.AsString())
				assert.Equal(t, model, requestModel.AsString())
				tokens[tokenType.AsString()] += point.Value
			}
			assert.Equal(t, map[string]int64{
				"input":       200,
				"output":      80,
				"cache_read":  120,
				"cache_write": 60,
			}, tokens)
			require.Contains(t, metrics, "kodelet.model.cost")
			cost := metrics["kodelet.model.cost"].Data.(metricdata.Sum[float64])
			require.Len(t, cost.DataPoints, 1)
			pricing := getModelPricing(model)
			expected := 2 * (100*pricing.Input + 40*pricing.Output + 60*pricing.PromptCachingRead +
				10*pricing.PromptCachingWrite5m + 20*pricing.PromptCachingWrite1h)
			assert.InDelta(t, expected, cost.DataPoints[0].Value, 1e-12)
		})
	}
}

func TestUsagePricingTiers(t *testing.T) {
	// Each prompt also includes 3,000 cache writes. Output tokens do not count toward the tier.
	for _, tt := range []struct {
		name             string
		model            anthropic.Model
		input, cacheRead int64
		multiplier       float64
	}{
		{"below 100K despite output", anthropic.ModelClaudeHaiku5_5, 90_000, 3_000, 1},
		{"exactly 100K", anthropic.ModelClaudeHaiku5_5, 94_000, 3_000, 1},
		{"one token over 100K", anthropic.ModelClaudeHaiku5_5, 94_001, 3_000, 5},
		{"cached input counts", anthropic.ModelClaudeHaiku5_5, 1_000, 96_001, 5},
		{"custom family ID", "claude-haiku-5-5-custom", 94_001, 3_000, 5},
		{"Haiku 4.5 unchanged", anthropic.ModelClaudeHaiku4_5, 94_001, 3_000, 1},
		{"Fable 5.2 no surcharge", modelClaudeFable52, 500_000, 3_000, 1},
		{"Mythos 5.2 no surcharge", modelClaudeMythos52, 500_000, 3_000, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			thread, err := NewAnthropicThread(llmtypes.Config{Model: tt.model})
			require.NoError(t, err)
			response := &anthropic.Message{Usage: anthropic.Usage{
				InputTokens:              tt.input,
				OutputTokens:             20_000,
				CacheCreationInputTokens: 3000,
				CacheReadInputTokens:     tt.cacheRead,
				CacheCreation: anthropic.CacheCreation{
					Ephemeral5mInputTokens: 1000,
					Ephemeral1hInputTokens: 2000,
				},
			}}
			// Each request is priced independently, not from cumulative usage.
			thread.updateUsage(response, tt.model)
			thread.updateUsage(response, tt.model)

			pricing := getModelPricing(tt.model)
			assert.InDelta(t, 2*float64(tt.input)*pricing.Input*tt.multiplier, thread.Usage.InputCost, 1e-12)
			assert.InDelta(t, 2*20_000*pricing.Output*tt.multiplier, thread.Usage.OutputCost, 1e-12)
			cacheCost := 1000*pricing.PromptCachingWrite5m + 2000*pricing.PromptCachingWrite1h
			assert.InDelta(t, 2*cacheCost*tt.multiplier, thread.Usage.CacheCreationCost, 1e-12)
			assert.InDelta(t, 2*float64(tt.cacheRead)*pricing.PromptCachingRead*tt.multiplier, thread.Usage.CacheReadCost, 1e-12)
			assert.Equal(t, pricing.ContextWindow, thread.Usage.MaxContextWindow)
			assert.EqualValues(t, tt.input+20_000+3000+tt.cacheRead, thread.Usage.CurrentContextWindow)
		})
	}
}

func TestCacheCreationCost(t *testing.T) {
	pricing := ModelPricingMap[anthropic.ModelClaudeOpus4_7]
	usage := anthropic.Usage{CacheCreationInputTokens: 300}
	assert.Equal(t, 300*pricing.PromptCachingWrite5m, cacheCreationCost(usage, pricing), "legacy aggregate")

	usage.CacheCreation = anthropic.CacheCreation{
		Ephemeral5mInputTokens: 100,
		Ephemeral1hInputTokens: 200,
	}
	want := 100*pricing.PromptCachingWrite5m + 200*pricing.PromptCachingWrite1h
	assert.Equal(t, want, cacheCreationCost(usage, pricing), "per-TTL breakdown")
}

func TestNewAnthropicThreadCopilotUsesConfiguredBaseURL(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ANTHROPIC_CONFIG_DIR", t.TempDir())
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("ANTHROPIC_PROFILE", "")
	t.Setenv("ANTHROPIC_FEDERATION_RULE_ID", "")
	t.Setenv("ANTHROPIC_ORGANIZATION_ID", "")
	t.Setenv("ANTHROPIC_IDENTITY_TOKEN_FILE", "")
	t.Setenv("ANTHROPIC_IDENTITY_TOKEN", "")

	_, err := auth.SaveCopilotCredentials(&auth.CopilotCredentials{
		AccessToken:    "github-access-token",
		CopilotToken:   "copilot-access-token",
		Scope:          "copilot",
		CopilotExpires: time.Now().Add(time.Hour).Unix(),
	})
	require.NoError(t, err)

	var requestPath string
	var authorization string
	var userAgent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestPath = r.URL.Path
		authorization = r.Header.Get("Authorization")
		userAgent = r.Header.Get("User-Agent")

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	thread, err := NewAnthropicThread(llmtypes.Config{
		Anthropic: &llmtypes.AnthropicConfig{
			Platform: "copilot",
			BaseURL:  server.URL,
		},
	})
	require.NoError(t, err)

	var response map[string]bool
	err = thread.client.Post(context.Background(), "/v1/messages", map[string]string{"ping": "pong"}, &response)
	require.NoError(t, err)

	assert.Equal(t, "/v1/messages", requestPath)
	assert.Equal(t, "Bearer copilot-access-token", authorization)
	assert.Equal(t, "GitHubCopilotChat/0.26.7", userAgent)
	assert.True(t, response["ok"])
}

func TestProcessImageURL(t *testing.T) {
	thread := createTestThread()
	const url = "https://example.com/image.jpg"
	block, err := thread.processImage(url)
	require.NoError(t, err)
	require.NotNil(t, block.OfImage)
	require.NotNil(t, block.OfImage.Source.OfURL)
	assert.Equal(t, url, block.OfImage.Source.OfURL.URL)

	for _, invalid := range []string{
		"http://example.com/image.jpg",
		"not-a-url",
		"ftp://example.com/image.jpg",
	} {
		block, err := thread.processImageURL(invalid)
		assert.Error(t, err, invalid)
		assert.Nil(t, block)
	}
	_, err = thread.processImage("http://example.com/image.jpg")
	assert.ErrorContains(t, err, "only HTTPS")
}

func TestProcessImageDataURL(t *testing.T) {
	thread := createTestThread()
	data := encodedPNG(t, 1, 1)
	for _, tt := range []struct {
		mimeType string
		want     anthropic.Base64ImageSourceMediaType
	}{
		{"image/jpeg", anthropic.Base64ImageSourceMediaTypeImageJPEG},
		{"image/png", anthropic.Base64ImageSourceMediaTypeImagePNG},
		{"image/gif", anthropic.Base64ImageSourceMediaTypeImageGIF},
		{"image/webp", anthropic.Base64ImageSourceMediaTypeImageWebP},
		{"IMAGE/JPEG", anthropic.Base64ImageSourceMediaTypeImageJPEG},
		{"IMAGE/PNG", anthropic.Base64ImageSourceMediaTypeImagePNG},
	} {
		t.Run(tt.mimeType, func(t *testing.T) {
			block, err := thread.processImage("data:" + tt.mimeType + ";base64," + data)
			require.NoError(t, err)
			require.NotNil(t, block.OfImage)
			source := block.OfImage.Source.OfBase64
			require.NotNil(t, source)
			assert.Equal(t, tt.want, source.MediaType)
			assert.Equal(t, data, source.Data)
		})
	}

	for _, invalid := range []string{
		"",
		"image/png;base64," + data,
		"data:image/png," + data,
		"data:;base64," + data,
		"data:image/bmp;base64," + data,
		"data:image/svg+xml;base64," + data,
		"data:text/plain;base64," + data,
	} {
		block, err := thread.processImageDataURL(invalid)
		assert.Error(t, err, invalid)
		assert.Nil(t, block)
	}
}

func writeTestPNG(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	data, err := base64.StdEncoding.DecodeString(encodedPNG(t, 1, 1))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

func TestProcessImageFile(t *testing.T) {
	thread := createTestThread()
	block, err := thread.processImage(writeTestPNG(t, "image.png"))
	require.NoError(t, err)
	require.NotNil(t, block.OfImage)
	source := block.OfImage.Source.OfBase64
	require.NotNil(t, source)
	assert.Equal(t, anthropic.Base64ImageSourceMediaTypeImagePNG, source.MediaType)
	assert.Equal(t, encodedPNG(t, 1, 1), source.Data)

	large := writeTestPNG(t, "large.png")
	require.NoError(t, os.Truncate(large, base.MaxImageFileSize+1))
	for _, path := range []string{
		filepath.Join(t.TempDir(), "missing.png"),
		large,
		writeTestPNG(t, "unsupported.bmp"),
	} {
		block, err := thread.processImageFile(path)
		assert.Error(t, err, path)
		assert.Nil(t, block)
	}
}

func TestAddUserMessage(t *testing.T) {
	const url = "https://example.com/image.jpg"
	file := writeTestPNG(t, "image.png")
	tooMany := make([]string, base.MaxImageCount+1)
	for i := range tooMany {
		tooMany[i] = url
	}
	for _, tt := range []struct {
		name       string
		images     []string
		wantImages int
	}{
		{"text only", nil, 0},
		{"local file", []string{file}, 1},
		{"HTTPS", []string{url}, 1},
		{"skip invalid image", []string{file, "invalid-path.png"}, 1},
		{"cap image count", tooMany, base.MaxImageCount},
	} {
		t.Run(tt.name, func(t *testing.T) {
			thread := createTestThread()
			thread.AddUserMessage(t.Context(), "Hello", tt.images...)

			require.Len(t, thread.messages, 1)
			assert.Equal(t, anthropic.MessageParamRoleUser, thread.messages[0].Role)
			blocks := thread.messages[0].Content
			require.Len(t, blocks, tt.wantImages+1)
			for _, block := range blocks[:tt.wantImages] {
				assert.NotNil(t, block.OfImage)
			}
			require.NotNil(t, blocks[tt.wantImages].OfText)
			assert.Equal(t, "Hello", blocks[tt.wantImages].OfText.Text)
		})
	}
}

func TestAddAssistantMessage(t *testing.T) {
	thread := &Thread{Thread: base.NewThread(llmtypes.Config{}, "test")}
	thread.SetContextBreakdown(&llmtypes.ContextBreakdown{OutputTextTokens: 10})
	thread.AddAssistantMessage(t.Context(), "Direct response")
	assert.Nil(t, thread.GetUsage().ContextBreakdown)

	require.Len(t, thread.messages, 1)
	assert.Equal(t, anthropic.MessageParamRoleAssistant, thread.messages[0].Role)
	require.Len(t, thread.messages[0].Content, 1)
	require.NotNil(t, thread.messages[0].Content[0].OfText)
	assert.Equal(t, "Direct response", thread.messages[0].Content[0].OfText.Text)
}

func TestProcessPendingSteerWithImages(t *testing.T) {
	const image = "data:image/png;base64,aGVsbG8="
	process := func(t *testing.T, handler llmtypes.MessageHandler) {
		t.Helper()
		thread := createTestThread()
		store := steer.NewStore(dbtest.OpenTemp(t))
		thread.SetStorage(base.Storage{Steering: store})
		_, err := store.Enqueue(t.Context(), thread.ConversationID, "Use this image", []string{image})
		require.NoError(t, err)

		params := &anthropic.MessageNewParams{}
		require.NoError(t, thread.processPendingSteer(t.Context(), params, handler))
		require.Len(t, params.Messages, 1)
		blocks := params.Messages[0].Content
		require.Len(t, blocks, 2)
		assert.NotNil(t, blocks[0].OfImage)
		require.NotNil(t, blocks[1].OfText)
		assert.Equal(t, "Use this image", blocks[1].OfText.Text)
		pending, err := store.HasPending(t.Context(), thread.ConversationID)
		require.NoError(t, err)
		assert.False(t, pending)
	}

	t.Run("text notice", func(t *testing.T) {
		handler := &llmtypes.StringCollectorHandler{Silent: true}
		process(t, handler)
		assert.Contains(t, handler.CollectedText(), "🗣️ User steering: Use this image (1 image)")
	})

	t.Run("user message handler", func(t *testing.T) {
		handler := &captureUserMessageHandler{}
		process(t, handler)
		assert.Equal(t, "Use this image", handler.content)
		assert.Equal(t, []string{image}, handler.images)
		assert.Empty(t, handler.CollectedText())
	})
}

type codeModeAnthropicEnvironment struct {
	agentenv.Environment
	request agentenv.ToolRequest
}

func (e *codeModeAnthropicEnvironment) ExecuteTool(ctx context.Context, request agentenv.ToolRequest, sink agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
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

type codeModeAnthropicTool struct{ testTool }

func (codeModeAnthropicTool) ToolGroup() string { return "mcp/test" }

func (codeModeAnthropicTool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{Result: "grouped tool ran"}
}

func TestAnthropicCodeExecuteAdvertisementAndDispatch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		mode         string
		subscription bool
	}{
		{mode: "on"},
		{mode: "only"},
		{mode: "only", subscription: true},
	} {
		t.Run(tc.mode+"/subscription="+strconv.FormatBool(tc.subscription), func(t *testing.T) {
			config := llmtypes.Config{
				Provider: "anthropic", CodeMode: tc.mode,
				AllowedTools: []string{"code_execute", "bash", "search_issues", "delete_issues"},
			}
			local := agentenv.NewLocalEnvironment(t.TempDir(), nil,
				codeModeAnthropicTool{testTool{name: "search_issues"}},
				codeModeAnthropicTool{testTool{name: "delete_issues"}},
			)
			_, err := local.Open(t.Context(), agentenv.RunSpec{Config: config})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, local.Close(context.Background())) })
			environment := &codeModeAnthropicEnvironment{Environment: local}
			thread := &Thread{Thread: base.NewThread(config, "code-mode"), useSubscription: tc.subscription}
			thread.SetEnvironment(environment)
			thread.SetMetadataValue("allowed_tools", []string{"code_execute", "bash", "search_issues"})

			definitions, err := thread.requestTools(llmtypes.MessageOpt{})
			require.NoError(t, err)
			var names []string
			var schema map[string]any
			parentName := "code_execute"
			if tc.subscription {
				parentName = "Code_execute"
			}
			for _, definition := range definitions {
				require.NotNil(t, definition.OfTool)
				names = append(names, thread.normalizeToolName(definition.OfTool.Name))
				if definition.OfTool.Name == parentName {
					raw, err := json.Marshal(definition.OfTool.InputSchema)
					require.NoError(t, err)
					require.NoError(t, json.Unmarshal(raw, &schema))
				}
			}
			wantNames := []string{"code_execute"}
			if tc.mode == "on" {
				wantNames = append(wantNames, "bash", "search_issues")
			}
			assert.ElementsMatch(t, wantNames, names)
			require.NotNil(t, schema)
			properties := schema["properties"].(map[string]any)
			require.Len(t, properties, 1, "host-owned callable permissions must not appear in the model schema")
			assert.Contains(t, properties, "code")

			block := anthropicToolUseBlockForTest(t, "parent-code", map[string]any{"code": `
const names = (await catalog.list()).tools.map(tool => tool.name).sort();
const reply = await tools.search_issues({});
const blocked = await tools.delete_issues({}).catch(error => error.kind);
return {names, text: reply.text, blocked};
`}, parentName)
			handler := &captureAnthropicToolHandler{}
			results, err := thread.executeToolsParallel(t.Context(), handler, []struct {
				block   anthropic.ContentBlockUnion
				variant anthropic.ToolUseBlock
			}{{block: block, variant: block.AsToolUse()}}, llmtypes.MessageOpt{})
			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Equal(t, "code_execute", environment.request.Name)
			assert.Equal(t, "parent-code", environment.request.ToolCallID)
			assert.JSONEq(t, block.AsToolUse().JSON.Input.Raw(), environment.request.Input)
			require.NotNil(t, environment.request.CallableTools)
			assert.ElementsMatch(t, []string{"bash", "search_issues"}, *environment.request.CallableTools)
			result, ok := results[0].output.(tools.CodeExecuteResult)
			require.True(t, ok)
			require.False(t, result.IsError(), result.GetError())
			require.Len(t, result.Metadata.Items, 1)
			assert.JSONEq(t, `{"names":["bash","search_issues"],"text":"grouped tool ran","blocked":"blocked"}`, string(result.Metadata.Items[0].Value))
			require.Len(t, result.Metadata.Calls, 2)
			assert.Equal(t, "completed", result.Metadata.Calls[0].Status)
			assert.Equal(t, "blocked", result.Metadata.Calls[1].Status)
			assert.Equal(t, []string{"parent-code:code_execute"}, handler.toolResults, "children must not become provider tool results")
			params, err := thread.messageParams("claude-sonnet-4-6", 256, "system", llmtypes.MessageOpt{})
			require.NoError(t, err)
			history := []anthropic.MessageParam{
				anthropic.NewAssistantMessage(block.ToParam()),
				anthropic.NewUserMessage(anthropicToolResultBlock("parent-code", result)),
			}
			breakdown := base.EstimateContextBreakdown(params.System, params.Tools, history, config.EffectiveCodeMode())
			require.NotNil(t, breakdown)
			assert.Equal(t, tc.mode, breakdown.CodeMode)
			encodedTools, err := json.Marshal(params.Tools)
			require.NoError(t, err)
			assert.Equal(t, (len(encodedTools)+3)/4, breakdown.ToolDefinitionTokens)
			require.Len(t, breakdown.Tools, 1, "code-mode child calls must not be counted again")
			assert.Equal(t, parentName, breakdown.Tools[0].Name)
			assert.Equal(t, 1, breakdown.Tools[0].Calls)
			assert.Greater(t, breakdown.Tools[0].InputTokens, 0)
			assert.Greater(t, breakdown.Tools[0].OutputTokens, 0)
		})
	}
}

func TestExecuteToolsParallelStreamsAndOrdersResults(t *testing.T) {
	firstBlock := anthropicToolUseBlockForTest(t, "toolu-first", map[string]any{"value": "first"}, "first_tool")
	secondBlock := anthropicToolUseBlockForTest(t, "toolu-second", map[string]any{"value": "second"}, "second_tool")
	state := tools.NewBasicState(
		context.Background(),
		tools.WithLLMConfig(llmtypes.Config{AllowedTools: []string{"first_tool", "second_tool"}}),
		tools.WithExtensionTools([]tooltypes.Tool{testTool{name: "first_tool"}, testTool{name: "second_tool"}}),
	)
	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{}, "conv-test"),
	}
	thread.SetState(state)
	handler := &captureAnthropicToolHandler{}

	results, err := thread.executeToolsParallel(context.Background(), handler, []struct {
		block   anthropic.ContentBlockUnion
		variant anthropic.ToolUseBlock
	}{
		{block: firstBlock, variant: firstBlock.AsToolUse()},
		{block: secondBlock, variant: secondBlock.AsToolUse()},
	}, llmtypes.MessageOpt{})

	require.NoError(t, err)
	require.Len(t, results, 2)
	assert.Equal(t, []string{
		`toolu-first:first_tool:{"value":"first"}`,
		`toolu-second:second_tool:{"value":"second"}`,
	}, handler.toolUses)
	assert.Equal(t, "toolu-first", results[0].blockID)
	assert.Equal(t, "first_tool", results[0].toolName)
	assert.Equal(t, `{"value":"first"}`, results[0].input)
	assert.Equal(t, "toolu-second", results[1].blockID)
	assert.Equal(t, "second_tool", results[1].toolName)
	assert.ElementsMatch(t, []string{"toolu-first:first_tool", "toolu-second:second_tool"}, handler.toolResults)
}

type privacyAnthropicTool struct{ testTool }

func (privacyAnthropicTool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{Result: "private-tool-output"}
}

func TestAnthropicToolLoopTracingPrivacy(t *testing.T) {
	for _, capture := range []bool{false, true} {
		t.Run("capture="+strconv.FormatBool(capture), func(t *testing.T) {
			recorder, provider := telemetrytest.NewRecorder(t, capture)
			thread := &Thread{Thread: base.NewThread(llmtypes.Config{}, "conversation")}
			thread.SetState(tools.NewBasicState(t.Context(), tools.WithExtensionTools([]tooltypes.Tool{
				privacyAnthropicTool{testTool{name: "privacy_tool"}},
			})))
			block := anthropicToolUseBlockForTest(t, "call-1", map[string]any{"value": "private-tool-input"}, "privacy_tool")
			ctx, invocation := thread.CreateMessageSpan(t.Context(), provider.Tracer("test"), "", llmtypes.MessageOpt{})
			results, err := thread.executeToolsParallel(ctx, &captureAnthropicToolHandler{}, []struct {
				block   anthropic.ContentBlockUnion
				variant anthropic.ToolUseBlock
			}{{block: block, variant: block.AsToolUse()}}, llmtypes.MessageOpt{})
			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Contains(t, results[0].output.AssistantFacing(), "private-tool-output")
			thread.FinalizeMessageSpan(invocation, nil)
			telemetrytest.AssertToolTracePrivacy(t, recorder.Ended(), "privacy_tool", "private-tool-input", "private-tool-output", capture)
		})
	}
}

func TestExecuteToolsParallelHandlesEmptyCancelledAndSubscriptionNames(t *testing.T) {
	thread := &Thread{Thread: base.NewThread(llmtypes.Config{}, "conv-test")}
	results, err := thread.executeToolsParallel(context.Background(), &captureAnthropicToolHandler{}, nil, llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.Nil(t, results)

	block := anthropicToolUseBlockForTest(t, "toolu-cancelled", map[string]any{}, "Missing_tool")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	thread.useSubscription = true
	results, err = thread.executeToolsParallel(cancelled, &captureAnthropicToolHandler{}, []struct {
		block   anthropic.ContentBlockUnion
		variant anthropic.ToolUseBlock
	}{{block: block, variant: block.AsToolUse()}}, llmtypes.MessageOpt{})

	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, results)
}

type terminationOutcomeEnvironment struct {
	agentenv.UtilityEnvironment
	outcomes      []llmtypes.AgentRunOutcome
	turnFollowUps bool
	followUps     []extensions.FollowUpMessage
	turnEnds      int
	agentEnds     int
}

func (e *terminationOutcomeEnvironment) DispatchTurnEnd(_ context.Context, _ string, turn int) ([]extensions.FollowUpMessage, error) {
	e.turnEnds++
	if !e.turnFollowUps {
		return nil, nil
	}
	if e.followUps != nil {
		return e.followUps, nil
	}
	return []extensions.FollowUpMessage{{FollowUp: extensions.FollowUp{Text: "continue", Visibility: "hidden", Key: "mailbox", Revision: int64(turn)}, ExtensionID: "test"}}, nil
}

func (e *terminationOutcomeEnvironment) DispatchAgentEnd(context.Context, []llmtypes.Message) ([]extensions.FollowUpMessage, error) {
	e.agentEnds++
	if e.turnFollowUps {
		return nil, nil
	}
	if e.followUps != nil {
		return e.followUps, nil
	}
	// Keep requesting follow-ups so successful exchanges reach the turn limit.
	return []extensions.FollowUpMessage{{FollowUp: extensions.FollowUp{Text: "continue"}, ExtensionID: "test"}}, nil
}

func (e *terminationOutcomeEnvironment) CloseWithOutcome(ctx context.Context, outcome llmtypes.AgentRunOutcome) error {
	e.outcomes = append(e.outcomes, outcome)
	return e.Close(ctx)
}

func newFollowUpTestThread(onRequest func()) *Thread {
	client := anthropic.NewClient(
		option.WithAPIKey("test-key"),
		option.WithMiddleware(func(_ *http.Request, _ option.MiddlewareNext) (*http.Response, error) {
			onRequest()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body: io.NopCloser(strings.NewReader(`event: message_start
data: {"type":"message_start","message":{"id":"msg_review","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"answer"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`)),
			}, nil
		}),
	)
	return &Thread{
		Thread: base.NewThread(llmtypes.Config{Provider: "anthropic", Model: "claude-sonnet-4-6"}, "review-budget"),
		client: client,
	}
}

func TestAnthropicEndHookTurnBudgetPersistsRevisions(t *testing.T) {
	for _, hook := range []string{"turn.end", "agent.end"} {
		t.Run(hook, func(t *testing.T) {
			t.Setenv("KODELET_BASE_PATH", t.TempDir())
			require.NoError(t, db.RunMigrations(t.Context(), migrations.All()))
			store := conversations.NewConversationStore(dbtest.OpenDefault(t))

			for run, phase := range []struct {
				revision  int64
				maxTurns  int
				requests  int
				watermark string
			}{
				{revision: 41, maxTurns: 3, requests: 2, watermark: "41"},
				{revision: 42, maxTurns: 1, requests: 1, watermark: "41"},
				{revision: 42, maxTurns: 0, requests: 2, watermark: "42"},
			} {
				followUps := []extensions.FollowUpMessage{{
					ExtensionID: "review",
					FollowUp: extensions.FollowUp{
						Text: fmt.Sprintf("review revision %d", phase.revision),
						Key:  "review", Revision: phase.revision, Visibility: "hidden",
					},
				}}
				environment := &terminationOutcomeEnvironment{turnFollowUps: hook == "turn.end", followUps: followUps}
				requests := 0
				thread := newFollowUpTestThread(func() { requests++ })
				thread.Store, thread.Persisted = store, true
				if run > 0 {
					require.NoError(t, thread.loadConversation(t.Context()))
				}
				thread.SetEnvironment(environment)
				_, err := thread.SendMessage(t.Context(), "hello", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{
					MaxTurns: phase.maxTurns, DisableUsageLog: true,
				})
				require.NoError(t, err)
				assert.Equal(t, phase.requests, requests, "run %d", run)
				assert.Equal(t, requests, environment.turnEnds, "turn.end observes every completed iteration")
				assert.Positive(t, environment.agentEnds, "agent.end still observes the final iteration")
				require.Len(t, environment.outcomes, 1)
				assert.Equal(t, llmtypes.AgentRunStatusSucceeded, environment.outcomes[0].Status)
				assert.False(t, environment.IsOpen())
				assert.Equal(t, llmtypes.AgentRunReasonCompleted, environment.outcomes[0].Reason)

				record, err := store.Load(t.Context(), thread.ConversationID)
				require.NoError(t, err)
				wantRevisions := fmt.Sprintf(`{"review":{"review":%q}}`, phase.watermark)
				for _, metadata := range []map[string]any{thread.GetMetadata(), record.Metadata} {
					revisions, err := json.Marshal(metadata[base.FollowUpRevisionsMetadataKey])
					require.NoError(t, err)
					assert.JSONEq(t, wantRevisions, string(revisions), "run %d", run)
				}
				assert.Equal(t, 1, strings.Count(string(record.RawMessages), "review revision 41"))
				if run < 2 {
					assert.NotContains(t, string(record.RawMessages), "review revision 42", "the rejected revision must not enter persisted history")
				} else {
					assert.Equal(t, 1, strings.Count(string(record.RawMessages), "review revision 42"), "the same revision is accepted after reloading with budget")
				}
			}
		})
	}
}

func TestAnthropicEndHookCheckpointFailureStopsBeforeNextRequest(t *testing.T) {
	for _, hook := range []string{"turn.end", "agent.end"} {
		t.Run(hook, func(t *testing.T) {
			t.Setenv("KODELET_BASE_PATH", t.TempDir())
			sentinel := errors.New("checkpoint unavailable")
			require.NoError(t, db.RunMigrations(t.Context(), migrations.All()))
			followUps := []extensions.FollowUpMessage{{
				ExtensionID: "review",
				FollowUp:    extensions.FollowUp{Text: "review notification", Key: "review", Revision: 42, Visibility: "hidden"},
			}}
			environment := &terminationOutcomeEnvironment{turnFollowUps: hook == "turn.end", followUps: followUps}
			store := &MockConversationStore{SaveErr: sentinel}
			requests := 0
			thread := newFollowUpTestThread(func() { requests++ })
			thread.Store, thread.Persisted = store, true
			thread.SetEnvironment(environment)
			_, err := thread.SendMessage(t.Context(), "hello", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{
				MaxTurns: 3, DisableUsageLog: true,
			})
			require.ErrorIs(t, err, sentinel)
			require.ErrorContains(t, err, "failed to checkpoint extension follow-ups")
			assert.Equal(t, 1, requests, "an uncheckpointed follow-up must never reach another provider request")
			require.NotEmpty(t, store.SavedRecords)
			record := store.SavedRecords[len(store.SavedRecords)-1]
			assert.Contains(t, string(record.RawMessages), "review notification", "the failed save must be the follow-up checkpoint")
			assert.Equal(t, map[string]map[string]string{"review": {"review": "42"}}, record.Metadata[base.FollowUpRevisionsMetadataKey])
			require.Len(t, environment.outcomes, 1)
			assert.Equal(t, llmtypes.AgentRunStatusFailed, environment.outcomes[0].Status)
			assert.Equal(t, llmtypes.AgentRunReasonError, environment.outcomes[0].Reason)
			assert.False(t, environment.IsOpen())
		})
	}
}

func TestAnthropicReportsTerminationOutcome(t *testing.T) {
	for _, test := range []struct {
		name          string
		providerErr   error
		status        llmtypes.AgentRunStatus
		reason        llmtypes.AgentRunReason
		requests      int
		turnFollowUps bool
	}{
		{
			name:     "turn limit",
			status:   llmtypes.AgentRunStatusSucceeded,
			reason:   llmtypes.AgentRunReasonCompleted,
			requests: 2,
		},
		{
			name:          "empty turn.end followups respect turn limit",
			turnFollowUps: true,
			status:        llmtypes.AgentRunStatusSucceeded,
			reason:        llmtypes.AgentRunReasonCompleted,
			requests:      2,
		},
		{
			name:        "provider cancellation without canceled parent",
			providerErr: context.Canceled,
			status:      llmtypes.AgentRunStatusCanceled,
			reason:      llmtypes.AgentRunReasonCanceled,
			requests:    1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			environment := &terminationOutcomeEnvironment{turnFollowUps: test.turnFollowUps}
			requests := 0
			client := anthropic.NewClient(
				option.WithAPIKey("test-key"),
				option.WithMiddleware(func(req *http.Request, _ option.MiddlewareNext) (*http.Response, error) {
					requests++
					assert.NoError(t, req.Context().Err())
					assert.Empty(t, environment.outcomes, "follow-ups are not terminal")
					if test.providerErr != nil {
						return nil, test.providerErr
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"text/event-stream"}},
						Body: io.NopCloser(strings.NewReader(`event: message_start
data: {"type":"message_start","message":{"id":"msg_outcome","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`)),
					}, nil
				}),
			)
			thread := &Thread{
				Thread: base.NewThread(llmtypes.Config{Provider: "anthropic", Model: "claude-sonnet-4-6"}, "termination-outcome"),
				client: client,
			}
			thread.SetEnvironment(environment)

			_, err := thread.SendMessage(ctx, "hello", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{
				MaxTurns:           2,
				NoSaveConversation: true,
				DisableUsageLog:    true,
			})

			require.NoError(t, err)
			assert.NoError(t, ctx.Err(), "the parent context must remain live")
			assert.Equal(t, test.requests, requests)
			require.Len(t, environment.outcomes, 1)
			assert.Equal(t, test.status, environment.outcomes[0].Status)
			assert.Equal(t, test.reason, environment.outcomes[0].Reason)
			assert.False(t, environment.IsOpen())
			assert.NotContains(t, thread.GetMetadata(), base.ExtensionMessagesMetadataKey)
			assert.NotContains(t, thread.GetMetadata(), base.FollowUpRevisionsMetadataKey)
		})
	}
}

func TestAnthropicSendMessageNoSaveBlocksForkAndRestoresMessages(t *testing.T) {
	var thread *Thread
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.True(t, thread.ConversationForkBlocked())
		forkedID, forkErr := thread.ForkConversation(req.Context())
		require.ErrorIs(t, forkErr, llmtypes.ErrConversationForkUnavailable)
		assert.Empty(t, forkedID)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message_start\n" +
			`data: {"type":"message_start","message":{"id":"msg_no_save","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}` + "\n\n" +
			"event: content_block_start\n" +
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
			"event: content_block_delta\n" +
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"temporary response"}}` + "\n\n" +
			"event: content_block_stop\n" +
			`data: {"type":"content_block_stop","index":0}` + "\n\n" +
			"event: message_delta\n" +
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":1,"output_tokens":2,"output_tokens_details":{"thinking_tokens":1}}}` + "\n\n" +
			"event: message_stop\n" +
			`data: {"type":"message_stop"}` + "\n\n"))
	}))
	defer server.Close()

	config := llmtypes.Config{
		Provider:     "anthropic",
		Model:        "claude-sonnet-4-6",
		AllowedTools: []string{tools.NoToolsMarker},
	}
	originalMessages := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("previous")),
	}
	thread = &Thread{
		Thread: base.NewThread(config, "conv-no-save"),
		client: anthropic.NewClient(
			option.WithBaseURL(server.URL),
			option.WithAPIKey("test-key"),
		),
		messages: append([]anthropic.MessageParam(nil), originalMessages...),
	}
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	thread.SetState(tools.NewBasicState(context.Background(), tools.WithLLMConfig(config)))
	thread.RecordContextThinking("previous", 11)
	thread.SetContextBreakdown(base.EstimateContextBreakdown(nil, nil, thread.messages, "off"))
	originalUsage := thread.GetUsage()
	handler := &captureAnthropicToolHandler{}

	output, err := thread.SendMessage(
		context.Background(),
		"transient",
		handler,
		llmtypes.MessageOpt{MaxTurns: 1, NoSaveConversation: true, DisableUsageLog: true},
	)

	require.NoError(t, err)
	assert.Equal(t, "temporary response", output)
	assert.Equal(t, originalMessages, thread.messages)
	assert.Empty(t, store.SavedRecords)
	assert.False(t, thread.ConversationForkBlocked())
	require.Len(t, handler.usage, 1)
	assert.Equal(t, map[string]int{"previous": 11, "msg_no_save": 1}, handler.usage[0].ContextThinkingByResponse,
		"temporary response thinking is tracked during the no-save turn")
	usage := thread.GetUsage()
	assert.Equal(t, originalUsage.ContextThinkingByResponse, usage.ContextThinkingByResponse)
	assert.Equal(t, originalUsage.ContextBreakdown, usage.ContextBreakdown)
	assert.Equal(t, originalUsage.OutputTokens+2, usage.OutputTokens, "no-save rollback must retain billable output")
	assert.Greater(t, usage.OutputCost, originalUsage.OutputCost)
}

type captureUserMessageHandler struct {
	llmtypes.StringCollectorHandler
	content string
	images  []string
}

func (h *captureUserMessageHandler) HandleUserMessage(content string, images []string) {
	h.content = content
	h.images = append([]string(nil), images...)
}

type captureAnthropicToolHandler struct {
	toolUses    []string
	toolResults []string
	usage       []llmtypes.Usage
}

func (h *captureAnthropicToolHandler) HandleUsage(usage llmtypes.Usage) {
	h.usage = append(h.usage, usage)
}

func (h *captureAnthropicToolHandler) HandleText(string) {}

func (h *captureAnthropicToolHandler) HandleToolUse(toolCallID, toolName, input string) {
	h.toolUses = append(h.toolUses, toolCallID+":"+toolName+":"+input)
}

func (h *captureAnthropicToolHandler) HandleToolResult(toolCallID, toolName string, _ tooltypes.ToolResult) {
	h.toolResults = append(h.toolResults, toolCallID+":"+toolName)
}

func (h *captureAnthropicToolHandler) HandleThinking(string) {}
func (h *captureAnthropicToolHandler) HandleDone()           {}

func anthropicToolUseBlockForTest(t *testing.T, id string, input any, name string) anthropic.ContentBlockUnion {
	t.Helper()

	data, err := json.Marshal(map[string]any{
		"id":    id,
		"type":  "tool_use",
		"name":  name,
		"input": input,
	})
	require.NoError(t, err)

	var block anthropic.ContentBlockUnion
	require.NoError(t, json.Unmarshal(data, &block))
	return block
}

func TestShouldAutoCompact(t *testing.T) {
	for _, tt := range []struct {
		name        string
		ratio       float64
		used, limit int
		want        bool
	}{
		{"below threshold", 0.8, 79, 100, false},
		{"at threshold", 0.8, 80, 100, true},
		{"above threshold", 0.8, 85, 100, true},
		{"higher threshold", 0.9, 85, 100, false},
		{"lower threshold", 0.5, 60, 100, true},
		{"full context", 1, 100, 100, true},
		{"zero ratio", 0, 90, 100, false},
		{"negative ratio", -0.5, 90, 100, false},
		{"ratio above one", 1.5, 150, 100, false},
		{"unknown limit", 0.8, 80, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			thread := createTestThread()
			thread.Usage.CurrentContextWindow = tt.used
			thread.Usage.MaxContextWindow = tt.limit
			assert.Equal(t, tt.want, thread.ShouldAutoCompact(tt.ratio))
		})
	}
}

func TestAdaptiveThinkingIgnoresBudget(t *testing.T) {
	for _, model := range []anthropic.Model{
		modelClaudeFable52,
		modelClaudeMythos52,
		modelClaudeMythosPreview,
		anthropic.ModelClaudeHaiku5_5,
		anthropic.ModelClaudeSonnet5_5,
		anthropic.ModelClaudeFable5_1,
		anthropic.ModelClaudeFable5,
		anthropic.ModelClaudeOpus5_5,
		anthropic.ModelClaudeOpus5,
		anthropic.ModelClaudeOpus4_8,
		anthropic.ModelClaudeOpus4_7,
	} {
		for _, budget := range []int{0, 4096} {
			t.Run(fmt.Sprintf("%s/budget=%d", model, budget), func(t *testing.T) {
				thread, err := NewAnthropicThread(llmtypes.Config{
					Model:                model,
					ThinkingBudgetTokens: budget,
				})
				require.NoError(t, err)
				assert.True(t, isThinkingModel(model))
				require.NoError(t, thread.validateThinkingConfigForModel(model))

				config, ok := thread.thinkingConfigForModel(model)
				require.True(t, ok)
				require.NotNil(t, config.OfAdaptive)
				assert.Nil(t, config.GetBudgetTokens())
				assert.Equal(t, "adaptive", *config.GetType())
				assert.Equal(t, anthropic.ThinkingConfigAdaptiveDisplaySummarized, config.OfAdaptive.Display)
				assert.False(t, requiresInterleavedThinkingBeta(anthropic.MessageNewParams{Thinking: config}))
			})
		}
	}
}

func TestManualThinkingRequiresBudget(t *testing.T) {
	thread, err := NewAnthropicThread(llmtypes.Config{ThinkingBudgetTokens: 4096})
	require.NoError(t, err)
	disabled, err := NewAnthropicThread(llmtypes.Config{ThinkingBudgetTokens: 0})
	require.NoError(t, err)
	assert.False(t, isThinkingModel("unsupported-model"))

	for _, model := range []anthropic.Model{
		modelClaudeSonnet45,
		anthropic.ModelClaudeHaiku4_5,
		anthropic.ModelClaudeHaiku4_5_20251001,
	} {
		t.Run(model, func(t *testing.T) {
			assert.True(t, isThinkingModel(model))
			config, ok := thread.thinkingConfigForModel(model)
			require.True(t, ok)
			require.NotNil(t, config.OfEnabled)
			assert.Equal(t, "enabled", *config.GetType())
			assert.EqualValues(t, 4096, *config.GetBudgetTokens())
			assert.Equal(t, anthropic.ThinkingConfigEnabledDisplaySummarized, config.OfEnabled.Display)
			assert.True(t, requiresInterleavedThinkingBeta(anthropic.MessageNewParams{Thinking: config}))

			config, ok = disabled.thinkingConfigForModel(model)
			assert.False(t, ok)
			assert.Nil(t, config.GetType())
		})
	}
}

func TestFableAndMythos52MessageParams(t *testing.T) {
	for _, model := range []anthropic.Model{modelClaudeFable52, modelClaudeMythos52} {
		for _, subscription := range []bool{false, true} {
			for _, weak := range []bool{false, true} {
				name := fmt.Sprintf("%s/subscription=%t/weak=%t", model, subscription, weak)
				t.Run(name, func(t *testing.T) {
					for _, effort := range []string{"low", "medium", "high", "xhigh", "max", "none"} {
						t.Run(effort, func(t *testing.T) {
							config := llmtypes.Config{
								Provider:             "anthropic",
								Model:                model,
								MaxTokens:            64000,
								ReasoningEffort:      effort,
								ThinkingBudgetTokens: 4096,
							}
							if weak {
								config.Model = anthropic.ModelClaudeSonnet4_6
								config.WeakModel = model
								config.WeakModelMaxTokens = 8192
							}
							thread := &Thread{
								Thread:          base.NewThread(config, "model-test"),
								useSubscription: subscription,
							}
							opt := llmtypes.MessageOpt{UseWeakModel: weak, NoToolUse: true}
							selectedModel, maxTokens := thread.getModelAndTokens(opt)
							params, err := thread.messageParams(selectedModel, maxTokens, "system", opt)
							if effort == "none" {
								require.ErrorContains(t, err, model+" does not support disabling adaptive thinking")
								return
							}
							require.NoError(t, err)
							assert.Equal(t, model, params.Model)
							require.NotNil(t, params.Thinking.OfAdaptive)
							assert.Nil(t, params.Thinking.GetBudgetTokens())
							assert.Equal(t, anthropic.OutputConfigEffort(effort), params.OutputConfig.Effort)
							assert.False(t, requiresInterleavedThinkingBeta(params))

							raw, err := json.Marshal(params)
							require.NoError(t, err)
							var body map[string]any
							require.NoError(t, json.Unmarshal(raw, &body))
							assert.Equal(t, map[string]any{"type": "adaptive", "display": "summarized"}, body["thinking"])
							assert.Equal(t, map[string]any{"effort": effort}, body["output_config"])
							for _, field := range []string{"temperature", "top_p", "top_k", "tool_choice"} {
								assert.NotContains(t, body, field)
							}
						})
					}
				})
			}
		}
	}
}

func TestDisabledAdaptiveThinking(t *testing.T) {
	thread, err := NewAnthropicThread(llmtypes.Config{ReasoningEffort: "none"})
	require.NoError(t, err)

	for _, model := range []anthropic.Model{
		modelClaudeMythosPreview,
		anthropic.ModelClaudeFable5,
		anthropic.ModelClaudeFable5_1,
		anthropic.ModelClaudeOpus5_5,
		anthropic.ModelClaudeSonnet5_5,
	} {
		err := thread.validateThinkingConfigForModel(model)
		assert.ErrorContains(t, err, model+" does not support disabling adaptive thinking")
	}

	for _, model := range []anthropic.Model{anthropic.ModelClaudeOpus4_7, anthropic.ModelClaudeHaiku5_5} {
		require.NoError(t, thread.validateThinkingConfigForModel(model))
		output, ok := thread.outputConfigForModel(model)
		require.True(t, ok, model)
		assert.Equal(t, anthropic.OutputConfigEffortLow, output.Effort, model)
	}

	config, ok := thread.thinkingConfigForModel(anthropic.ModelClaudeOpus4_7)
	assert.False(t, ok)
	assert.Nil(t, config.GetType())

	// Haiku defaults to thinking unless explicitly disabled.
	config, ok = thread.thinkingConfigForModel(anthropic.ModelClaudeHaiku5_5)
	require.True(t, ok)
	require.NotNil(t, config.OfDisabled)
	assert.Equal(t, "disabled", *config.GetType())
}

func TestAnthropicReasoningEffortForModel(t *testing.T) {
	tests := []struct {
		name       string
		model      anthropic.Model
		configured string
		expected   anthropic.OutputConfigEffort
		ok         bool
	}{
		{
			name:       "adaptive model defaults to medium",
			model:      anthropic.ModelClaudeOpus4_7,
			configured: "",
			expected:   anthropic.OutputConfigEffortMedium,
			ok:         true,
		},
		{
			name:       "opus 5.5 defaults to medium",
			model:      anthropic.ModelClaudeOpus5_5,
			configured: "",
			expected:   anthropic.OutputConfigEffortMedium,
			ok:         true,
		},
		{
			name:       "sonnet 5.5 defaults to medium",
			model:      anthropic.ModelClaudeSonnet5_5,
			configured: "",
			expected:   anthropic.OutputConfigEffortMedium,
			ok:         true,
		},
		{
			name:       "haiku 5.5 defaults to medium",
			model:      anthropic.ModelClaudeHaiku5_5,
			configured: "",
			expected:   anthropic.OutputConfigEffortMedium,
			ok:         true,
		},
		{
			name:       "none maps to low for anthropic",
			model:      anthropic.ModelClaudeOpus4_7,
			configured: "none",
			expected:   anthropic.OutputConfigEffortLow,
			ok:         true,
		},
		{
			name:       "minimal maps to low for anthropic",
			model:      anthropic.ModelClaudeOpus4_7,
			configured: "minimal",
			expected:   anthropic.OutputConfigEffortLow,
			ok:         true,
		},
		{
			name:       "fable 5.1 supports xhigh",
			model:      anthropic.ModelClaudeFable5_1,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortXhigh,
			ok:         true,
		},
		{
			name:       "fable 5 supports xhigh",
			model:      anthropic.ModelClaudeFable5,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortXhigh,
			ok:         true,
		},
		{
			name:       "xhigh is preserved on opus 4.7",
			model:      anthropic.ModelClaudeOpus4_7,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortXhigh,
			ok:         true,
		},
		{
			name:       "xhigh is preserved on opus 4.8",
			model:      anthropic.ModelClaudeOpus4_8,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortXhigh,
			ok:         true,
		},
		{
			name:       "xhigh is preserved on opus 5",
			model:      anthropic.ModelClaudeOpus5,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortXhigh,
			ok:         true,
		},
		{
			name:       "xhigh is preserved on opus 5.5",
			model:      anthropic.ModelClaudeOpus5_5,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortXhigh,
			ok:         true,
		},
		{
			name:       "xhigh is preserved on sonnet 5.5",
			model:      anthropic.ModelClaudeSonnet5_5,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortXhigh,
			ok:         true,
		},
		{
			name:       "xhigh falls back to high on opus 4.6",
			model:      anthropic.ModelClaudeOpus4_6,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortHigh,
			ok:         true,
		},
		{
			name:       "haiku 5.5 supports xhigh",
			model:      anthropic.ModelClaudeHaiku5_5,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortXhigh,
			ok:         true,
		},
		{
			name:       "haiku 5.5 supports max",
			model:      anthropic.ModelClaudeHaiku5_5,
			configured: "max",
			expected:   anthropic.OutputConfigEffortMax,
			ok:         true,
		},
		{
			name:       "xhigh falls back to high on sonnet 4.6",
			model:      anthropic.ModelClaudeSonnet4_6,
			configured: "xhigh",
			expected:   anthropic.OutputConfigEffortHigh,
			ok:         true,
		},
		{
			name:       "fable 5 supports max effort",
			model:      anthropic.ModelClaudeFable5,
			configured: "max",
			expected:   anthropic.OutputConfigEffortMax,
			ok:         true,
		},
		{
			name:       "opus 5.5 supports max effort",
			model:      anthropic.ModelClaudeOpus5_5,
			configured: "max",
			expected:   anthropic.OutputConfigEffortMax,
			ok:         true,
		},
		{
			name:       "sonnet 5.5 supports max effort",
			model:      anthropic.ModelClaudeSonnet5_5,
			configured: "max",
			expected:   anthropic.OutputConfigEffortMax,
			ok:         true,
		},
		{
			name:       "max is supported on adaptive models",
			model:      anthropic.ModelClaudeSonnet4_6,
			configured: "max",
			expected:   anthropic.OutputConfigEffortMax,
			ok:         true,
		},
		{
			name:       "non adaptive models do not get output config",
			model:      modelClaudeSonnet45,
			configured: "medium",
			expected:   "",
			ok:         false,
		},
		{
			name:       "invalid values are ignored",
			model:      anthropic.ModelClaudeOpus4_7,
			configured: "banana",
			expected:   "",
			ok:         false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			effort, ok := anthropicReasoningEffortForModel(tt.model, tt.configured)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.expected, effort)
		})
	}
}

func TestOutputConfigForModel(t *testing.T) {
	thread, err := NewAnthropicThread(llmtypes.Config{ReasoningEffort: "xhigh"})
	require.NoError(t, err)

	config, ok := thread.outputConfigForModel(anthropic.ModelClaudeOpus4_7)
	require.True(t, ok)
	assert.Equal(t, anthropic.OutputConfigEffortXhigh, config.Effort)

	config, ok = thread.outputConfigForModel(modelClaudeSonnet45)
	assert.False(t, ok)
	assert.Empty(t, config.Effort)
}

func TestCustomAdaptiveThinkingAppliesOnlyToConfiguredModel(t *testing.T) {
	const model = "claude-opus-4.6"
	thread, err := NewAnthropicThread(llmtypes.Config{
		Model:           model,
		ReasoningEffort: "max",
		Anthropic:       &llmtypes.AnthropicConfig{AdaptiveThinking: true},
	})
	require.NoError(t, err)

	thinking, ok := thread.thinkingConfigForModel(model)
	require.True(t, ok)
	require.NotNil(t, thinking.OfAdaptive)
	assert.Equal(t, "adaptive", *thinking.GetType())
	output, ok := thread.outputConfigForModel(model)
	require.True(t, ok)
	assert.Equal(t, anthropic.OutputConfigEffortMax, output.Effort)

	output, ok = thread.outputConfigForModel("custom-weak-model")
	assert.False(t, ok)
	assert.Empty(t, output.Effort)
}

func TestCompactContextIntegration(t *testing.T) {
	// Live API tests require explicit opt-in, not just ambient credentials.
	if os.Getenv("KODELET_ANTHROPIC_INTEGRATION_TESTS") != "1" {
		t.Skip("set KODELET_ANTHROPIC_INTEGRATION_TESTS=1 to run live Anthropic API tests")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set, skipping integration test")
	}

	t.Run("real compact context with API call", func(t *testing.T) {
		thread, err := NewAnthropicThread(llmtypes.Config{
			Model:     "claude-haiku-4-5-20251001", // Use faster/cheaper model for testing
			MaxTokens: 1000,                        // Limit tokens for test
		})
		require.NoError(t, err)

		// Set up some realistic conversation history
		thread.AddUserMessage(context.Background(), "Help me debug this Python function", []string{}...)
		thread.messages = append(thread.messages, anthropic.MessageParam{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewTextBlock("I'd be happy to help you debug your Python function. Could you please share the code?"),
			},
		})
		thread.AddUserMessage(context.Background(), "Here's the function: def add(a, b): return a + b", []string{}...)
		thread.messages = append(thread.messages, anthropic.MessageParam{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewTextBlock("Your function looks correct. It's a simple addition function that takes two parameters and returns their sum."),
			},
		})

		// Add some tool results to verify they get cleared
		thread.ToolResults = map[string]tooltypes.StructuredToolResult{
			"tool1": {ToolName: "test_tool", Success: true, Timestamp: time.Now()},
			"tool2": {ToolName: "another_tool", Success: false, Error: "test error", Timestamp: time.Now()},
		}

		// Record initial state
		initialMessageCount := len(thread.messages)
		initialToolResultCount := len(thread.ToolResults)

		// Verify we have multiple messages and tool results
		assert.Greater(t, initialMessageCount, 2, "Should have multiple messages for meaningful test")
		assert.Greater(t, initialToolResultCount, 0, "Should have tool results to verify clearing")

		// Call the real CompactContext method with timeout
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err = thread.CompactContext(ctx)
		require.NoError(t, err, "CompactContext should succeed with real API")

		// Verify the compacting worked
		assert.Equal(t, 1, len(thread.messages), "Should be compacted to single user message")
		assert.Equal(t, initialToolResultCount, len(thread.ToolResults), "Historical tool results should be preserved")

		// Verify the single remaining message is a user message containing a summary
		if len(thread.messages) > 0 {
			assert.Equal(t, anthropic.MessageParamRoleUser, thread.messages[0].Role)
			assert.Greater(t, len(thread.messages[0].Content), 0, "Compact message should have content")

			// Extract text content and verify it's a reasonable summary
			var messageText string
			for _, block := range thread.messages[0].Content {
				if block.OfText != nil {
					messageText += block.OfText.Text
				}
			}
			assert.Greater(t, len(messageText), 50, "Compact summary should be substantial")
			assert.Contains(t, messageText, "Python", "Summary should mention the context discussed")
		}
	})

	t.Run("compact context preserves thread functionality", func(t *testing.T) {
		thread, err := NewAnthropicThread(llmtypes.Config{
			Model:     "claude-haiku-4-5-20251001",
			MaxTokens: 500,
		})
		require.NoError(t, err)

		// Add some conversation history
		thread.AddUserMessage(context.Background(), "What is 2+2?", []string{}...)
		thread.messages = append(thread.messages, anthropic.MessageParam{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewTextBlock("2+2 equals 4."),
			},
		})

		// Compact the context with timeout
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err = thread.CompactContext(ctx)
		require.NoError(t, err)

		// Verify thread is still functional by sending a new message
		thread.AddUserMessage(context.Background(), "What about 3+3?", []string{}...)

		// Should now have 2 messages: the compact summary + new user message
		assert.Equal(t, 2, len(thread.messages))
		assert.Equal(t, anthropic.MessageParamRoleUser, thread.messages[1].Role)
	})
}

func TestToolNameCasing(t *testing.T) {
	subscription := &Thread{useSubscription: true}
	standard := &Thread{}
	for _, tt := range []struct {
		input, capitalized, decapitalized string
	}{
		{"file_read", "File_read", "file_read"},
		{"File_read", "File_read", "file_read"},
		{"", "", ""},
		{"a", "A", "a"},
		{"A", "A", "a"},
		{"_test", "_test", "_test"},
		{"_Test", "_Test", "_Test"},
		{"über_tool", "Über_tool", "über_tool"},
		{"Über_tool", "Über_tool", "über_tool"},
	} {
		t.Run(tt.input, func(t *testing.T) {
			assert.Equal(t, tt.capitalized, capitalizeToolName(tt.input))
			assert.Equal(t, tt.decapitalized, decapitalizeToolName(tt.input))
			assert.Equal(t, tt.decapitalized, subscription.normalizeToolName(tt.input))
			assert.Equal(t, tt.input, standard.normalizeToolName(tt.input))
		})
	}
}

func TestToAnthropicTools(t *testing.T) {
	assert.Empty(t, toAnthropicTools([]tooltypes.Tool{}, true))
	toolList := []tooltypes.Tool{
		testTool{name: "file_read"},
		testTool{name: "bash"},
		testTool{name: "grep_tool"},
	}
	for _, tt := range []struct {
		subscription bool
		names        []string
	}{
		{true, []string{"File_read", "Bash", "Grep_tool"}},
		{false, []string{"file_read", "bash", "grep_tool"}},
	} {
		tools := toAnthropicTools(toolList, tt.subscription)
		require.Len(t, tools, len(tt.names))
		for i, name := range tt.names {
			require.NotNil(t, tools[i].OfTool)
			assert.Equal(t, name, tools[i].OfTool.Name)
		}
	}

	t.Run("raw JSON Schema", func(t *testing.T) {
		rawSchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target": map[string]any{"type": []any{"string", "null"}},
			},
			"required":             []any{"target"},
			"additionalProperties": false,
			"x-mcp-extension":      map[string]any{"enabled": true},
		}
		tools := toAnthropicTools([]tooltypes.Tool{testTool{name: "raw", rawSchema: rawSchema}}, false)
		require.Len(t, tools, 1)
		require.NotNil(t, tools[0].OfTool)

		payload, err := json.Marshal(tools[0].OfTool.InputSchema)
		require.NoError(t, err)
		var schema map[string]any
		require.NoError(t, json.Unmarshal(payload, &schema))
		assert.Equal(t, rawSchema, schema)
	})

	t.Run("schema without type is an object", func(t *testing.T) {
		rawSchema := map[string]any{
			"properties": map[string]any{"target": map[string]any{"type": "string"}},
			"required":   []any{"target", 1},
		}
		tools := toAnthropicTools([]tooltypes.Tool{testTool{name: "raw", rawSchema: rawSchema}}, false)
		payload, err := json.Marshal(tools[0].OfTool.InputSchema)
		require.NoError(t, err)
		assert.JSONEq(t, `{
			"type": "object",
			"properties": {"target": {"type": "string"}},
			"required": ["target"]
		}`, string(payload))
		assert.NotContains(t, rawSchema, "type", "the tool's own schema must not change")
	})

	t.Run("serializes identically on every request", func(t *testing.T) {
		toolList := []tooltypes.Tool{
			&tools.BashTool{},
			&tools.CodeExecuteTool{},
			testTool{name: "raw", rawSchema: stabilityTestSchema()},
		}
		assertStableJSON(t, func() any { return toAnthropicTools(toolList, false) })
	})
}

// stabilityTestSchema has enough extra keys that map-order encoding would vary.
func stabilityTestSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"target": map[string]any{"type": "string"}},
		"required":             []any{"target"},
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"$id":                  "https://example.com/raw",
		"additionalProperties": false,
		"title":                "Raw",
		"description":          "Raw schema",
		"x-first":              1,
		"x-second":             2,
	}
}

// assertStableJSON requires repeated encodings of fresh values to be identical.
func assertStableJSON(t *testing.T, value func() any) {
	t.Helper()
	first, err := json.Marshal(value())
	require.NoError(t, err)
	for range 50 {
		payload, err := json.Marshal(value())
		require.NoError(t, err)
		require.Equal(t, string(first), string(payload))
	}
}

type testTool struct {
	name      string
	rawSchema map[string]any
}

type fakeAnthropicMultiModalToolResult struct {
	tooltypes.BaseToolResult
	parts []tooltypes.ToolResultContentPart
}

func (r fakeAnthropicMultiModalToolResult) ContentParts() []tooltypes.ToolResultContentPart {
	return r.parts
}

func (t testTool) GenerateSchema() *jsonschema.Schema {
	return &jsonschema.Schema{}
}

func (t testTool) RawInputSchema() map[string]any { return t.rawSchema }

func (t testTool) Name() string {
	return t.name
}

func (t testTool) Description() string {
	return "test"
}

func (t testTool) ValidateInput(_ tooltypes.State, _ string) error {
	return nil
}

func (t testTool) Execute(_ context.Context, _ tooltypes.State, _ string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{}
}

func (t testTool) TracingKVs(_ string) ([]attribute.KeyValue, error) {
	return nil, nil
}
