package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
)

func loadConversationHistoryFromSource(ctx context.Context, conversationKey, conversationID string, source chat.ConversationSource) tea.Cmd {
	return func() tea.Msg {
		result := initialHistoryMsg{
			conversationKey: strings.TrimSpace(conversationKey),
			conversationID:  strings.TrimSpace(conversationID),
		}
		if strings.TrimSpace(conversationID) == "" {
			return result
		}
		if source == nil {
			result.err = errors.New("conversation history is unavailable")
			return result
		}
		history, err := source.LoadConversation(ctx, conversationID)
		if err != nil {
			result.err = errors.Wrap(err, "failed to load conversation")
			return result
		}
		result.loaded = true
		result.parentConversationID = strings.TrimSpace(history.ParentConversationID)
		result.entries = entriesFromHistory(history.Messages)
		result.usage = history.Usage
		result.cwd = strings.TrimSpace(history.CWD)
		result.title = strings.TrimSpace(history.Title)
		result.updatedAt = history.UpdatedAt
		result.profile = strings.TrimSpace(history.Profile)
		result.model = strings.TrimSpace(history.Model)
		result.reasoningEffort = strings.TrimSpace(history.ReasoningEffort)
		result.reasoningEffortOptions = append([]string(nil), history.ReasoningEffortOptions...)
		return result
	}
}

func refreshConversationHistoryFromSource(
	ctx context.Context,
	conversationKey, conversationID string,
	runID, turn int,
	captionSeq uint64,
	source chat.ConversationSource,
) tea.Cmd {
	return refreshConversationHistoryFromSourceAttempt(
		ctx,
		conversationKey,
		conversationID,
		runID,
		turn,
		0,
		captionSeq,
		source,
	)
}

func refreshConversationHistoryFromSourceAttempt(
	ctx context.Context,
	conversationKey, conversationID string,
	runID, turn, attempt int,
	captionSeq uint64,
	source chat.ConversationSource,
) tea.Cmd {
	if source == nil {
		return nil
	}
	return func() tea.Msg {
		attemptCtx, cancel := context.WithTimeout(ctx, conversationHistoryRefreshTimeout)
		defer cancel()
		load := loadConversationHistoryFromSource(attemptCtx, conversationKey, conversationID, source)
		history, _ := load().(initialHistoryMsg)
		return conversationHistoryRefreshMsg{
			runID:      runID,
			turn:       turn,
			attempt:    attempt,
			captionSeq: captionSeq,
			history:    history,
		}
	}
}

func (state *conversationState) applyHistoryMetadata(history initialHistoryMsg) {
	if parentID := strings.TrimSpace(history.parentConversationID); parentID != "" {
		state.parentConversationID = parentID
	}
	if title := strings.TrimSpace(history.title); title != "" {
		state.title = title
	}
	if !history.updatedAt.IsZero() {
		state.updatedAt = history.updatedAt
	}
	if cwd := strings.TrimSpace(history.cwd); cwd != "" {
		state.cwd = cwd
	}
}

func entriesFromHistory(messages []conversations.StreamableMessage) []chatEntry {
	entries := make([]chatEntry, 0)
	toolIndex := map[string][2]int{}

	ensureAssistant := func(anchor *int) int {
		if len(entries) == 0 || entries[len(entries)-1].kind != entryAssistant ||
			entries[len(entries)-1].realtimeID != "" ||
			(len(entries[len(entries)-1].blocks) > 0 &&
				(entries[len(entries)-1].blocks[0].kind == blockCompaction || entries[len(entries)-1].blocks[0].kind == blockResourcesReloaded)) {
			entries = append(entries, chatEntry{kind: entryAssistant})
		}
		index := len(entries) - 1
		entries[index].codingSpan = extendCodingSpan(entries[index].codingSpan, anchor)
		return index
	}

	for _, msg := range messages {
		if msg.ID != "" && msg.Kind == "text" {
			entry := audioTranscriptEntry(chat.RealtimeEvent{
				ID: msg.ID, Role: msg.Role, Text: msg.Content, Anchor: msg.Anchor,
			})
			entries = append(entries, entry)
			continue
		}
		switch msg.Kind {
		case "resources-reloaded", "resource-reload-refused":
			if msg.ResourceReloadID != "" && !hasResourceReloadMarker(entries, msg.ResourceReloadID) {
				entry := resourceReloadEntry(
					msg.ResourceReloadID, msg.Content, msg.Kind == "resource-reload-refused",
				)
				entry.codingSpan = extendCodingSpan(nil, msg.Anchor)
				entries = append(entries, entry)
			}
		case "context-compacted":
			if msg.Compaction != nil && !hasCompactionMarker(entries, msg.Compaction.ID) {
				entries = append(entries, compactionEntry(*msg.Compaction))
			}
		case "text":
			switch msg.Role {
			case "user":
				entries = append(entries, chatEntry{
					extensionID: msg.ExtensionID,
					kind:        entryUser,
					content:     strings.TrimSpace(msg.Content),
					codingSpan:  extendCodingSpan(nil, msg.Anchor),
				})
			case "assistant":
				text := strings.TrimSpace(msg.Content)
				if text == "" {
					continue
				}
				idx := ensureAssistant(msg.Anchor)
				// History contains complete text blocks, not streaming deltas.
				entries[idx].blocks = append(entries[idx].blocks, assistantBlock{kind: blockText, text: text})
				if entries[idx].content != "" {
					entries[idx].content += "\n\n"
				}
				entries[idx].content += text
			}
		case "thinking":
			idx := ensureAssistant(msg.Anchor)
			blockIdx := appendThoughtBlock(&entries[idx])
			entries[idx].blocks[blockIdx].thoughts = append(entries[idx].blocks[blockIdx].thoughts, thoughtBlock{text: msg.Content, done: true})
		case "tool-use":
			idx := ensureAssistant(msg.Anchor)
			blockIdx := appendToolBlock(&entries[idx])
			toolIndex[msg.ToolCallID] = [2]int{idx, len(entries[idx].blocks[blockIdx].tools)}
			entries[idx].blocks[blockIdx].tools = append(entries[idx].blocks[blockIdx].tools, toolCall{id: msg.ToolCallID, name: msg.ToolName, input: msg.Input})
		case "tool-result":
			structuredResult, hasStructuredResult := parseStructuredToolResult(msg.Content)
			resultText := msg.Content
			failed := false
			if hasStructuredResult {
				resultText = structuredToolResultText(structuredResult)
				failed = !structuredResult.Success
				if msg.ToolName == "" {
					msg.ToolName = structuredResult.ToolName
				}
			}
			if location, ok := toolIndex[msg.ToolCallID]; ok && location[0] < len(entries) {
				blockIdx, toolIdx := findToolLocation(entries[location[0]], msg.ToolCallID)
				if blockIdx >= 0 && toolIdx >= 0 {
					tool := &entries[location[0]].blocks[blockIdx].tools[toolIdx]
					tool.result = resultText
					tool.done = true
					tool.failed = failed
					if hasStructuredResult {
						tool.structured = structuredResult
						if tool.name == "" {
							tool.name = structuredResult.ToolName
						}
					}
				}
			} else {
				idx := ensureAssistant(msg.Anchor)
				blockIdx := appendToolBlock(&entries[idx])
				entries[idx].blocks[blockIdx].tools = append(entries[idx].blocks[blockIdx].tools, toolCall{id: msg.ToolCallID, name: msg.ToolName, result: resultText, done: true, failed: failed, structured: structuredResult})
			}
		}
	}

	for i := range entries {
		entries[i].content = strings.TrimSpace(entries[i].content)
		trimEntryBlocks(&entries[i])
	}
	return entries
}

// resourceReloadEntry renders a host reload outcome marker. Text is optional
// for markers recorded before outcomes carried their own label.
func resourceReloadEntry(id, text string, refused bool) chatEntry {
	return chatEntry{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind:                  blockResourcesReloaded,
			text:                  strings.TrimSpace(text),
			resourceReloadID:      id,
			resourceReloadRefused: refused,
		}},
	}
}

func hasResourceReloadMarker(entries []chatEntry, id string) bool {
	for _, entry := range entries {
		for _, block := range entry.blocks {
			if block.kind == blockResourcesReloaded && block.resourceReloadID == id {
				return true
			}
		}
	}
	return false
}

func compactionEntry(marker llmtypes.CompactionMarker) chatEntry {
	return chatEntry{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind:       blockCompaction,
			compaction: &marker,
		}},
	}
}

func hasCompactionMarker(entries []chatEntry, id string) bool {
	if id == "" {
		return false
	}
	for _, entry := range entries {
		for _, block := range entry.blocks {
			if block.kind == blockCompaction && block.compaction != nil && block.compaction.ID == id {
				return true
			}
		}
	}
	return false
}

func appendTextBlock(entry *chatEntry, text string) {
	if text == "" {
		return
	}
	if len(entry.blocks) > 0 && entry.blocks[len(entry.blocks)-1].kind == blockText {
		last := len(entry.blocks) - 1
		entry.blocks[last].text += text
		entry.content += text
		return
	}
	entry.blocks = append(entry.blocks, assistantBlock{kind: blockText, text: text})
	entry.content += text
}

func appendThoughtBlock(entry *chatEntry) int {
	if len(entry.blocks) > 0 && entry.blocks[len(entry.blocks)-1].kind == blockThoughts {
		return len(entry.blocks) - 1
	}
	entry.blocks = append(entry.blocks, assistantBlock{kind: blockThoughts})
	return len(entry.blocks) - 1
}

func appendToolBlock(entry *chatEntry) int {
	if len(entry.blocks) > 0 && entry.blocks[len(entry.blocks)-1].kind == blockTools {
		return len(entry.blocks) - 1
	}
	entry.blocks = append(entry.blocks, assistantBlock{kind: blockTools})
	return len(entry.blocks) - 1
}

func findToolLocation(entry chatEntry, toolCallID string) (int, int) {
	for blockIdx, block := range entry.blocks {
		if block.kind != blockTools {
			continue
		}
		for toolIdx, tool := range block.tools {
			if tool.id == toolCallID {
				return blockIdx, toolIdx
			}
		}
	}
	return -1, -1
}

func trimEntryBlocks(entry *chatEntry) {
	for i := range entry.blocks {
		entry.blocks[i].text = strings.TrimSpace(entry.blocks[i].text)
	}
}
