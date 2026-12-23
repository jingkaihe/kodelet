package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	chat "github.com/jingkaihe/kodelet/pkg/chat"
)

func (state *conversationState) applyChatEvent(event chat.ChatEvent) {
	if event.ConversationID != "" {
		state.conversationID = event.ConversationID
	}
	if cwd := strings.TrimSpace(event.CWD); cwd != "" {
		state.cwd = cwd
		state.requestedCWD = cwd
	}
	if strings.TrimSpace(event.ConversationName) != "" {
		state.title = strings.TrimSpace(event.ConversationName)
	}

	switch event.Kind {
	case "conversation":
		return
	case "resources-reloaded", "resource-reload-refused":
		if event.ResourceReloadID == "" || hasResourceReloadMarker(state.entries, event.ResourceReloadID) {
			return
		}
		text, _ := event.Content.(string)
		state.entries = append(state.entries, resourceReloadEntry(event.ResourceReloadID, text, event.Kind == "resource-reload-refused"))
		state.clearActiveAssistantEntry()
	case "context-compacted":
		if event.Compaction == nil || hasCompactionMarker(state.entries, event.Compaction.ID) {
			return
		}
		entry := compactionEntry(*event.Compaction)
		if event.BeforeCurrentUser {
			for index := len(state.entries) - 1; index >= 0; index-- {
				if state.entries[index].kind != entryUser || state.entries[index].realtimeID != "" {
					continue
				}
				state.entries = slices.Insert(state.entries, index, entry)
				if state.hasActiveAssistantEntry && state.activeAssistantEntry >= index {
					state.activeAssistantEntry++
				}
				return
			}
		}
		state.entries = append(state.entries, entry)
		state.clearActiveAssistantEntry()
	case "user-message-display":
		if event.DelegatedUser {
			return
		}
		content := userMessageContentText(event.Content)
		if content == "" {
			return
		}
		state.replaceLastUserEntry(content)
		return
	case "user-message":
		if event.DelegatedUser {
			// The spoken user entry is projected separately, just as in the Web UI.
			state.clearActiveAssistantEntry()
			state.ensureAssistantEntry()
			return
		}
		content := userMessageContentText(event.Content)
		if content == "" {
			return
		}
		state.clearActiveAssistantEntry()
		if event.ExtensionID == "" {
			state.removeQueuedSteering(content)
			if state.hasLastUserEntry(content) {
				return
			}
		}
		state.entries = append(state.entries, chatEntry{kind: entryUser, content: content, extensionID: event.ExtensionID})
		return
	case "text", "text-delta":
		idx := state.ensureAssistantEntry()
		text := event.Delta
		if text == "" {
			text, _ = event.Content.(string)
		}
		appendTextBlock(&state.entries[idx], text)
	case "thinking-start":
		idx := state.ensureAssistantEntry()
		blockIdx := appendThoughtBlock(&state.entries[idx])
		state.entries[idx].blocks[blockIdx].thoughts = append(state.entries[idx].blocks[blockIdx].thoughts, thoughtBlock{})
	case "thinking", "thinking-delta":
		idx := state.ensureAssistantEntry()
		text := event.Delta
		if text == "" {
			text, _ = event.Content.(string)
		}
		blockIdx := appendThoughtBlock(&state.entries[idx])
		if len(state.entries[idx].blocks[blockIdx].thoughts) == 0 {
			state.entries[idx].blocks[blockIdx].thoughts = append(state.entries[idx].blocks[blockIdx].thoughts, thoughtBlock{})
		}
		last := len(state.entries[idx].blocks[blockIdx].thoughts) - 1
		state.entries[idx].blocks[blockIdx].thoughts[last].text += text
	case "thinking-end":
		idx := state.ensureAssistantEntry()
		for blockIdx := len(state.entries[idx].blocks) - 1; blockIdx >= 0; blockIdx-- {
			block := &state.entries[idx].blocks[blockIdx]
			if block.kind != blockThoughts || len(block.thoughts) == 0 {
				continue
			}
			block.thoughts[len(block.thoughts)-1].done = true
			break
		}
	case "tool-use":
		idx := state.ensureAssistantEntry()
		blockIdx := appendToolBlock(&state.entries[idx])
		state.entries[idx].blocks[blockIdx].tools = append(state.entries[idx].blocks[blockIdx].tools, toolCall{
			id:        event.ToolCallID,
			name:      event.ToolName,
			input:     event.Input,
			startedAt: time.Now(),
		})
	case "tool-update", "tool-result":
		complete := event.Kind == "tool-result"
		idx := state.ensureAssistantEntry()
		resultText := structuredToolResultText(event.ToolResult)
		if blockIdx, toolIdx := findToolLocation(state.entries[idx], event.ToolCallID); blockIdx >= 0 && toolIdx >= 0 {
			tool := &state.entries[idx].blocks[blockIdx].tools[toolIdx]
			tool.result = resultText
			tool.done = complete
			if event.ToolResult != nil {
				tool.failed = complete && !event.ToolResult.Success
				tool.structured = event.ToolResult
				if tool.name == "" {
					tool.name = event.ToolResult.ToolName
				}
			}
			return
		}
		for blockIdx := len(state.entries[idx].blocks) - 1; blockIdx >= 0; blockIdx-- {
			if state.entries[idx].blocks[blockIdx].kind != blockTools {
				continue
			}
			for toolIdx := range state.entries[idx].blocks[blockIdx].tools {
				if state.entries[idx].blocks[blockIdx].tools[toolIdx].id == event.ToolCallID {
					tool := &state.entries[idx].blocks[blockIdx].tools[toolIdx]
					tool.result = resultText
					tool.done = complete
					if event.ToolResult != nil {
						tool.failed = complete && !event.ToolResult.Success
						tool.structured = event.ToolResult
						if tool.name == "" {
							tool.name = event.ToolResult.ToolName
						}
					}
					return
				}
			}
		}
		failed := false
		if complete && event.ToolResult != nil {
			failed = !event.ToolResult.Success
		}
		toolName := event.ToolName
		if event.ToolResult != nil && strings.TrimSpace(toolName) == "" {
			toolName = event.ToolResult.ToolName
		}
		blockIdx := appendToolBlock(&state.entries[idx])
		state.entries[idx].blocks[blockIdx].tools = append(state.entries[idx].blocks[blockIdx].tools, toolCall{
			id:         event.ToolCallID,
			name:       toolName,
			result:     resultText,
			startedAt:  time.Now(),
			done:       complete,
			failed:     failed,
			structured: event.ToolResult,
		})
	case "usage":
		if event.Usage != nil {
			state.usage = *event.Usage
		}
	case "error":
		idx := state.ensureAssistantEntry()
		appendTextBlock(&state.entries[idx], event.Error)
	}
}

func (state *conversationState) replaceLastUserEntry(content string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	for index := len(state.entries) - 1; index >= 0; index-- {
		if state.entries[index].kind == entryInfo || state.entries[index].realtimeID != "" {
			continue
		}
		if state.entries[index].kind == entryUser && state.entries[index].extensionID == "" {
			state.entries[index].content = content
			return
		}
		break
	}
	state.entries = append(state.entries, chatEntry{kind: entryUser, content: content})
}

func (state *conversationState) ensureAssistantEntry() int {
	if state.hasActiveAssistantEntry &&
		state.activeAssistantEntry >= 0 &&
		state.activeAssistantEntry < len(state.entries) &&
		state.entries[state.activeAssistantEntry].kind == entryAssistant {
		return state.activeAssistantEntry
	}

	state.entries = append(state.entries, chatEntry{kind: entryAssistant})
	state.activeAssistantEntry = len(state.entries) - 1
	state.hasActiveAssistantEntry = true
	return state.activeAssistantEntry
}

// resumeAssistantEntry lets live events continue a reply that loaded history
// ends in the middle of. Otherwise joining a running turn would split its steps
// into two entries, and so into two folds. A reply ending in text is complete.
func (state *conversationState) resumeAssistantEntry() {
	state.clearActiveAssistantEntry()
	for index := len(state.entries) - 1; index >= 0; index-- {
		entry := state.entries[index]
		if entry.realtimeID != "" {
			continue
		}
		if entry.kind == entryAssistant && len(entry.blocks) > 0 {
			last := entry.blocks[len(entry.blocks)-1].kind
			state.activeAssistantEntry = index
			state.hasActiveAssistantEntry = last == blockThoughts || last == blockTools
		}
		return
	}
}

func (state *conversationState) clearActiveAssistantEntry() {
	state.hasActiveAssistantEntry = false
}

func userMessageContentText(content any) string {
	switch content := content.(type) {
	case string:
		return strings.TrimSpace(content)
	case []chat.ChatContentBlock:
		return strings.TrimSpace(textFromWebContentBlocks(content))
	case []any:
		return strings.TrimSpace(textFromAnyContentBlocks(content))
	default:
		return ""
	}
}

func textFromWebContentBlocks(blocks []chat.ChatContentBlock) string {
	parts := make([]string, 0, len(blocks))
	imageCount := 0
	for _, block := range blocks {
		switch block.Type {
		case "text":
			if text := strings.TrimSpace(block.Text); text != "" {
				parts = append(parts, text)
			}
		case "image":
			imageCount++
		}
	}
	if imageCount > 0 {
		parts = append(parts, fmt.Sprintf("[%d image%s]", imageCount, pluralSuffix(imageCount)))
	}
	return strings.Join(parts, "\n")
}

func textFromAnyContentBlocks(blocks []any) string {
	parts := make([]string, 0, len(blocks))
	imageCount := 0
	for _, rawBlock := range blocks {
		block, ok := rawBlock.(map[string]any)
		if !ok {
			continue
		}
		typeValue, _ := block["type"].(string)
		switch typeValue {
		case "text":
			if text, _ := block["text"].(string); strings.TrimSpace(text) != "" {
				parts = append(parts, strings.TrimSpace(text))
			}
		case "image":
			imageCount++
		}
	}
	if imageCount > 0 {
		parts = append(parts, fmt.Sprintf("[%d image%s]", imageCount, pluralSuffix(imageCount)))
	}
	return strings.Join(parts, "\n")
}

func pluralSuffix(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

func (state *conversationState) hasLastUserEntry(content string) bool {
	content = strings.TrimSpace(content)
	if content == "" || len(state.entries) == 0 {
		return false
	}
	for i := len(state.entries) - 1; i >= 0; i-- {
		if state.entries[i].kind == entryInfo || state.entries[i].realtimeID != "" {
			continue
		}
		return state.entries[i].kind == entryUser && state.entries[i].extensionID == "" && strings.TrimSpace(state.entries[i].content) == content
	}
	return false
}

func (state *conversationState) removeQueuedSteering(content string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	for i, queued := range state.queuedSteering {
		if strings.TrimSpace(queued) != content {
			continue
		}
		state.queuedSteering = append(state.queuedSteering[:i], state.queuedSteering[i+1:]...)
		return
	}
}
