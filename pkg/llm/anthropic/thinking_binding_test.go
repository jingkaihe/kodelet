package anthropic

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/pkg/llm/base"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

const thinkingPrefixMismatchError = "{\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\"," +
	"\"message\":\"messages.1.content.0: Invalid `signature` in `thinking` block. " +
	"The block is bound to a different conversation. Remove the block, or set " +
	"`thinking.block_binding.prefix_mismatch_behavior` to \\\"drop_block\\\".\"}}"

const otherInvalidRequestError = `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: too large"}}`

type thinkingBindingReply struct {
	status int
	body   string
}

type thinkingBindingRequest struct {
	path  string
	betas string
	body  map[string]any
}

func sseEvents(events ...string) string {
	var stream strings.Builder
	for _, data := range events {
		var event struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(data), &event)
		fmt.Fprintf(&stream, "event: %s\ndata: %s\n\n", event.Type, data)
	}
	return stream.String()
}

func textReplyStream(text string) string {
	return sseEvents(
		`{"type":"message_start","message":{"id":"msg_binding","type":"message","role":"assistant","model":"claude-opus-5-6","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, text),
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		`{"type":"message_stop"}`,
	)
}

func newThinkingBindingTestThread(t *testing.T, replies ...thinkingBindingReply) (*Thread, <-chan thinkingBindingRequest) {
	t.Helper()
	requests := make(chan thinkingBindingRequest, len(replies)+1)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := thinkingBindingRequest{
			path:  r.URL.Path,
			betas: strings.Join(r.Header.Values("anthropic-beta"), ","),
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&request.body))
		requests <- request
		if !assert.Less(t, calls, len(replies), "unexpected request") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		reply := replies[calls]
		calls++
		if reply.status == http.StatusOK {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(reply.status)
		}
		_, _ = io.WriteString(w, reply.body)
	}))
	t.Cleanup(func() {
		server.Close()
		assert.Equal(t, len(replies), calls, "request count")
	})
	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{Model: anthropic.ModelClaudeOpus5_6, MaxTokens: 4096}, "conv-binding"),
		client: anthropic.NewClient(
			option.WithoutEnvironmentDefaults(),
			option.WithBaseURL(server.URL),
			option.WithAPIKey("test"),
			option.WithMaxRetries(0),
		),
	}
	return thread, requests
}

func adaptiveThinkingParams() anthropic.MessageNewParams {
	return anthropic.MessageNewParams{
		Model:     anthropic.ModelClaudeOpus5_6,
		MaxTokens: 1024,
		Messages:  []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("hello"))},
		Thinking: anthropic.ThinkingConfigParamUnion{
			OfAdaptive: &anthropic.ThinkingConfigAdaptiveParam{
				Display: anthropic.ThinkingConfigAdaptiveDisplaySummarized,
			},
		},
	}
}

func assertDropsMismatchedThinking(t *testing.T, request thinkingBindingRequest, want bool) {
	t.Helper()
	thinking, _ := request.body["thinking"].(map[string]any)
	require.NotNil(t, thinking, "request must keep its thinking configuration")
	assert.Equal(t, "adaptive", thinking["type"])
	assert.Equal(t, "summarized", thinking["display"])
	if !want {
		assert.NotContains(t, thinking, "block_binding")
		assert.NotContains(t, request.betas, "thinking-binding-controls-2026-08-01")
		return
	}
	assert.Equal(t, map[string]any{"prefix_mismatch_behavior": "drop_block"}, thinking["block_binding"])
	assert.Contains(t, request.betas, "thinking-binding-controls-2026-08-01")
}

func TestIsThinkingPrefixMismatch(t *testing.T) {
	assert.False(t, isThinkingPrefixMismatch(nil))
	assert.False(t, isThinkingPrefixMismatch(assert.AnError))
}

func TestThinkingPrefixMismatchRetriesWithDropBlock(t *testing.T) {
	thread, requests := newThinkingBindingTestThread(t,
		thinkingBindingReply{http.StatusBadRequest, thinkingPrefixMismatchError},
		thinkingBindingReply{http.StatusOK, textReplyStream("recovered")},
		thinkingBindingReply{http.StatusOK, textReplyStream("next turn")},
	)
	handler := &llmtypes.StringCollectorHandler{Silent: true}

	message, err := thread.NewMessage(t.Context(), adaptiveThinkingParams(), handler, llmtypes.MessageOpt{})
	require.NoError(t, err)
	require.Len(t, message.Content, 1)
	assert.Equal(t, "recovered", message.Content[0].Text)
	assertDropsMismatchedThinking(t, <-requests, false)
	assertDropsMismatchedThinking(t, <-requests, true)

	message, err = thread.NewMessage(t.Context(), adaptiveThinkingParams(), handler, llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.Equal(t, "next turn", message.Content[0].Text)
	assertDropsMismatchedThinking(t, <-requests, true)
}

func TestThinkingPrefixMismatchIsNotRetried(t *testing.T) {
	enabledThinking := adaptiveThinkingParams()
	enabledThinking.Thinking = anthropic.ThinkingConfigParamUnion{
		OfEnabled: &anthropic.ThinkingConfigEnabledParam{BudgetTokens: 1024},
	}
	for _, tc := range []struct {
		name     string
		params   anthropic.MessageNewParams
		reply    string
		dropping bool
		wantErr  string
	}{
		{
			name:    "other invalid request",
			params:  adaptiveThinkingParams(),
			reply:   otherInvalidRequestError,
			wantErr: "max_tokens: too large",
		},
		{
			name:    "manual thinking",
			params:  enabledThinking,
			reply:   thinkingPrefixMismatchError,
			wantErr: thinkingPrefixMismatchMessage,
		},
		{
			name:     "already dropping",
			params:   adaptiveThinkingParams(),
			reply:    thinkingPrefixMismatchError,
			dropping: true,
			wantErr:  thinkingPrefixMismatchMessage,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			thread, requests := newThinkingBindingTestThread(t,
				thinkingBindingReply{http.StatusBadRequest, tc.reply},
			)
			thread.dropMismatchedThinking.Store(tc.dropping)

			_, err := thread.NewMessage(t.Context(), tc.params, &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{})
			require.ErrorContains(t, err, tc.wantErr)
			request := <-requests
			if tc.params.Thinking.OfAdaptive != nil {
				assertDropsMismatchedThinking(t, request, tc.dropping)
			}
			assert.Equal(t, tc.dropping, thread.dropMismatchedThinking.Load())
		})
	}
}

func TestNativeCompactionRecoversThinkingPrefixMismatch(t *testing.T) {
	thread, requests := newThinkingBindingTestThread(t,
		thinkingBindingReply{http.StatusBadRequest, thinkingPrefixMismatchError},
		thinkingBindingReply{
			http.StatusOK,
			compactionTestStream(nativeCompactionTestBlock, "compaction", nativeCompactionTestUsage),
		},
	)
	thread.Config.ReasoningEffort = "high"
	thread.AddUserMessage(t.Context(), "original question")
	thread.AddAssistantMessage(t.Context(), "original answer")
	thread.AddUserMessage(t.Context(), "pending request")
	params, err := thread.messageParams(anthropic.ModelClaudeOpus5_6, 4096, "system", llmtypes.MessageOpt{NoToolUse: true})
	require.NoError(t, err)

	require.NoError(t, thread.compactContextNative(t.Context(), params))
	assert.True(t, hasCompactionBlock(thread.messages))
	for _, dropping := range []bool{false, true} {
		request := <-requests
		assert.Contains(t, request.body, "compaction")
		assert.Contains(t, request.betas, anthropic.AnthropicBetaCompact2026_09_04)
		assertDropsMismatchedThinking(t, request, dropping)
	}
}

type thinkingDeltaRecorder struct {
	llmtypes.StringCollectorHandler
	deltas []string
}

func (h *thinkingDeltaRecorder) HandleThinkingDelta(delta string) {
	h.deltas = append(h.deltas, delta)
}

func TestEmptyThinkingDeltasAreNotForwarded(t *testing.T) {
	thread, _ := newThinkingBindingTestThread(t, thinkingBindingReply{http.StatusOK, sseEvents(
		`{"type":"message_start","message":{"id":"msg_thinking","type":"message","role":"assistant","model":"claude-sonnet-5-6","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Summary of the reasoning."}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"answer"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
	)})
	handler := &thinkingDeltaRecorder{StringCollectorHandler: llmtypes.StringCollectorHandler{Silent: true}}

	message, err := thread.NewMessage(t.Context(), adaptiveThinkingParams(), handler, llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.Equal(t, []string{"Summary of the reasoning."}, handler.deltas)
	require.Len(t, message.Content, 2)
	thinking := message.Content[0].AsThinking()
	assert.Equal(t, "Summary of the reasoning.", thinking.Thinking)
	assert.Equal(t, "sig", thinking.Signature)
}
