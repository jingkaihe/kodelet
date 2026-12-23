package tui

import (
	"fmt"
	"strings"
)

func (m *model) toggleAllDetails() {
	shouldExpand := false
	for _, entry := range m.entries {
		if entry.kind != entryAssistant {
			continue
		}
		for _, block := range entry.blocks {
			if !isDetailBlock(block) {
				continue
			}
			if !block.expanded {
				shouldExpand = true
				break
			}
		}
		if shouldExpand {
			break
		}
	}
	if !shouldExpand {
		for key, widget := range m.extensionWidgets {
			if m.extensionUIKeyVisible(key) && len(widget.frame.Lines) > 1 && !m.expandedWidgets[key] {
				shouldExpand = true
				break
			}
		}
	}
	for i := len(m.entries) - 1; i >= 0; i-- {
		if m.entries[i].kind != entryAssistant {
			continue
		}
		for blockIdx := range m.entries[i].blocks {
			if isDetailBlock(m.entries[i].blocks[blockIdx]) {
				m.entries[i].blocks[blockIdx].expanded = shouldExpand
				m.entries[i].blocks[blockIdx].runExpanded = nil
				for toolIdx := range m.entries[i].blocks[blockIdx].tools {
					tool := &m.entries[i].blocks[blockIdx].tools[toolIdx]
					if !shouldExpand {
						tool.expanded, tool.expandedChanges = false, nil
					}
					if normalizedToolName(*tool) == "code_execute" {
						tool.expandedCode = map[string]bool{"": shouldExpand}
					}
				}
			}
		}
	}
	if m.expandedWidgets == nil {
		m.expandedWidgets = map[extensionUIKey]bool{}
	}
	for key, widget := range m.extensionWidgets {
		if !m.extensionUIKeyVisible(key) || len(widget.frame.Lines) <= 1 {
			continue
		}
		if shouldExpand {
			m.expandedWidgets[key] = true
		} else {
			delete(m.expandedWidgets, key)
		}
	}
	m.clampExtensionWidgetScrollOffsets()
}

func isDetailBlock(block assistantBlock) bool {
	return (block.kind == blockThoughts && len(block.thoughts) > 0) ||
		(block.kind == blockTools && len(block.tools) > 0) ||
		(block.kind == blockCompaction && block.compaction != nil && strings.TrimSpace(block.compaction.Summary) != "")
}

func (m *model) toggleDetailAt(screenY int) bool {
	viewportY := screenY
	if viewportY < 0 || viewportY >= m.viewport.Height() {
		return false
	}
	contentLine := m.viewport.YOffset() + viewportY
	for _, region := range m.detailRegions {
		if region.line != contentLine || region.entryIndex < 0 || region.entryIndex >= len(m.entries) || region.blockIndex < 0 || region.blockIndex >= len(m.entries[region.entryIndex].blocks) {
			continue
		}
		blocks := m.entries[region.entryIndex].blocks
		if region.kind == detailActivityRun {
			blocks[region.runIndex].setRunExpanded(!region.expanded)
			return true
		}
		opened := blocks[region.blockIndex].toggleDetail(region)
		if region.kind != detailCompaction {
			// Keep a step the user opened on screen when its run would fold.
			blocks[region.runIndex].setRunExpanded(region.runOpen || opened)
		}
		return true
	}
	return false
}

// toggleDetail flips the detail at region and reports whether it is now open.
func (block *assistantBlock) toggleDetail(region detailRegion) bool {
	if region.kind != detailTools || region.toolStart < 0 || region.toolStart >= len(block.tools) {
		block.expanded = !block.expanded
		return block.expanded
	}
	tool := &block.tools[region.toolStart]
	if normalizedToolName(*tool) == "code_execute" {
		if tool.expandedCode == nil {
			tool.expandedCode = map[string]bool{}
		}
		tool.expandedCode[region.codeKey] = !region.expanded
		return !region.expanded
	}
	if region.changeIndex >= 0 {
		if tool.expandedChanges == nil {
			tool.expandedChanges = map[int]bool{}
		}
		tool.expandedChanges[region.changeIndex] = !tool.expandedChanges[region.changeIndex]
		return tool.expandedChanges[region.changeIndex]
	}

	tools := block.tools[region.toolStart:min(region.toolEnd+1, len(block.tools))]
	shouldExpand := false
	for _, tool := range tools {
		shouldExpand = shouldExpand || !tool.expanded
	}
	for index := range tools {
		tools[index].expanded = shouldExpand
	}
	return shouldExpand
}

// runIsExpanded reports the fold state of the activity run starting at block.
// Without an explicit choice it follows the expand-all state.
func (block assistantBlock) runIsExpanded() bool {
	if block.runExpanded != nil {
		return *block.runExpanded
	}
	return block.expanded
}

func (block *assistantBlock) setRunExpanded(expanded bool) {
	block.runExpanded = &expanded
}

// transcriptDetail locates a thought, tool call or compaction in a transcript.
type transcriptDetail struct {
	key   string // Stable between the live and saved transcript.
	block *assistantBlock
	run   *assistantBlock // First block of the enclosing activity run.
	tool  *toolCall       // Nil unless the detail is a tool call.
}

// carryDetailState keeps what the user opened when saved history replaces the
// live transcript at the end of a turn.
func carryDetailState(history, current []chatEntry) {
	live := map[string]transcriptDetail{}
	for _, detail := range transcriptDetails(current) {
		live[detail.key] = detail
	}
	runs := map[*assistantBlock]bool{}
	for _, detail := range transcriptDetails(history) {
		previous, ok := live[detail.key]
		if !ok {
			continue
		}
		detail.block.expanded = detail.block.expanded || previous.block.expanded
		runs[detail.run] = runs[detail.run] || previous.run.runIsExpanded()
		if detail.tool != nil {
			detail.tool.expanded = previous.tool.expanded
			detail.tool.expandedChanges = previous.tool.expandedChanges
			detail.tool.expandedCode = previous.tool.expandedCode
		}
	}
	for run, expanded := range runs {
		run.setRunExpanded(expanded)
	}
}

// transcriptDetails keys calls by ID and thoughts by their text, because saved
// messages can split a live block in several.
func transcriptDetails(entries []chatEntry) []transcriptDetail {
	var details []transcriptDetail
	thoughts := map[string]int{}
	for _, entry := range entries {
		blocks := entry.blocks
		for start := 0; start < len(blocks); start++ {
			run := &blocks[start]
			switch run.kind {
			case blockCompaction:
				if run.compaction != nil {
					details = append(details, transcriptDetail{
						key: "compaction:" + run.compaction.ID, block: run, run: run,
					})
				}
				continue
			case blockThoughts, blockTools:
			default:
				continue
			}
			end := activityRunEnd(blocks, start)
			for index := start; index < end; index++ {
				block := &blocks[index]
				for _, thought := range block.thoughts {
					// Empty thoughts are not saved; repeated ones differ by order.
					if text := strings.TrimSpace(thought.text); text != "" {
						thoughts[text]++
						details = append(details, transcriptDetail{
							key: fmt.Sprintf("thought:%d:%s", thoughts[text], text), block: block, run: run,
						})
					}
				}
				for toolIndex := range block.tools {
					if tool := &block.tools[toolIndex]; tool.id != "" {
						details = append(details, transcriptDetail{
							key: "tool:" + tool.id, block: block, run: run, tool: tool,
						})
					}
				}
			}
			start = end - 1
		}
	}
	return details
}

func hasActiveThought(block assistantBlock) bool {
	return len(block.thoughts) > 0 && !block.thoughts[len(block.thoughts)-1].done
}

func joinThoughts(thoughts []thoughtBlock) string {
	parts := make([]string, 0, len(thoughts))
	for _, thought := range thoughts {
		if trimmed := strings.TrimSpace(thought.text); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, "\n\n")
}

func joinTools(tools []toolCall) string {
	parts := make([]string, 0, len(tools))
	for _, tool := range tools {
		status := "running"
		if tool.done {
			status = "done"
			if tool.failed {
				status = "failed"
			}
		}
		title := tool.name
		if title == "" {
			title = "tool"
		}
		part := fmt.Sprintf("%s - %s", title, status)
		if strings.TrimSpace(tool.input) != "" {
			part += "\ninput: " + compactJSON(tool.input)
		}
		if strings.TrimSpace(tool.result) != "" {
			part += "\nresult: " + strings.TrimSpace(tool.result)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "\n\n")
}
