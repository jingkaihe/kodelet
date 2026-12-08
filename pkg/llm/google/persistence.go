package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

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

// cleanedMessages removes trailing content that cannot be replayed: empty
// contents and function calls that never received results.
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

// SavePendingUserMessage saves an admission checkpoint without changing live history.
// The caller must own the thread, just as when calling SendMessage.
func (t *Thread) SavePendingUserMessage(ctx context.Context, message string, images ...string) error {
	return t.Thread.SavePendingUserMessage(ctx, t, func(ctx context.Context) (context.Context, func()) {
		original := t.messages
		originalMetadata := t.GetMetadata()
		t.messages = append([]*genai.Content(nil), original...)
		return ctx, func() {
			t.messages = original
			t.RestoreMessageMetadata(originalMetadata)
		}
	}, message, images...)
}

// SaveConversation saves the current thread to the conversation store.
func (t *Thread) SaveConversation(ctx context.Context) error {
	t.ConversationMu.Lock()
	defer t.ConversationMu.Unlock()

	if !t.Persisted || t.Store == nil {
		return nil
	}
	changes := t.PendingToolResultChanges() // before the record copies results
	record, err := t.buildConversationRecord(ctx, cleanedMessages(t.messages), true)
	if err != nil {
		return err
	}
	record.ChangedToolResults = changes.IDs
	if err := t.Store.Save(ctx, record); err != nil {
		return err
	}
	t.ForgetToolResultChanges(changes)
	return nil
}

// SnapshotConversationFork captures the safe live fork source without publishing a new ID.
func (t *Thread) SnapshotConversationFork(ctx context.Context) (convtypes.ConversationRecord, error) {
	if t.ConversationForkBlocked() {
		return convtypes.ConversationRecord{}, llmtypes.ErrConversationForkUnavailable
	}
	t.ConversationMu.Lock()
	defer t.ConversationMu.Unlock()

	if !t.Persisted || t.Store == nil {
		return convtypes.ConversationRecord{}, llmtypes.ErrConversationForkUnavailable
	}
	messages := cleanedMessagesForFork(t.messages)
	record, err := t.buildConversationRecord(ctx, messages, false)
	if err != nil {
		return convtypes.ConversationRecord{}, err
	}
	if !reflect.DeepEqual(messages, t.messages) {
		// The live breakdown includes content removed from the fork snapshot.
		record.Usage.ContextBreakdown = nil
	}
	return record, nil
}

// ForkConversation snapshots the live thread into a new persisted conversation.
func (t *Thread) ForkConversation(ctx context.Context) (string, error) {
	return t.Thread.ForkConversation(ctx, t.SnapshotConversationFork)
}

func (t *Thread) buildConversationRecord(ctx context.Context, messages []*genai.Content, updateThreadMetadata bool) (convtypes.ConversationRecord, error) {
	toolResults := t.GetStructuredToolResults()
	metadata := t.GetMetadata()
	metadata = conversations.PreserveStoredConversationName(ctx, t.Store, t.ConversationID, metadata)
	if explicitName := conversations.ExplicitConversationName(metadata); updateThreadMetadata && explicitName != "" {
		t.SetMetadataValue(conversations.ConversationNameMetadataKey, explicitName)
	}
	messagesJSON, err := marshalMessages(messages)
	if err != nil {
		return convtypes.ConversationRecord{}, errors.Wrap(err, "error marshaling messages")
	}
	fallbackName, err := base.FallbackConversationName(metadata, func() ([]conversations.StreamableMessage, error) {
		entries, err := StreamMessages(messagesJSON, toolResults)
		if err != nil {
			return nil, err
		}
		return ToConversationEntries(entries), nil
	})
	if err != nil {
		return convtypes.ConversationRecord{}, err
	}
	metadata, name := conversations.EnsureConversationName(metadata, fallbackName)
	if automaticName := conversations.AutomaticConversationName(metadata); updateThreadMetadata && automaticName != "" {
		t.SetMetadataValue(conversations.ConversationAutoNameMetadataKey, automaticName)
	}
	history := t.GetCompactionHistory()
	if err := history.Validate(messagesJSON); err != nil {
		return convtypes.ConversationRecord{}, err
	}

	metadata["model"] = t.Config.Model
	metadata["platform"] = t.platform
	if profile := strings.TrimSpace(t.Config.Profile); profile != "" {
		metadata["profile"] = profile
	}
	snapshotConfig := t.Config
	if strings.TrimSpace(snapshotConfig.Provider) == "" {
		snapshotConfig.Provider = ProviderName
	}
	metadata, err = conversations.AddConfigSnapshot(metadata, snapshotConfig)
	if err != nil {
		return convtypes.ConversationRecord{}, errors.Wrap(err, "failed to persist conversation config snapshot")
	}

	now := time.Now()
	return convtypes.ConversationRecord{
		ID:                t.ConversationID,
		CWD:               t.Config.WorkingDirectory,
		RawMessages:       messagesJSON,
		CompactionHistory: history,
		Provider:          ProviderName,
		Usage:             t.GetUsage(),
		Metadata:          metadata,
		Summary:           name,
		CreatedAt:         now,
		UpdatedAt:         now,
		ToolResults:       toolResults,
	}, nil
}

// loadConversation loads a conversation from the store. It is called by
// base.Thread.EnablePersistence, which holds ConversationMu.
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
	if err := record.CompactionHistory.Validate(record.RawMessages); err != nil {
		return errors.Wrap(err, "invalid Gemini compaction history")
	}
	messages = cleanedMessages(messages)
	if history := record.CompactionHistory; history != nil && history.ActiveDisplayStart > len(messages) {
		return errors.Errorf("invalid compaction display boundary %d for %d items after Gemini cleanup",
			history.ActiveDisplayStart, len(messages))
	}

	t.messages = messages
	t.SetCompactionHistory(record.CompactionHistory)
	t.Usage = &record.Usage
	t.SetMetadata(record.Metadata)
	t.ResetStructuredToolResults(record.ToolResults)
	return nil
}

// contextHistory projects Gemini contents onto the provider-neutral shape the
// context estimator reads. Thought summaries and media are omitted, as for
// other providers; reported thinking tokens are recorded separately.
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
type StreamableMessage struct {
	Kind       string // "text", "tool-use", "tool-result", "thinking"
	Role       string // "user", "assistant"
	Content    string
	RawItem    json.RawMessage
	ToolName   string
	ToolCallID string
	Input      string
	ToolOutput string
}

// ToConversationEntries converts parsed messages to provider-neutral entries.
func ToConversationEntries(messages []StreamableMessage) []conversations.StreamableMessage {
	entries := make([]conversations.StreamableMessage, len(messages))
	for i, message := range messages {
		entries[i] = conversations.StreamableMessage{
			Kind:       message.Kind,
			Role:       message.Role,
			Content:    message.Content,
			RawItem:    message.RawItem,
			ToolName:   message.ToolName,
			ToolCallID: message.ToolCallID,
			Input:      message.Input,
			ToolOutput: message.ToolOutput,
		}
	}
	return entries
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
			output := functionResponseText(response)
			result := output
			toolName := response.Name
			if structured, ok := toolResults[response.ID]; ok {
				toolName = structured.ToolName
				if data, err := structured.MarshalJSON(); err == nil {
					result = string(data)
				}
			}
			entries = append(entries, StreamableMessage{
				Kind:       "tool-result",
				Role:       "assistant",
				ToolName:   toolName,
				ToolCallID: response.ID,
				Content:    result,
				ToolOutput: output,
			})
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
		// The Responses input shape is what display consumers already read for
		// mixed text and image user input.
		if raw, err := json.Marshal(map[string]any{"role": "user", "content": rawContent}); err == nil {
			entry.RawItem = raw
		}
	}
	// User input precedes any results in the same content, matching the order
	// in which display consumers expect them.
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
