package google

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

type recordingStreamHandler struct {
	events []string
}

func (h *recordingStreamHandler) record(event string) {
	h.events = append(h.events, event)
}

func (h *recordingStreamHandler) HandleText(text string) { h.record("text:" + text) }

func (h *recordingStreamHandler) HandleToolUse(id, name, input string) {
	h.record("tool-use:" + id + ":" + name + ":" + input)
}

func (h *recordingStreamHandler) HandleToolResult(id, name string, _ tooltypes.ToolResult) {
	h.record("tool-result:" + id + ":" + name)
}

func (h *recordingStreamHandler) HandleThinking(text string) { h.record("thinking:" + text) }

func (h *recordingStreamHandler) HandleDone() { h.record("done") }

func (h *recordingStreamHandler) HandleTextDelta(delta string) { h.record("text-delta:" + delta) }

func (h *recordingStreamHandler) HandleThinkingStart() { h.record("thinking-start") }

func (h *recordingStreamHandler) HandleThinkingDelta(delta string) {
	h.record("thinking-delta:" + delta)
}

func (h *recordingStreamHandler) HandleThinkingBlockEnd() { h.record("thinking-end") }

func (h *recordingStreamHandler) HandleContentBlockEnd() { h.record("content-end") }

func (h *recordingStreamHandler) HandleCompaction(_ llmtypes.CompactionMarker, beforeCurrentUser bool) {
	h.record("compaction:before-current-user=" + strconv.FormatBool(beforeCurrentUser))
}

func chunkOf(parts ...*genai.Part) *genai.GenerateContentResponse {
	return &genai.GenerateContentResponse{
		ResponseID: "response-1",
		Candidates: []*genai.Candidate{{Content: &genai.Content{Role: genai.RoleModel, Parts: parts}}},
	}
}

func stopChunk(usage *genai.GenerateContentResponseUsageMetadata, parts ...*genai.Part) *genai.GenerateContentResponse {
	chunk := chunkOf(parts...)
	chunk.Candidates[0].FinishReason = genai.FinishReasonStop
	chunk.UsageMetadata = usage
	return chunk
}

func TestStreamAccumulatorMergesTextAndKeepsSignatures(t *testing.T) {
	handler := &recordingStreamHandler{}
	accumulator := newStreamAccumulator(handler)
	for _, chunk := range []*genai.GenerateContentResponse{
		chunkOf(&genai.Part{Text: "Plan", Thought: true}),
		chunkOf(&genai.Part{Text: "ning", Thought: true}),
		chunkOf(&genai.Part{Text: "Hello"}),
		chunkOf(&genai.Part{Text: ", world"}),
		// Streams can end text with an empty part that only carries its signature.
		chunkOf(&genai.Part{ThoughtSignature: []byte("text-signature")}),
		stopChunk(nil, &genai.Part{Text: "More"}),
	} {
		require.NoError(t, accumulator.add(chunk))
	}
	response := accumulator.finish()

	parts := response.content.Parts
	require.Len(t, parts, 3)
	assert.Equal(t, &genai.Part{Text: "Planning", Thought: true}, parts[0])
	assert.Equal(t, &genai.Part{Text: "Hello, world", ThoughtSignature: []byte("text-signature")}, parts[1])
	assert.Equal(t, &genai.Part{Text: "More"}, parts[2], "text is not merged across a signature")
	assert.Equal(t, genai.FinishReasonStop, response.finishReason)
	assert.Equal(t, []string{
		"thinking-start", "thinking-delta:Plan", "thinking-delta:ning", "thinking-end",
		"text-delta:Hello", "text-delta:, world", "text-delta:More", "content-end",
	}, handler.events)
}

func TestStreamAccumulatorReportsBlockedPrompts(t *testing.T) {
	err := newStreamAccumulator(nil).add(&genai.GenerateContentResponse{PromptFeedback: &genai.GenerateContentResponsePromptFeedback{
		BlockReason:        genai.BlockedReasonSafety,
		BlockReasonMessage: "unsafe",
	}})
	require.ErrorContains(t, err, "Gemini blocked the prompt: SAFETY: unsafe")
}

func TestRequestContentsOmitsUnreplayableParts(t *testing.T) {
	user := genai.NewContentFromText("hi", genai.RoleUser)
	model := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{Text: "ok"}, {ThoughtSignature: []byte("x")}}}
	empty := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{}}}

	contents := requestContents([]*genai.Content{user, nil, model, empty})

	require.Len(t, contents, 2)
	assert.Same(t, user, contents[0])
	assert.Equal(t, []*genai.Part{{Text: "ok"}}, contents[1].Parts)
	assert.Len(t, model.Parts, 2, "stored history is not modified")
}
