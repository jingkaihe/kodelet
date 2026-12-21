package anthropic

import (
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

const thinkingPrefixMismatchError = `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: The block is bound to a different conversation."}}`

func opus56Params(t *testing.T, thread *Thread) anthropic.MessageNewParams {
	t.Helper()
	params, err := thread.messageParams(anthropic.ModelClaudeOpus5_6, 4096, "system", llmtypes.MessageOpt{NoToolUse: true})
	require.NoError(t, err)
	return params
}

func assertDropsMismatchedThinking(t *testing.T, request compactionTestRequest, want bool) {
	t.Helper()
	betas := strings.Join(request.header.Values("anthropic-beta"), ",")
	assert.Contains(t, betas, "existing-beta")
	assert.Equal(t, want, strings.Contains(betas, "thinking-binding-controls-2026-08-01"), betas)
	thinking := `{"type": "adaptive", "display": "summarized"}`
	if want {
		thinking = `{
			"type": "adaptive",
			"display": "summarized",
			"block_binding": {"prefix_mismatch_behavior": "drop_block"}
		}`
	}
	assert.JSONEq(t, thinking, string(request.params["thinking"]))
}

func TestThinkingPrefixMismatchRetriesWithDropBlock(t *testing.T) {
	reply := compactionTestStream(`{"type":"text","text":"answer"}`, "end_turn", `{"output_tokens":2}`)
	thread, requests := newNativeCompactionTestThread(t, thinkingPrefixMismatchError, reply, reply, reply)
	params := opus56Params(t, thread)
	send := func() {
		t.Helper()
		message, err := thread.NewMessage(t.Context(), params, &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{})
		require.NoError(t, err)
		require.Len(t, message.Content, 1)
		assert.Equal(t, "answer", message.Content[0].Text)
	}

	send()
	assertDropsMismatchedThinking(t, <-requests, false)
	assertDropsMismatchedThinking(t, <-requests, true)

	send()
	assertDropsMismatchedThinking(t, <-requests, true)

	// Block binding requires adaptive thinking, which older weak models lack.
	params.Thinking = anthropic.ThinkingConfigParamOfEnabled(1024)
	send()
	assert.JSONEq(t, `{"type":"enabled","budget_tokens":1024}`, string((<-requests).params["thinking"]))
}

func TestThinkingPrefixMismatchIsNotRetried(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reply    string
		dropping bool
		wantErr  string
	}{
		{
			name:    "other invalid request",
			reply:   `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: too large"}}`,
			wantErr: "max_tokens: too large",
		},
		{
			name:     "already dropping",
			reply:    thinkingPrefixMismatchError,
			dropping: true,
			wantErr:  thinkingPrefixMismatchMessage,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			thread, _ := newNativeCompactionTestThread(t, tc.reply)
			thread.dropMismatchedThinking.Store(tc.dropping)

			_, err := thread.NewMessage(
				t.Context(), opus56Params(t, thread), &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{},
			)
			require.ErrorContains(t, err, tc.wantErr)
			assert.Equal(t, tc.dropping, thread.dropMismatchedThinking.Load())
		})
	}
}

func TestNativeCompactionRecoversThinkingPrefixMismatch(t *testing.T) {
	thread, requests := newNativeCompactionTestThread(t,
		thinkingPrefixMismatchError,
		compactionTestStream(nativeCompactionTestBlock, "compaction", nativeCompactionTestUsage),
	)

	require.NoError(t, thread.compactContextNative(t.Context(), opus56Params(t, thread)))
	assert.True(t, hasCompactionBlock(thread.messages))
	assertDropsMismatchedThinking(t, <-requests, false)
	assertDropsMismatchedThinking(t, <-requests, true)
}

type thinkingDeltaRecorder struct {
	llmtypes.StringCollectorHandler
	deltas []string
}

func (h *thinkingDeltaRecorder) HandleThinkingDelta(delta string) {
	h.deltas = append(h.deltas, delta)
}

func TestEmptyThinkingDeltasAreNotForwarded(t *testing.T) {
	thread, _ := newNativeCompactionTestThread(t, `event: message_start
data: {"type":"message_start","message":{"id":"msg_thinking","type":"message","role":"assistant","content":[],"usage":{}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"summary"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_stop
data: {"type":"message_stop"}

`)
	handler := &thinkingDeltaRecorder{StringCollectorHandler: llmtypes.StringCollectorHandler{Silent: true}}

	_, err := thread.NewMessage(t.Context(), opus56Params(t, thread), handler, llmtypes.MessageOpt{})
	require.NoError(t, err)
	assert.Equal(t, []string{"summary"}, handler.deltas)
}
