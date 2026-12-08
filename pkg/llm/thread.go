// Package llm provides a unified interface for Large Language Model providers.
// It abstracts different LLM providers (Anthropic Claude, OpenAI GPT, Google Gemini) behind
// a common Thread interface for consistent interaction patterns.
package llm

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/llm/anthropic"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/llm/google"
	"github.com/jingkaihe/kodelet/pkg/llm/openai"
	"github.com/jingkaihe/kodelet/pkg/llm/openai/responses"
	"github.com/jingkaihe/kodelet/pkg/logger"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

var defaultModelAliases = map[string]string{
	"gpt-6":   "gpt-6-astra",
	"gpt-5.6": "gpt-5.6-sol",
}

func withDefaultModelAliases(aliases map[string]string) map[string]string {
	merged := make(map[string]string, len(defaultModelAliases)+len(aliases))
	for alias, model := range defaultModelAliases {
		merged[alias] = model
	}
	for alias, model := range aliases {
		merged[alias] = model
	}
	return merged
}

// resolveModelAlias resolves a model name through configured aliases plus
// built-in defaults. User-configured aliases take precedence over defaults.
// If the model name exists as an alias, returns the mapped full name.
// Otherwise returns the original model name unchanged.
func resolveModelAlias(modelName string, aliases map[string]string) string {
	aliases = withDefaultModelAliases(aliases)

	logger.G(context.TODO()).
		WithField("modelName", modelName).
		WithField("aliases", aliases).Debug("Resolving model alias")

	if resolvedName, exists := aliases[modelName]; exists {
		return resolvedName
	}

	return modelName
}

// Storage is the persistence a thread uses; see base.Storage.
type Storage = base.Storage

// ThreadOption configures a thread created by NewThread.
type ThreadOption func(*threadOptions)

type threadOptions struct {
	storage Storage
}

// WithStorage gives the thread the stores it persists to and reads steering
// from. A thread created without a conversation store cannot be persisted.
func WithStorage(storage Storage) ThreadOption {
	return func(options *threadOptions) {
		options.storage = storage
	}
}

// NewThread creates a new thread based on the model specified in the config
func NewThread(config llmtypes.Config, opts ...ThreadOption) (llmtypes.Thread, error) {
	var options threadOptions
	for _, opt := range opts {
		opt(&options)
	}
	thread, err := newProviderThread(config)
	if err != nil {
		return nil, err
	}
	setter, ok := thread.(interface{ SetStorage(base.Storage) })
	if !ok {
		return nil, errors.Errorf("%T does not support conversation storage", thread)
	}
	setter.SetStorage(options.storage)
	return thread, nil
}

func newProviderThread(config llmtypes.Config) (llmtypes.Thread, error) {
	if !config.ModelAliasesResolved {
		config.Model = resolveModelAlias(config.Model, config.Aliases)
		config.WeakModel = resolveModelAlias(config.WeakModel, config.Aliases)
	}
	if err := llmtypes.NormalizeReasoningConfig(&config); err != nil {
		return nil, err
	}

	// Create thread based on provider
	switch strings.ToLower(config.Provider) {
	case "openai":
		return openai.NewThread(config)
	case "anthropic":
		return anthropic.NewAnthropicThread(config)
	case google.ProviderName:
		return google.NewThread(config)
	default:
		return nil, errors.Errorf("unsupported provider: %s", config.Provider)
	}
}

// CloseThread releases provider-specific resources owned by a thread. Providers
// without explicit resources do not need to implement Close.
func CloseThread(thread llmtypes.Thread) error {
	if thread == nil {
		return nil
	}
	closer, ok := thread.(interface{ Close() error })
	if !ok {
		return nil
	}
	return closer.Close()
}

func extractDisplayMessages(provider string, rawMessages []byte, metadata map[string]any, toolResults map[string]tooltypes.StructuredToolResult, userOrdinal *int) ([]llmtypes.Message, error) {
	if strings.EqualFold(provider, "openai") && openai.RecordUsesResponsesMode(metadata, rawMessages) {
		provider = "openai-responses"
	}
	return conversations.ProjectHistorySegment(rawMessages, metadata, userOrdinal,
		func(raw json.RawMessage) ([]llmtypes.Message, error) {
			return extractMessages(provider, raw, metadata, toolResults)
		}, func(message *llmtypes.Message, source conversations.UserMessageProvenance) {
			if message.Role == "user" && source.ExtensionID != "" {
				message.Role = "extension"
				message.Content = "Extension: " + source.ExtensionID + "\n\n" + message.Content
			}
		})
}

func extractMessages(provider string, rawMessages []byte, metadata map[string]any, toolResults map[string]tooltypes.StructuredToolResult) ([]llmtypes.Message, error) {
	var messages []llmtypes.Message
	var err error
	provider = strings.TrimSpace(strings.ToLower(provider))

	switch provider {
	case "anthropic":
		messages, err = anthropic.ExtractMessages(rawMessages, toolResults)
	case google.ProviderName:
		messages, err = google.ExtractMessages(rawMessages, toolResults)
	case "openai", "openai-responses":
		if provider == "openai-responses" || openai.RecordUsesResponsesMode(metadata, rawMessages) {
			messages, err = openai.ExtractResponsesMessages(rawMessages, toolResults)
		} else {
			messages, err = openai.ExtractMessages(rawMessages, toolResults)
		}
	default:
		return nil, errors.Errorf("unsupported provider: %s", provider)
	}
	if err != nil {
		return nil, err
	}
	return conversations.ApplyDisplayToLLMMessages(messages, metadata), nil
}

// ExtractConversationRecordEntries projects full display history without changing active model input.
func ExtractConversationRecordEntries(record convtypes.ConversationRecord) ([]conversations.StreamableMessage, error) {
	var entries []conversations.StreamableMessage
	userOrdinal := 0
	if history := record.CompactionHistory; history != nil {
		for _, segment := range history.Segments {
			messages, err := extractDisplayEntries(record.Provider, segment.RawMessages, record.Metadata, record.ToolResults, &userOrdinal)
			if err != nil {
				return nil, err
			}
			entries = append(entries, messages...)
			marker := segment.Marker
			entries = append(entries, conversations.StreamableMessage{
				Kind: "context-compacted", Role: "assistant", Compaction: &marker,
			})
		}
	}
	visible, err := record.CompactionHistory.VisibleMessages(record.RawMessages)
	if err != nil {
		return nil, err
	}
	messages, err := extractDisplayEntries(record.Provider, visible, record.Metadata, record.ToolResults, &userOrdinal)
	if err != nil {
		return nil, err
	}
	return append(entries, messages...), nil
}

// ExtractConversationRecordMessages provides the complete transcript for text and JSON exports.
func ExtractConversationRecordMessages(record convtypes.ConversationRecord) ([]llmtypes.Message, error) {
	var messages []llmtypes.Message
	userOrdinal := 0
	if history := record.CompactionHistory; history != nil {
		for _, segment := range history.Segments {
			entries, err := extractDisplayMessages(record.Provider, segment.RawMessages, record.Metadata, record.ToolResults, &userOrdinal)
			if err != nil {
				return nil, err
			}
			messages = append(messages, entries...)
			content := "Context compacted"
			if segment.Marker.Summary != "" {
				content += "\n\n" + segment.Marker.Summary
			}
			messages = append(messages, llmtypes.Message{Role: "assistant", Content: content})
		}
	}
	visible, err := record.CompactionHistory.VisibleMessages(record.RawMessages)
	if err != nil {
		return nil, err
	}
	entries, err := extractDisplayMessages(record.Provider, visible, record.Metadata, record.ToolResults, &userOrdinal)
	if err != nil {
		return nil, err
	}
	return append(messages, entries...), nil
}

func extractDisplayEntries(provider string, rawMessages []byte, metadata map[string]any, toolResults map[string]tooltypes.StructuredToolResult, userOrdinal *int) ([]conversations.StreamableMessage, error) {
	if strings.EqualFold(provider, "openai") && openai.RecordUsesResponsesMode(metadata, rawMessages) {
		provider = "openai-responses"
	}
	return conversations.ProjectHistorySegment(rawMessages, metadata, userOrdinal,
		func(raw json.RawMessage) ([]conversations.StreamableMessage, error) {
			return extractConversationEntries(provider, raw, metadata, toolResults)
		}, func(message *conversations.StreamableMessage, source conversations.UserMessageProvenance) {
			if message.Role == "user" {
				message.ExtensionID = source.ExtensionID
			}
		})
}

func extractConversationEntries(provider string, rawMessages []byte, metadata map[string]any, toolResults map[string]tooltypes.StructuredToolResult) ([]conversations.StreamableMessage, error) {
	var messages []conversations.StreamableMessage
	var err error
	provider = strings.TrimSpace(strings.ToLower(provider))

	switch provider {
	case "anthropic":
		msgs, err := anthropic.StreamMessages(rawMessages, toolResults)
		if err != nil {
			return nil, err
		}
		messages = convertAnthropicStreamableMessages(msgs)
	case google.ProviderName:
		msgs, err := google.StreamMessages(rawMessages, toolResults)
		if err != nil {
			return nil, err
		}
		messages = google.ToConversationEntries(msgs)
	case "openai", "openai-responses":
		if provider == "openai-responses" || openai.RecordUsesResponsesMode(metadata, rawMessages) {
			msgs, err := openai.StreamResponsesMessages(rawMessages, toolResults)
			if err != nil {
				return nil, err
			}
			messages = convertResponsesStreamableMessages(msgs)
		} else {
			msgs, err := openai.StreamMessages(rawMessages, toolResults)
			if err != nil {
				return nil, err
			}
			messages = convertOpenAIStreamableMessages(msgs)
		}
	default:
		return nil, errors.Errorf("unsupported provider: %s", provider)
	}
	if err != nil {
		return nil, err
	}
	return conversations.ApplyDisplayToStreamableMessages(messages, metadata), nil
}

func convertAnthropicStreamableMessages(msgs []anthropic.StreamableMessage) []conversations.StreamableMessage {
	result := make([]conversations.StreamableMessage, len(msgs))
	for i, msg := range msgs {
		result[i] = conversations.StreamableMessage{
			Kind:       msg.Kind,
			Role:       msg.Role,
			Content:    msg.Content,
			RawItem:    msg.RawItem,
			ToolName:   msg.ToolName,
			ToolCallID: msg.ToolCallID,
			Input:      msg.Input,
			ToolOutput: msg.ToolOutput,
		}
	}
	return result
}

func convertOpenAIStreamableMessages(msgs []openai.StreamableMessage) []conversations.StreamableMessage {
	result := make([]conversations.StreamableMessage, len(msgs))
	for i, msg := range msgs {
		result[i] = conversations.StreamableMessage{
			Kind:       msg.Kind,
			Role:       msg.Role,
			Content:    msg.Content,
			RawItem:    msg.RawItem,
			ToolName:   msg.ToolName,
			ToolCallID: msg.ToolCallID,
			Input:      msg.Input,
			ToolOutput: msg.ToolOutput,
		}
	}
	return result
}

func convertResponsesStreamableMessages(msgs []responses.StreamableMessage) []conversations.StreamableMessage {
	result := make([]conversations.StreamableMessage, len(msgs))
	for i, msg := range msgs {
		result[i] = conversations.StreamableMessage{
			Kind:       msg.Kind,
			Role:       msg.Role,
			Content:    msg.Content,
			RawItem:    msg.RawItem,
			ToolName:   msg.ToolName,
			ToolCallID: msg.ToolCallID,
			Input:      msg.Input,
			ToolOutput: msg.ToolOutput,
		}
	}
	return result
}
