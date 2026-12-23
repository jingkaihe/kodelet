package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/jingkaihe/kodelet/pkg/diffview"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

// An activity run is the thoughts and tool calls between two agent messages.
// Once it has more than one finished step, those steps fold behind a summary.

const activityRunIndent = 2

// activityStep is one row of a run: a thought group, or a tool group followed
// by its nested rows.
type activityStep struct {
	blockIndex int
	groups     []toolRenderGroup // Empty for thoughts.
	// visible steps stay on screen while the run is folded: live progress and
	// images generated for the user.
	visible bool
}

// activityRunEnd returns the index after the run starting at start. Blank text
// is never rendered, so it does not split a run.
func activityRunEnd(blocks []assistantBlock, start int) int {
	end := start
	for end < len(blocks) {
		block := blocks[end]
		if block.kind != blockThoughts && block.kind != blockTools &&
			(block.kind != blockText || strings.TrimSpace(block.text) != "") {
			break
		}
		end++
	}
	return end
}

func (m *model) activitySteps(blocks []assistantBlock, start, end int) []activityStep {
	var steps []activityStep
	for blockIndex := start; blockIndex < end; blockIndex++ {
		block := blocks[blockIndex]
		switch block.kind {
		case blockThoughts:
			if len(block.thoughts) > 0 {
				steps = append(steps, activityStep{blockIndex: blockIndex, visible: hasActiveThought(block)})
			}
		case blockTools:
			for _, group := range m.toolRenderGroups(block) {
				if group.indent > 0 {
					last := &steps[len(steps)-1]
					last.groups = append(last.groups, group)
					continue
				}
				steps = append(steps, activityStep{
					blockIndex: blockIndex,
					groups:     []toolRenderGroup{group},
					visible:    group.active || len(group.headerImages) > 0,
				})
			}
		}
	}
	return steps
}

func (m *model) renderActivityRun(
	b *strings.Builder,
	line *int,
	regions *[]detailRegion,
	renderedBlock *bool,
	entryIndex, start, end int,
) {
	blocks := m.entries[entryIndex].blocks
	clocks := m.transcriptElapsedClocks
	steps := m.activitySteps(blocks, start, end)
	finished := 0
	for _, step := range steps {
		if !step.visible {
			finished++
		}
	}
	foldable := finished > 1
	open := !foldable || blocks[start].runIsExpanded()
	indent := 0
	if foldable {
		m.renderAssistantBlockSeparator(b, line, renderedBlock)
		header := m.renderToolGroupHeader(activityRunSummary(blocks, steps, open))
		b.WriteString(header)
		b.WriteString("\n")
		*regions = append(*regions, detailRegion{
			entryIndex: entryIndex, blockIndex: start, runIndex: start,
			kind: detailActivityRun, line: *line, expanded: open,
		})
		*line += lineCount(header)
	}
	if foldable && open {
		// Lay the steps out again at the width left by their indentation.
		indent = activityRunIndent
		nested := *m
		nested.width = max(1, m.width-indent)
		nested.viewport.SetWidth(max(1, m.viewport.Width()-indent))
		nested.transcriptElapsedClocks = clocks
		steps = nested.activitySteps(blocks, start, end)
		m.transcriptElapsedClocks = nested.transcriptElapsedClocks
	}
	for _, step := range steps {
		if !open && !step.visible {
			continue
		}
		region := detailRegion{
			entryIndex: entryIndex, blockIndex: step.blockIndex,
			runIndex: start, runOpen: foldable && open,
		}
		if len(step.groups) == 0 {
			m.renderAssistantBlockSeparator(b, line, renderedBlock)
			m.renderThoughtStep(b, line, regions, region, blocks[step.blockIndex], indent)
			continue
		}
		for _, group := range step.groups {
			m.renderAssistantBlockSeparator(b, line, renderedBlock)
			group.indent += indent
			m.renderToolGroup(b, line, regions, region, group)
		}
	}
}

func (m *model) renderThoughtStep(
	b *strings.Builder,
	line *int,
	regions *[]detailRegion,
	region detailRegion,
	block assistantBlock,
	indent int,
) {
	prefix := strings.Repeat(" ", indent)
	b.WriteString(prefix + m.renderThoughtHeader(block))
	b.WriteString("\n")
	region.kind, region.line, region.expanded = detailThoughts, *line, block.expanded
	*regions = append(*regions, region)
	*line++
	if !block.expanded && !hasActiveThought(block) {
		return
	}
	body := indentText(m.renderMarkdown(joinThoughts(block.thoughts), m.transcriptTextWidth()-2-indent, markdownThought))
	if strings.TrimSpace(body) == "" {
		return
	}
	body = prefix + strings.ReplaceAll(body, "\n", "\n"+prefix)
	b.WriteString("\n")
	*line++
	rendered := renderPersistentStyle(thoughtBodyStyle, body)
	b.WriteString(rendered)
	b.WriteString("\n")
	*line += lineCount(rendered)
}

func (m *model) renderToolGroup(
	b *strings.Builder,
	line *int,
	regions *[]detailRegion,
	region detailRegion,
	group toolRenderGroup,
) {
	indent := strings.Repeat(" ", group.indent)
	header := m.renderToolGroupHeader(group)
	header = indent + strings.ReplaceAll(header, "\n", "\n"+indent)
	b.WriteString(header)
	b.WriteString("\n")
	if !group.plainHeader || !group.codeParent {
		region.kind, region.line = detailTools, *line
		region.toolStart, region.toolEnd = group.toolStart, group.toolEnd
		region.changeIndex, region.codeKey = group.changeIndex, group.codeKey
		region.expanded = group.expanded
		*regions = append(*regions, region)
	}
	*line += lineCount(header)
	m.renderTranscriptImages(b, line, group.headerImages, indent)
	if !group.expanded && (!group.active || group.clock || group.codeParent || group.codeKey != "") {
		return
	}
	if len(group.bodyLines) > 0 {
		indentedLines := make([]diffview.RenderedLine, 0, len(group.bodyLines))
		for _, bodyLine := range group.bodyLines {
			bodyLine.Text = indent + "  " + bodyLine.Text
			indentedLines = append(indentedLines, bodyLine)
		}
		rendered := renderDiffRenderedLines(indentedLines)
		b.WriteString(rendered)
		b.WriteString("\n")
		*line += lineCount(rendered)
		return
	}
	body := group.body
	if group.markdownBody {
		body = m.renderMarkdown(body, m.transcriptTextWidth()-2-len(indent), markdownAssistant)
	}
	if group.wrapBody {
		body = wrapPreservingWhitespace(body, m.transcriptTextWidth()-2-len(indent))
	}
	body = indentText(body)
	body = indent + strings.ReplaceAll(body, "\n", "\n"+indent)
	if strings.TrimSpace(body) != "" {
		rendered := renderPersistentStyle(toolBodyStyle, body)
		b.WriteString(rendered)
		b.WriteString("\n")
		*line += lineCount(rendered)
	}
	m.renderTranscriptImages(b, line, group.bodyImages, indent)
}

// activityCounts describes what a run did. Code mode is counted by the calls
// its scripts made, so the summary reads the same with or without it.
type activityCounts struct {
	files                               map[string]bool
	added, removed                      int
	commands, scripts, others, thoughts int
	outcomes                            renderers.CodeOutcomeCounts
}

func activityRunSummary(blocks []assistantBlock, steps []activityStep, open bool) toolRenderGroup {
	counts := activityCounts{files: map[string]bool{}}
	previousBlock, previousTool := -1, -1
	for _, step := range steps {
		block := blocks[step.blockIndex]
		if step.visible {
			continue
		}
		if len(step.groups) == 0 {
			counts.thoughts += len(block.thoughts)
			continue
		}
		group := step.groups[0]
		if step.blockIndex == previousBlock && group.toolStart == previousTool {
			continue // Another file from the same patch.
		}
		previousBlock, previousTool = step.blockIndex, group.toolStart
		for _, tool := range block.tools[group.toolStart : group.toolEnd+1] {
			counts.addTool(tool)
		}
	}
	summary := toolRenderGroup{
		changeIndex: -1, codeParent: true, expanded: open,
		label: counts.label(), hasUnknown: counts.outcomes.Unknown > 0,
	}
	summary.statusParts = append(counts.editStatusParts(), outcomeStatusParts(counts.outcomes)...)
	return summary
}

func (counts *activityCounts) addTool(tool toolCall) {
	var meta tooltypes.CodeExecutionMetadata
	if tool.structured != nil {
		tooltypes.ExtractMetadata(tool.structured.Metadata, &meta)
	}
	childUnsuccessful := counts.outcomes.Add(meta.Calls)
	for _, call := range meta.Calls {
		counts.addAction(codeCallTool(call), call.Outcome())
	}
	outcome := toolOutcome(tool)
	// A script that failed because of its child is one failure, not two.
	if outcomeLabels[outcome] != "" || !childUnsuccessful {
		status := "completed"
		if tool.failed {
			status = "failed"
		}
		counts.outcomes.Add([]tooltypes.CodeExecutionCall{{Status: status, Result: tool.structured}})
	}
	if len(meta.Calls) == 0 {
		counts.addAction(tool, outcome)
	}
}

func (counts *activityCounts) addAction(tool toolCall, outcome tooltypes.ToolOutcome) {
	if outcomeLabels[outcome] != "" {
		return // Blocked, cancelled and unknown calls are only counted by outcome.
	}
	switch {
	case isBashTool(tool):
		counts.commands++
	case isApplyPatchTool(tool), isFileChangeTool(tool):
		if tool.failed {
			return
		}
		summary := fileChangeSummary(tool)
		if isApplyPatchTool(tool) {
			summary = applyPatchSummary(tool)
		}
		for _, file := range summary.Files {
			counts.files[file.Path] = true
		}
		if len(summary.Files) == 0 {
			counts.files[stringField(toolInputFields(tool.input), "file_path")] = true
		}
		counts.added += summary.Added
		counts.removed += summary.Removed
	case normalizedToolName(tool) == "code_execute":
		counts.scripts++
	default:
		counts.others++
	}
}

// describesCalls reports whether the label says more about a script than how
// many tools it called.
func (counts activityCounts) describesCalls() bool {
	return len(counts.files)+counts.commands > 0
}

func (counts activityCounts) editStatusParts() []string {
	if counts.added+counts.removed == 0 {
		return nil
	}
	return []string{
		renderPersistentStyle(diffAddedStyle, fmt.Sprintf("+%d", counts.added)) +
			renderPersistentStyle(mutedStyle, " ") +
			renderPersistentStyle(diffRemovedStyle, fmt.Sprintf("-%d", counts.removed)),
	}
}

func (counts activityCounts) label() string {
	var parts []string
	add := func(count int, verb, singular, plural string) {
		if count > 0 {
			parts = append(parts, fmt.Sprintf("%s%d %s", verb, count, pluralize(count, singular, plural)))
		}
	}
	add(len(counts.files), "edited ", "file", "files")
	add(counts.commands, "ran ", "command", "commands")
	add(counts.others, "used ", "tool", "tools")
	add(counts.scripts, "", "code execution", "code executions")
	add(counts.thoughts, "", "thought", "thoughts")
	if len(parts) == 0 {
		add(counts.outcomes.Total, "", "tool call", "tool calls")
	}
	label := strings.Join(parts, " · ")
	return strings.ToUpper(label[:1]) + label[1:]
}

func outcomeStatusParts(counts renderers.CodeOutcomeCounts) []string {
	var parts []string
	for _, item := range []struct {
		style lipgloss.Style
		count int
		label string
	}{
		{steeringErrorStyle, counts.Failed, "failed"},
		{mutedStyle, counts.Blocked, "blocked"},
		{mutedStyle, counts.Cancelled, "cancelled"},
		{uiNotificationWarningTitleStyle, counts.Unknown, "unknown"},
		{mutedStyle, counts.Running, "running"},
	} {
		if item.count > 0 {
			parts = append(parts, renderPersistentStyle(item.style, fmt.Sprintf("%d %s", item.count, item.label)))
		}
	}
	return parts
}
