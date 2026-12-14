package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pkg/errors"
	"google.golang.org/genai"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

func marshalMessages(messages []*genai.Content) ([]byte, error) {
	if messages == nil {
		messages = []*genai.Content{}
	}
	return json.Marshal(messages)
}

// DeserializeMessages decodes persisted Gemini contents.
func DeserializeMessages(raw []byte) ([]*genai.Content, error) {
	var messages []*genai.Content
	if err := json.Unmarshal(raw, &messages); err != nil {
		return nil, errors.Wrap(err, "failed to decode Gemini messages")
	}
	return messages, nil
}

func hasReplayableParts(content *genai.Content) bool {
	if content == nil {
		return false
	}
	for _, part := range content.Parts {
		if isReplayablePart(part) {
			return true
		}
	}
	return false
}

// cleanedMessages drops trailing empty contents and unanswered function calls.
func cleanedMessages(messages []*genai.Content) []*genai.Content {
	cleaned := append([]*genai.Content(nil), messages...)
	for len(cleaned) > 0 {
		last := cleaned[len(cleaned)-1]
		if !hasReplayableParts(last) || (last.Role == genai.RoleModel && len(toolCallsFromContent(last)) > 0) {
			cleaned = cleaned[:len(cleaned)-1]
			continue
		}
		break
	}
	return cleaned
}

func (t *Thread) dropUnansweredCalls() {
	if cleaned := cleanedMessages(t.messages); len(cleaned) != len(t.messages) {
		t.messages = cleaned
		t.SetContextBreakdown(nil)
	}
}

// cleanedMessagesForFork keeps text produced before unanswered function calls.
func cleanedMessagesForFork(messages []*genai.Content) []*genai.Content {
	cleaned := append([]*genai.Content(nil), messages...)
	for len(cleaned) > 0 {
		lastIndex := len(cleaned) - 1
		last := cleaned[lastIndex]
		if !hasReplayableParts(last) {
			cleaned = cleaned[:lastIndex]
			continue
		}
		if last.Role != genai.RoleModel || len(toolCallsFromContent(last)) == 0 {
			break
		}
		kept := &genai.Content{Role: last.Role}
		for _, part := range last.Parts {
			if part != nil && part.FunctionCall == nil {
				kept.Parts = append(kept.Parts, part)
			}
		}
		if !hasReplayableParts(kept) {
			cleaned = cleaned[:lastIndex]
			continue
		}
		cleaned[lastIndex] = kept
		break
	}
	return cleaned
}

func (t *Thread) messageHistory() base.MessageHistory[*genai.Content] {
	return base.MessageHistory[*genai.Content]{
		Thread:       t.Thread,
		Messages:     &t.messages,
		Clean:        cleanedMessages,
		CleanForFork: cleanedMessagesForFork,
		BuildRecord:  t.buildConversationRecord,
	}
}

// SaveConversation saves a cleaned copy of the current thread.
func (t *Thread) SaveConversation(ctx context.Context) error {
	return t.messageHistory().Save(ctx)
}

// SavePendingUserMessage saves an admission checkpoint without changing live history.
func (t *Thread) SavePendingUserMessage(ctx context.Context, message string, images ...string) error {
	return t.messageHistory().SavePending(ctx, t, message, images...)
}

// SnapshotConversationFork captures the safe live fork source without publishing a new ID.
func (t *Thread) SnapshotConversationFork(ctx context.Context) (convtypes.ConversationRecord, error) {
	return t.messageHistory().SnapshotFork(ctx)
}

// ForkConversation snapshots the live thread into a new persisted conversation.
func (t *Thread) ForkConversation(ctx context.Context) (string, error) {
	return t.Thread.ForkConversation(ctx, t.SnapshotConversationFork)
}

func (t *Thread) buildConversationRecord(ctx context.Context, messages []*genai.Content, updateThreadMetadata bool) (convtypes.ConversationRecord, error) {
	record := convtypes.ConversationRecord{
		Provider:    t.Provider(),
		ToolResults: t.GetStructuredToolResults(),
		Metadata:    t.RecordMetadata(ctx, t.GetMetadata(), updateThreadMetadata),
	}
	raw, err := marshalMessages(messages)
	if err != nil {
		return convtypes.ConversationRecord{}, errors.Wrap(err, "error marshaling messages")
	}
	record.RawMessages = raw
	if err := base.NameRecord(t.Thread, &record, updateThreadMetadata, StreamMessages); err != nil {
		return convtypes.ConversationRecord{}, err
	}
	record.CompactionHistory = t.GetCompactionHistory()
	if err := record.CompactionHistory.Validate(record.RawMessages); err != nil {
		return convtypes.ConversationRecord{}, err
	}
	record.Metadata["platform"] = t.platform
	record.Usage = t.GetUsage()
	record, err = t.FinalizeRecord(record, t.Config)
	// Google snapshots use one timestamp for both fields.
	record.UpdatedAt = record.CreatedAt
	return record, err
}

// loadConversation is called by EnablePersistence with ConversationMu held.
func (t *Thread) loadConversation(ctx context.Context) error {
	if !t.Persisted || t.Store == nil {
		return nil
	}
	record, err := t.Store.Load(ctx, t.ConversationID)
	if err != nil {
		return err
	}
	if record.Provider != "" && record.Provider != ProviderName {
		return errors.Errorf("cannot load provider %q conversation into a Google thread", record.Provider)
	}
	messages, err := DeserializeMessages(record.RawMessages)
	if err != nil {
		return err
	}
	return t.messageHistory().Restore(record, messages, "Gemini")
}

// contextHistory maps contents to the shape the context estimator reads,
// omitting thought summaries and media as for other providers.
func contextHistory(messages []*genai.Content) []map[string]any {
	history := make([]map[string]any, 0, len(messages))
	for _, content := range messages {
		if content == nil {
			continue
		}
		blocks := make([]any, 0, len(content.Parts))
		for _, part := range content.Parts {
			switch {
			case part == nil || part.Thought:
			case part.FunctionCall != nil:
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    part.FunctionCall.ID,
					"name":  part.FunctionCall.Name,
					"input": part.FunctionCall.Args,
				})
			case part.FunctionResponse != nil:
				blocks = append(blocks, map[string]any{
					"type":        "tool_result",
					"tool_use_id": part.FunctionResponse.ID,
					"content":     []any{map[string]any{"type": "text", "text": functionResponseText(part.FunctionResponse)}},
				})
			case part.Text != "":
				blocks = append(blocks, map[string]any{"type": "text", "text": part.Text})
			}
		}
		history = append(history, map[string]any{"role": displayRole(content.Role), "content": blocks})
	}
	return history
}

// StreamableMessage contains parsed message data for streaming.
type StreamableMessage base.StreamableMessage

// ToConversationEntries converts parsed messages to provider-neutral entries.
func ToConversationEntries(messages []StreamableMessage) []conversations.StreamableMessage {
	return base.ToConversationEntries(messages)
}

// StreamMessages parses raw messages into normalized persisted conversation entries.
func StreamMessages(rawMessages json.RawMessage, toolResults map[string]tooltypes.StructuredToolResult) ([]StreamableMessage, error) {
	messages, err := DeserializeMessages(rawMessages)
	if err != nil {
		return nil, err
	}
	var streamable []StreamableMessage
	for _, content := range messages {
		if content == nil {
			continue
		}
		if content.Role == genai.RoleModel {
			streamable = append(streamable, modelEntries(content)...)
			continue
		}
		streamable = append(streamable, userEntries(content, toolResults)...)
	}
	return streamable, nil
}

func modelEntries(content *genai.Content) []StreamableMessage {
	var entries []StreamableMessage
	for _, part := range content.Parts {
		switch {
		case part == nil:
		case part.FunctionCall != nil:
			entries = append(entries, StreamableMessage{
				Kind:       "tool-use",
				Role:       "assistant",
				ToolName:   part.FunctionCall.Name,
				ToolCallID: part.FunctionCall.ID,
				Input:      functionCallArguments(part.FunctionCall),
			})
		case part.Text == "":
		case part.Thought:
			entries = append(entries, StreamableMessage{
				Kind:    "thinking",
				Role:    "assistant",
				Content: strings.TrimLeft(part.Text, "\n"),
			})
		default:
			entries = append(entries, StreamableMessage{Kind: "text", Role: "assistant", Content: part.Text})
		}
	}
	return entries
}

func userEntries(content *genai.Content, toolResults map[string]tooltypes.StructuredToolResult) []StreamableMessage {
	var entries []StreamableMessage
	var texts []string
	var rawContent []map[string]any
	hasImage := false
	for _, part := range content.Parts {
		switch {
		case part == nil:
		case part.FunctionResponse != nil:
			response := part.FunctionResponse
			entries = append(entries, base.ToolResultMessage(response.ID, response.Name, functionResponseText(response), toolResults))
		case part.InlineData != nil:
			hasImage = true
			rawContent = append(rawContent, map[string]any{
				"type":      "input_image",
				"image_url": base.DataURLFromBase64Payload(part.InlineData.MIMEType, base64.StdEncoding.EncodeToString(part.InlineData.Data)),
			})
		case part.Text != "":
			texts = append(texts, part.Text)
			rawContent = append(rawContent, map[string]any{"type": "input_text", "text": part.Text})
		}
	}
	if len(texts) == 0 && !hasImage {
		return entries
	}
	entry := StreamableMessage{Kind: "text", Role: "user", Content: strings.Join(texts, "\n\n")}
	if hasImage {
		// Display consumers read mixed text and image input in the Responses shape.
		if raw, err := json.Marshal(map[string]any{"role": "user", "content": rawContent}); err == nil {
			entry.RawItem = raw
		}
	}
	return append([]StreamableMessage{entry}, entries...)
}

// ExtractMessages converts persisted Gemini contents to the common message format.
func ExtractMessages(rawMessages []byte, toolResults map[string]tooltypes.StructuredToolResult) ([]llmtypes.Message, error) {
	messages, err := DeserializeMessages(rawMessages)
	if err != nil {
		return nil, err
	}
	var result []llmtypes.Message
	for _, content := range messages {
		if content == nil {
			continue
		}
		role := displayRole(content.Role)
		for _, part := range content.Parts {
			switch {
			case part == nil:
			case part.FunctionCall != nil:
				result = append(result, llmtypes.Message{
					Role:    "assistant",
					Content: fmt.Sprintf("🔧 Using tool: %s with input: %s", part.FunctionCall.Name, functionCallArguments(part.FunctionCall)),
				})
			case part.FunctionResponse != nil:
				text := functionResponseText(part.FunctionResponse)
				if structured, ok := toolResults[part.FunctionResponse.ID]; ok {
					text = renderers.NewRendererRegistry().Render(structured)
				}
				result = append(result, llmtypes.Message{
					Role:    "assistant",
					Content: fmt.Sprintf("🔄 Tool result:\n%s", text),
				})
			case part.InlineData != nil:
				result = append(result, llmtypes.Message{
					Role:    role,
					Content: fmt.Sprintf("Inline image input (%s).", part.InlineData.MIMEType),
				})
			case part.Text == "":
			case part.Thought:
				result = append(result, llmtypes.Message{
					Role:    "assistant",
					Content: fmt.Sprintf("💭 Thinking: %s", strings.TrimLeft(part.Text, "\n")),
				})
			default:
				result = append(result, llmtypes.Message{Role: role, Content: part.Text})
			}
		}
	}
	return result, nil
}
