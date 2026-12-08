package google

import (
	"strings"

	"github.com/google/uuid"
	"github.com/pkg/errors"
	"google.golang.org/genai"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

// modelResponse is a complete model turn assembled from a response stream.
type modelResponse struct {
	content       *genai.Content
	usage         *genai.GenerateContentResponseUsageMetadata
	finishReason  genai.FinishReason
	finishMessage string
	responseID    string
	modelVersion  string
}

type blockKind int

const (
	blockNone blockKind = iota
	blockThinking
	blockText
)

// streamAccumulator rebuilds the model content exactly as it must be replayed.
// Thought signatures stay on the part that carried them: Gemini rejects function
// calls whose signature is missing, and only the first parallel call has one.
type streamAccumulator struct {
	response modelResponse
	handler  llmtypes.StreamingMessageHandler // nil when the caller does not stream
	block    blockKind
	emitted  bool // whether any delta reached the handler; a retry would duplicate it
}

func newStreamAccumulator(handler llmtypes.StreamingMessageHandler) *streamAccumulator {
	return &streamAccumulator{
		response: modelResponse{content: &genai.Content{Role: genai.RoleModel}},
		handler:  handler,
	}
}

func (a *streamAccumulator) add(chunk *genai.GenerateContentResponse) error {
	if chunk == nil {
		return nil
	}
	if chunk.ResponseID != "" {
		a.response.responseID = chunk.ResponseID
	}
	if chunk.ModelVersion != "" {
		a.response.modelVersion = chunk.ModelVersion
	}
	if chunk.UsageMetadata != nil {
		a.response.usage = chunk.UsageMetadata
	}
	if feedback := chunk.PromptFeedback; feedback != nil && feedback.BlockReason != "" {
		message := strings.TrimSpace(feedback.BlockReasonMessage)
		if message == "" {
			return errors.Errorf("Gemini blocked the prompt: %s", feedback.BlockReason)
		}
		return errors.Errorf("Gemini blocked the prompt: %s: %s", feedback.BlockReason, message)
	}
	if len(chunk.Candidates) == 0 || chunk.Candidates[0] == nil {
		return nil
	}
	candidate := chunk.Candidates[0]
	if candidate.FinishReason != "" {
		a.response.finishReason = candidate.FinishReason
		a.response.finishMessage = candidate.FinishMessage
	}
	if candidate.Content == nil {
		return nil
	}
	for _, part := range candidate.Content.Parts {
		a.addPart(part)
	}
	return nil
}

func (a *streamAccumulator) addPart(part *genai.Part) {
	if part == nil {
		return
	}
	parts := &a.response.content.Parts
	switch {
	case part.FunctionCall != nil:
		a.endBlock()
		call := *part.FunctionCall
		if strings.TrimSpace(call.ID) == "" {
			// Gemini accepts client-assigned IDs; Kodelet needs one to pair
			// results, structured output, and display entries.
			call.ID = newToolCallID()
		}
		clone := *part
		clone.FunctionCall = &call
		*parts = append(*parts, &clone)
	case part.Text != "":
		a.emit(part.Thought, part.Text)
		if last := lastPart(*parts); isTextOnlyPart(last) && last.Thought == part.Thought && len(last.ThoughtSignature) == 0 {
			last.Text += part.Text
			last.ThoughtSignature = part.ThoughtSignature
			return
		}
		clone := *part
		*parts = append(*parts, &clone)
	case hasPartData(part):
		a.endBlock()
		clone := *part
		*parts = append(*parts, &clone)
	case len(part.ThoughtSignature) > 0:
		// Streams can end with an empty part that only carries the signature
		// for the preceding text. The Go SDK omits empty text when encoding, so
		// replaying that part would fail; keep the signature on the text instead.
		if last := lastPart(*parts); isTextOnlyPart(last) && len(last.ThoughtSignature) == 0 {
			last.ThoughtSignature = part.ThoughtSignature
		}
	}
}

func (a *streamAccumulator) emit(thought bool, text string) {
	if a.handler == nil {
		return
	}
	a.emitted = true
	if thought {
		if a.block != blockThinking {
			if a.block == blockText {
				a.handler.HandleContentBlockEnd()
			}
			a.handler.HandleThinkingStart()
			a.block = blockThinking
		}
		a.handler.HandleThinkingDelta(text)
		return
	}
	if a.block != blockText {
		if a.block == blockThinking {
			a.handler.HandleThinkingBlockEnd()
		}
		a.block = blockText
	}
	a.handler.HandleTextDelta(text)
}

func (a *streamAccumulator) endBlock() {
	if a.handler == nil {
		return
	}
	switch a.block {
	case blockThinking:
		a.handler.HandleThinkingBlockEnd()
	case blockText:
		a.handler.HandleContentBlockEnd()
	}
	a.block = blockNone
}

func (a *streamAccumulator) finish() *modelResponse {
	a.endBlock()
	return &a.response
}

func newToolCallID() string {
	return "call_" + strings.ReplaceAll(uuid.NewString(), "-", "")
}

func lastPart(parts []*genai.Part) *genai.Part {
	if len(parts) == 0 {
		return nil
	}
	return parts[len(parts)-1]
}

// isTextOnlyPart reports whether a part holds text and no other payload.
func isTextOnlyPart(part *genai.Part) bool {
	return part != nil && part.Text != "" && part.FunctionCall == nil && !hasPartData(part)
}

// hasPartData reports whether a part has a non-text payload. Gemini rejects
// parts without any payload, which includes text parts with empty text.
func hasPartData(part *genai.Part) bool {
	return part.InlineData != nil ||
		part.FileData != nil ||
		part.FunctionResponse != nil ||
		part.ExecutableCode != nil ||
		part.CodeExecutionResult != nil ||
		part.ToolCall != nil ||
		part.ToolResponse != nil
}

func isReplayablePart(part *genai.Part) bool {
	return part != nil && (part.Text != "" || part.FunctionCall != nil || hasPartData(part))
}

// requestContents omits parts and contents the API cannot accept without
// changing the stored history, whose indexes anchor display metadata.
func requestContents(messages []*genai.Content) []*genai.Content {
	contents := make([]*genai.Content, 0, len(messages))
	for _, message := range messages {
		if message == nil {
			continue
		}
		parts := make([]*genai.Part, 0, len(message.Parts))
		for _, part := range message.Parts {
			if isReplayablePart(part) {
				parts = append(parts, part)
			}
		}
		if len(parts) == 0 {
			continue
		}
		if len(parts) == len(message.Parts) {
			contents = append(contents, message)
			continue
		}
		contents = append(contents, &genai.Content{Role: message.Role, Parts: parts})
	}
	return contents
}
