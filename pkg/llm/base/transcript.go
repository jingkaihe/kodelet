package base

import (
	"encoding/json"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

// StreamableMessage is a parsed provider item, before the host adds display
// identities, extension attribution and compaction markers.
// Use an unnamed shape so each provider retains its own public Go type.
type StreamableMessage = struct {
	Kind       string
	Role       string
	Content    string
	RawItem    json.RawMessage
	ToolName   string
	ToolCallID string
	Input      string
	ToolOutput string
}

// ToolResultMessage keeps the provider's original output alongside the richer
// structured result, falling back to the original when it can't be encoded.
func ToolResultMessage(callID, name, output string, results map[string]tooltypes.StructuredToolResult) StreamableMessage {
	message := StreamableMessage{
		Kind:       "tool-result",
		Role:       "assistant",
		ToolCallID: callID,
		ToolName:   name,
		Content:    output,
		ToolOutput: output,
	}
	if result, ok := results[callID]; ok {
		message.ToolName = result.ToolName
		if data, err := result.MarshalJSON(); err == nil {
			message.Content = string(data)
		}
	}
	return message
}

// ToConversationEntries converts parsed provider messages to display entries.
func ToConversationEntries[M ~StreamableMessage](messages []M) []conversations.StreamableMessage {
	entries := make([]conversations.StreamableMessage, len(messages))
	for i, item := range messages {
		message := StreamableMessage(item)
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
