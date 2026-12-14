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
	"github.com/jingkaihe/kodelet/pkg/logger"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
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

func streamEntries[M ~base.StreamableMessage](messages []M, err error) ([]conversations.StreamableMessage, error) {
	if err != nil {
		return nil, err
	}
	return base.ToConversationEntries(messages), nil
}

// ExtractConversationRecordEntries projects full display history without changing active model input.
func ExtractConversationRecordEntries(record convtypes.ConversationRecord) ([]conversations.StreamableMessage, error) {
	convert := func(provider string, raw json.RawMessage) ([]conversations.StreamableMessage, error) {
		var messages []conversations.StreamableMessage
		var err error
		switch provider {
		case "anthropic":
			messages, err = streamEntries(anthropic.StreamMessages(raw, record.ToolResults))
		case google.ProviderName:
			messages, err = streamEntries(google.StreamMessages(raw, record.ToolResults))
		case "openai":
			messages, err = streamEntries(openai.StreamMessages(raw, record.ToolResults))
		case "openai-responses":
			messages, err = streamEntries(openai.StreamResponsesMessages(raw, record.ToolResults))
		default:
			return nil, errors.Errorf("unsupported provider: %s", provider)
		}
		if err != nil {
			return nil, err
		}
		return conversations.ApplyDisplayToStreamableMessages(messages, record.Metadata), nil
	}
	attribute := func(message *conversations.StreamableMessage, source conversations.UserMessageProvenance) {
		if message.Role == "user" {
			message.ExtensionID = source.ExtensionID
		}
	}
	return projectHistory(record, convert, attribute, func(marker llmtypes.CompactionMarker) conversations.StreamableMessage {
		return conversations.StreamableMessage{Kind: "context-compacted", Role: "assistant", Compaction: &marker}
	})
}

// ExtractConversationRecordMessages provides the complete transcript for text and JSON exports.
func ExtractConversationRecordMessages(record convtypes.ConversationRecord) ([]llmtypes.Message, error) {
	convert := func(provider string, raw json.RawMessage) ([]llmtypes.Message, error) {
		var messages []llmtypes.Message
		var err error
		switch provider {
		case "anthropic":
			messages, err = anthropic.ExtractMessages(raw, record.ToolResults)
		case google.ProviderName:
			messages, err = google.ExtractMessages(raw, record.ToolResults)
		case "openai":
			messages, err = openai.ExtractMessages(raw, record.ToolResults)
		case "openai-responses":
			messages, err = openai.ExtractResponsesMessages(raw, record.ToolResults)
		default:
			return nil, errors.Errorf("unsupported provider: %s", provider)
		}
		if err != nil {
			return nil, err
		}
		return conversations.ApplyDisplayToLLMMessages(messages, record.Metadata), nil
	}
	attribute := func(message *llmtypes.Message, source conversations.UserMessageProvenance) {
		if message.Role == "user" && source.ExtensionID != "" {
			message.Role = "extension"
			message.Content = "Extension: " + source.ExtensionID + "\n\n" + message.Content
		}
	}
	return projectHistory(record, convert, attribute, func(marker llmtypes.CompactionMarker) llmtypes.Message {
		content := "Context compacted"
		if marker.Summary != "" {
			content += "\n\n" + marker.Summary
		}
		return llmtypes.Message{Role: "assistant", Content: content}
	})
}

// projectHistory keeps user ordinals and compaction boundaries identical across
// exports, even when the provider renders a raw item as several messages.
func projectHistory[T any](
	record convtypes.ConversationRecord,
	convert func(string, json.RawMessage) ([]T, error),
	attribute func(*T, conversations.UserMessageProvenance),
	marker func(llmtypes.CompactionMarker) T,
) ([]T, error) {
	userOrdinal := 0
	project := func(raw json.RawMessage) ([]T, error) {
		// Detect legacy Responses records before attribution splits the segment
		// into batches whose first item may not identify the API on its own.
		provider := displayProvider(record.Provider, record.Metadata, raw)
		return conversations.ProjectHistorySegment(raw, record.Metadata, &userOrdinal, func(batch json.RawMessage) ([]T, error) {
			return convert(displayProvider(provider, record.Metadata, batch), batch)
		}, attribute)
	}
	var messages []T
	if history := record.CompactionHistory; history != nil {
		for _, segment := range history.Segments {
			archived, err := project(segment.RawMessages)
			if err != nil {
				return nil, err
			}
			messages = append(messages, archived...)
			messages = append(messages, marker(segment.Marker))
		}
	}
	visible, err := record.CompactionHistory.VisibleMessages(record.RawMessages)
	if err != nil {
		return nil, err
	}
	tail, err := project(visible)
	if err != nil {
		return nil, err
	}
	return append(messages, tail...), nil
}

func displayProvider(provider string, metadata map[string]any, raw json.RawMessage) string {
	if strings.EqualFold(provider, "openai") && openai.RecordUsesResponsesMode(metadata, raw) {
		return "openai-responses"
	}
	return strings.TrimSpace(strings.ToLower(provider))
}
