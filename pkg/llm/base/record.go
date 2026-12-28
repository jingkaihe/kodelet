package base

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

// RecordMetadata preserves an explicit rename made outside the thread. A fork
// uses the name too, but must not write it back to its parent.
func (t *Thread) RecordMetadata(ctx context.Context, metadata map[string]any, updateThread bool) map[string]any {
	metadata = conversations.PreserveStoredConversationName(ctx, t.Store, t.ConversationID, metadata)
	if name := conversations.ExplicitConversationName(metadata); updateThread && name != "" {
		t.SetMetadataValue(conversations.ConversationNameMetadataKey, name)
	}
	return metadata
}

// NameRecord parses history only for conversations without an existing name.
func NameRecord[M ~StreamableMessage](
	t *Thread,
	record *convtypes.ConversationRecord,
	updateThread bool,
	parse func(json.RawMessage, map[string]tooltypes.StructuredToolResult) ([]M, error),
) error {
	fallback, err := FallbackConversationName(record.Metadata, func() ([]conversations.StreamableMessage, error) {
		messages, err := parse(record.RawMessages, record.ToolResults)
		return ToConversationEntries(messages), err
	})
	if err != nil {
		return err
	}
	record.Metadata, record.Summary = conversations.EnsureConversationName(record.Metadata, fallback)
	if name := conversations.AutomaticConversationName(record.Metadata); updateThread && name != "" {
		t.SetMetadataValue(conversations.ConversationAutoNameMetadataKey, name)
	}
	return nil
}

// FinalizeRecord attaches the effective config to an isolated provider snapshot.
func (t *Thread) FinalizeRecord(record convtypes.ConversationRecord, config llmtypes.Config) (convtypes.ConversationRecord, error) {
	record.RawMessages = withoutSessionPrompt(record.RawMessages, record.Metadata)
	if profile := strings.TrimSpace(config.Profile); profile != "" {
		record.Metadata["profile"] = profile
	}
	record.Metadata["model"] = config.Model
	if strings.TrimSpace(config.Provider) == "" {
		config.Provider = record.Provider
	}
	metadata, err := conversations.AddConfigSnapshot(record.Metadata, config)
	if err != nil {
		return convtypes.ConversationRecord{}, errors.Wrap(err, "failed to persist conversation config snapshot")
	}
	record.ID = t.ConversationID
	record.CWD = config.WorkingDirectory
	record.Metadata = metadata
	record.CreatedAt = time.Now()
	record.UpdatedAt = time.Now()
	return record, nil
}

// Chat Completions keeps the rendered prompt in its first system message.
// Strip only our exact suffix from the snapshot, not the live provider input,
// user messages or the item itself (compaction offsets count this item).
func withoutSessionPrompt(raw json.RawMessage, metadata map[string]any) json.RawMessage {
	session, err := convtypes.SessionFromMetadata(metadata)
	if err != nil || session == nil || session.Instructions == "" {
		return raw
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if start, err := decoder.Token(); err != nil || start != json.Delim('[') || !decoder.More() {
		return raw
	}
	var first map[string]json.RawMessage
	if decoder.Decode(&first) != nil || string(first["role"]) != `"system"` {
		return raw
	}
	var prompt string
	if json.Unmarshal(first["content"], &prompt) != nil {
		return raw
	}
	base, ok := strings.CutSuffix(prompt, session.ApplyToPrompt(""))
	if !ok {
		return raw
	}
	first["content"], _ = json.Marshal(base)
	head, _ := json.Marshal(first)
	result := append(make(json.RawMessage, 0, len(raw)), '[')
	result = append(result, head...)
	return append(result, raw[decoder.InputOffset():]...)
}
