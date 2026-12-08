package google

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"

	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

type recordingStreamHandler struct {
	events []string
}

func (h *recordingStreamHandler) HandleText(text string) { h.events = append(h.events, "text:"+text) }
func (h *recordingStreamHandler) HandleToolUse(id, name, input string) {
	h.events = append(h.events, "tool-use:"+id+":"+name+":"+input)
}
func (h *recordingStreamHandler) HandleToolResult(id, name string, _ tooltypes.ToolResult) {
	h.events = append(h.events, "tool-result:"+id+":"+name)
}
func (h *recordingStreamHandler) HandleThinking(text string) {
	h.events = append(h.events, "thinking:"+text)
}
func (h *recordingStreamHandler) HandleDone() { h.events = append(h.events, "done") }
func (h *recordingStreamHandler) HandleTextDelta(delta string) {
	h.events = append(h.events, "text-delta:"+delta)
}
func (h *recordingStreamHandler) HandleThinkingStart() { h.events = append(h.events, "thinking-start") }
func (h *recordingStreamHandler) HandleThinkingDelta(delta string) {
	h.events = append(h.events, "thinking-delta:"+delta)
}
func (h *recordingStreamHandler) HandleThinkingBlockEnd() {
	h.events = append(h.events, "thinking-end")
}
func (h *recordingStreamHandler) HandleContentBlockEnd() { h.events = append(h.events, "content-end") }

func chunkOf(parts ...*genai.Part) *genai.GenerateContentResponse {
	return &genai.GenerateContentResponse{
		ResponseID: "response-1",
		Candidates: []*genai.Candidate{{Content: &genai.Content{Role: genai.RoleModel, Parts: parts}}},
	}
}

func finishChunk(reason genai.FinishReason, usage *genai.GenerateContentResponseUsageMetadata, parts ...*genai.Part) *genai.GenerateContentResponse {
	chunk := chunkOf(parts...)
	chunk.Candidates[0].FinishReason = reason
	chunk.UsageMetadata = usage
	return chunk
}

func TestStreamAccumulatorPreservesSignaturesAsReceived(t *testing.T) {
	handler := &recordingStreamHandler{}
	accumulator := newStreamAccumulator(handler)

	for _, chunk := range []*genai.GenerateContentResponse{
		chunkOf(&genai.Part{Text: "Plan", Thought: true}),
		chunkOf(&genai.Part{Text: "ning", Thought: true}),
		chunkOf(&genai.Part{
			FunctionCall:     &genai.FunctionCall{ID: "call_a", Name: "read", Args: map[string]any{"path": "a"}},
			ThoughtSignature: []byte("signature-a"),
		}),
		chunkOf(&genai.Part{FunctionCall: &genai.FunctionCall{Name: "read", Args: map[string]any{"path": "b"}}}),
		// Vertex ends streams with a part that has no payload; replaying it is rejected.
		finishChunk(genai.FinishReasonStop, &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 10}, &genai.Part{}),
	} {
		require.NoError(t, accumulator.add(chunk))
	}
	response := accumulator.finish()

	parts := response.content.Parts
	require.Len(t, parts, 3)
	assert.Equal(t, genai.RoleModel, response.content.Role)
	assert.Equal(t, "Planning", parts[0].Text)
	assert.True(t, parts[0].Thought)
	assert.Equal(t, []byte("signature-a"), parts[1].ThoughtSignature)
	assert.Equal(t, "call_a", parts[1].FunctionCall.ID)
	assert.Empty(t, parts[2].ThoughtSignature, "only the first parallel call carries a signature")
	assert.True(t, strings.HasPrefix(parts[2].FunctionCall.ID, "call_"), "missing call IDs are assigned")
	assert.Equal(t, genai.FinishReasonStop, response.finishReason)
	assert.Equal(t, "response-1", response.responseID)
	assert.EqualValues(t, 10, response.usage.PromptTokenCount)
	assert.True(t, accumulator.emitted)
	assert.Equal(t, []string{"thinking-start", "thinking-delta:Plan", "thinking-delta:ning", "thinking-end"}, handler.events)
}

func TestStreamAccumulatorKeepsTrailingTextSignature(t *testing.T) {
	handler := &recordingStreamHandler{}
	accumulator := newStreamAccumulator(handler)

	for _, chunk := range []*genai.GenerateContentResponse{
		chunkOf(&genai.Part{Text: "Thinking", Thought: true}),
		chunkOf(&genai.Part{Text: "Hello"}),
		chunkOf(&genai.Part{Text: ", world"}),
		finishChunk(genai.FinishReasonStop, nil, &genai.Part{ThoughtSignature: []byte("signature-text")}),
	} {
		require.NoError(t, accumulator.add(chunk))
	}
	response := accumulator.finish()

	parts := response.content.Parts
	require.Len(t, parts, 2)
	assert.Equal(t, "Hello, world", parts[1].Text)
	assert.Equal(t, []byte("signature-text"), parts[1].ThoughtSignature,
		"a signature in an empty trailing part moves to the text it follows")
	assert.Equal(t, []string{
		"thinking-start", "thinking-delta:Thinking", "thinking-end",
		"text-delta:Hello", "text-delta:, world", "content-end",
	}, handler.events)
}

func TestStreamAccumulatorDoesNotMergeAcrossSignatures(t *testing.T) {
	accumulator := newStreamAccumulator(nil)
	require.NoError(t, accumulator.add(chunkOf(&genai.Part{Text: "first", ThoughtSignature: []byte("one")})))
	require.NoError(t, accumulator.add(chunkOf(&genai.Part{Text: "second"})))
	response := accumulator.finish()

	require.Len(t, response.content.Parts, 2)
	assert.Equal(t, []byte("one"), response.content.Parts[0].ThoughtSignature)
	assert.Equal(t, "second", response.content.Parts[1].Text)
	assert.False(t, accumulator.emitted, "nothing is emitted without a streaming handler")
}

func TestStreamAccumulatorReportsBlockedPrompts(t *testing.T) {
	accumulator := newStreamAccumulator(nil)
	err := accumulator.add(&genai.GenerateContentResponse{PromptFeedback: &genai.GenerateContentResponsePromptFeedback{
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
	assert.Same(t, user, contents[0], "valid contents are passed through unchanged")
	require.Len(t, contents[1].Parts, 1)
	assert.Equal(t, "ok", contents[1].Parts[0].Text)
	assert.Len(t, model.Parts, 2, "stored history is not modified")
}
