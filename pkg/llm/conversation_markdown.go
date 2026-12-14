package llm

import (
	"github.com/jingkaihe/kodelet/pkg/conversations"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
)

const (
	DefaultMaxToolResultCharacters = conversations.DefaultMaxToolResultCharacters
	DefaultMaxToolResultBytes      = conversations.DefaultMaxToolResultBytes
)

// ConversationMarkdownOptions controls markdown rendering for stored conversations.
type ConversationMarkdownOptions = conversations.MarkdownOptions

// RenderConversationRecordMarkdown renders archived and active display history.
func RenderConversationRecordMarkdown(record convtypes.ConversationRecord, opts ConversationMarkdownOptions) (string, error) {
	messages, err := ExtractConversationRecordEntries(record)
	if err != nil {
		return "", err
	}
	return conversations.RenderMarkdown(messages, record.ToolResults, opts), nil
}
