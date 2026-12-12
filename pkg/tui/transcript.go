package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/jingkaihe/kodelet/pkg/diffview"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

func (m *model) renderTranscript() (string, []detailRegion) {
	m.images.beginPass()
	defer m.images.endPass()
	var b strings.Builder
	regions := []detailRegion{}
	line := 0

	if len(m.entries) == 0 {
		introLines := m.renderInitialMessage()
		for _, introLine := range introLines {
			b.WriteString(introLine)
			b.WriteString("\n")
		}
		line += len(introLines)
		m.renderQueuedSteering(&b, &line)
		return b.String(), regions
	}

	for i, entry := range m.entries {
		if i > 0 {
			b.WriteString("\n")
			line++
		}

		switch entry.kind {
		case entryUser:
			if entry.extensionID != "" {
				label := thoughtHeaderStyle.Render(wrapText("Extension: "+entry.extensionID, m.transcriptTextWidth()))
				b.WriteString(label + "\n")
				line += lineCount(label)
			}
			block := userStyle.Render("┃ " + strings.ReplaceAll(wrapText(strings.TrimSpace(entry.content), m.transcriptTextWidth()-2), "\n", "\n┃ "))
			b.WriteString(block)
			b.WriteString("\n")
			line += lineCount(block)
		case entryAssistant:
			renderedAssistantBlock := false
			for blockIdx, block := range entry.blocks {
				switch block.kind {
				case blockResourcesReloaded:
					m.renderAssistantBlockSeparator(&b, &line, &renderedAssistantBlock)
					label, glyph := block.text, "✓ "
					if label == "" {
						label = "Resources reloaded"
					}
					if block.resourceReloadRefused {
						glyph = "✗ "
					}
					marker := renderPersistentStyle(thoughtHeaderStyle, wrapText(glyph+label, m.transcriptTextWidth()))
					b.WriteString(marker)
					b.WriteString("\n")
					line += lineCount(marker)
				case blockCompaction:
					if block.compaction == nil {
						continue
					}
					m.renderAssistantBlockSeparator(&b, &line, &renderedAssistantBlock)
					header := "✓ Context compacted"
					if isDetailBlock(block) {
						chevron := "▸"
						if block.expanded {
							chevron = "▾"
						}
						header += " " + chevron
						regions = append(regions, detailRegion{entryIndex: i, blockIndex: blockIdx, kind: detailCompaction, line: line})
					}
					b.WriteString(thoughtHeaderStyle.Render(header))
					b.WriteString("\n")
					line++
					if block.expanded && isDetailBlock(block) {
						body := indentText(m.renderMarkdown(block.compaction.Summary, m.transcriptTextWidth()-2, markdownAssistant))
						rendered := renderPersistentStyle(thoughtBodyStyle, body)
						b.WriteString(rendered)
						b.WriteString("\n")
						line += lineCount(rendered)
					}
				case blockThoughts:
					if len(block.thoughts) == 0 {
						continue
					}
					m.renderAssistantBlockSeparator(&b, &line, &renderedAssistantBlock)
					header := m.renderThoughtHeader(block)
					b.WriteString(header)
					b.WriteString("\n")
					regions = append(regions, detailRegion{entryIndex: i, blockIndex: blockIdx, kind: detailThoughts, line: line})
					line++
					if block.expanded || hasActiveThought(block) {
						body := indentText(m.renderMarkdown(joinThoughts(block.thoughts), m.transcriptTextWidth()-2, markdownThought))
						if strings.TrimSpace(body) != "" {
							b.WriteString("\n")
							line++
							rendered := renderPersistentStyle(thoughtBodyStyle, body)
							b.WriteString(rendered)
							b.WriteString("\n")
							line += lineCount(rendered)
						}
					}
				case blockTools:
					if len(block.tools) == 0 {
						continue
					}
					for _, group := range m.toolRenderGroups(block) {
						m.renderAssistantBlockSeparator(&b, &line, &renderedAssistantBlock)
						indent := strings.Repeat(" ", group.indent)
						header := m.renderToolGroupHeader(group)
						header = indent + strings.ReplaceAll(header, "\n", "\n"+indent)
						b.WriteString(header)
						b.WriteString("\n")
						if !group.plainHeader || !group.codeParent {
							regions = append(regions, detailRegion{
								entryIndex: i, blockIndex: blockIdx, kind: detailTools, line: line,
								toolStart: group.toolStart, toolEnd: group.toolEnd, changeIndex: group.changeIndex,
								codeKey: group.codeKey, expanded: group.expanded,
							})
						}
						line += lineCount(header)
						m.renderTranscriptImages(&b, &line, group.headerImages, indent)
						if group.expanded || (group.active && !group.clock && !group.codeParent && group.codeKey == "") {
							body := group.body
							if group.markdownBody {
								body = m.renderMarkdown(body, m.transcriptTextWidth()-2-len(indent), markdownAssistant)
							}
							if group.wrapBody {
								body = wrapPreservingWhitespace(body, m.transcriptTextWidth()-2-len(indent))
							}
							if len(group.bodyLines) > 0 {
								indentedLines := make([]diffview.RenderedLine, 0, len(group.bodyLines))
								for _, line := range group.bodyLines {
									line.Text = indent + "  " + line.Text
									indentedLines = append(indentedLines, line)
								}
								rendered := renderDiffRenderedLines(indentedLines)
								b.WriteString(rendered)
								b.WriteString("\n")
								line += lineCount(rendered)
								continue
							}
							body = indentText(body)
							body = indent + strings.ReplaceAll(body, "\n", "\n"+indent)
							if strings.TrimSpace(body) != "" {
								rendered := renderPersistentStyle(toolBodyStyle, body)
								b.WriteString(rendered)
								b.WriteString("\n")
								line += lineCount(rendered)
							}
							m.renderTranscriptImages(&b, &line, group.bodyImages, indent)
						}
					}
				case blockText:
					trimmed := strings.TrimSpace(block.text)
					if trimmed != "" {
						m.renderAssistantBlockSeparator(&b, &line, &renderedAssistantBlock)
						m.renderAssistantText(&b, &line, trimmed)
					}
				}
			}
		case entryInfo:
			if title := strings.TrimSpace(entry.title); title != "" {
				rendered := renderPersistentStyle(transcriptInfoTitleStyle, "◆ "+wrapText(title, max(1, m.transcriptTextWidth()-2)))
				b.WriteString(rendered)
				b.WriteString("\n")
				line += lineCount(rendered)
			}
			if content := strings.TrimSpace(entry.content); content != "" {
				rendered := renderPersistentStyle(transcriptInfoBodyStyle, indentText(wrapPreservingWhitespace(content, max(1, m.transcriptTextWidth()-2))))
				b.WriteString(rendered)
				b.WriteString("\n")
				line += lineCount(rendered)
			}
		}
	}

	m.renderQueuedSteering(&b, &line)

	return b.String(), regions
}

func (m model) renderInitialMessage() []string {
	width := m.contentWidth()
	if m.viewport.Width() > 0 {
		width = m.viewport.Width()
	}
	width = max(1, width)
	height := max(1, m.viewport.Height())

	shortcutStart := max(0, (width-len("? for shortcuts"))/2)
	rows := m.welcomeLogoRows()
	contentLines := []string{""}
	switch {
	case rows == 0:
	case m.welcomeLogoVisible() && m.welcomeSpin.active():
		rows = m.welcomeParticleRows()
		yaw, phase := m.welcomeSpin.pose()
		canvas := rasterWelcomeParticles(m.welcomeSpin.particles, m.welcomeSpin.elapsed, rows, yaw, phase)
		contentLines = append(m.renderWelcomeSpinCanvas(width, rows, canvas), "", "")
	case m.welcomeLogoVisible():
		contentLines = append(m.renderWelcomeLogo(width), "", "")
	case m.welcomeLogoPending():
		contentLines = make([]string, rows+2)
	}
	hintRow := len(contentLines) - 1
	if rows == welcomeCanvasHeight && len(contentLines) > 1 {
		// Use the canvas padding below the visible logo, without shrinking the
		// reserved animation area or moving the logo when the hint appears.
		hintRow = welcomeLogoTop + welcomeLogoHeight + 1
	}
	if !m.welcomeSpin.active() && (!m.welcome.animated || m.welcome.done || rows != welcomeCanvasHeight) {
		contentLines[hintRow] = renderInitialShortcutHint(width, shortcutStart)
	}

	lines := make([]string, 0, height)
	start := max(0, (height-len(contentLines))/2)
	for range start {
		lines = append(lines, "")
	}
	lines = append(lines, contentLines...)
	return lines
}

func renderInitialShortcutHint(width, start int) string {
	if width <= 0 {
		return ""
	}
	if start >= width {
		start = 0
	}
	text := fitVisible("? for shortcuts", width-start)
	if !strings.HasPrefix(text, "?") {
		return padVisible(strings.Repeat(" ", start)+renderPersistentStyle(mutedStyle, text), width)
	}
	hint := renderPersistentStyle(assistantStyle, "?") + renderPersistentStyle(mutedStyle, strings.TrimPrefix(text, "?"))
	return padVisible(strings.Repeat(" ", start)+hint, width)
}

func (m model) renderAssistantBlockSeparator(b *strings.Builder, line *int, renderedBlock *bool) {
	if !*renderedBlock {
		*renderedBlock = true
		return
	}
	b.WriteString("\n")
	(*line)++
}

func (m model) renderQueuedSteering(b *strings.Builder, line *int) {
	if len(m.queuedSteering) == 0 && len(m.queuedFollowUps) == 0 && strings.TrimSpace(m.steerError) == "" {
		return
	}

	b.WriteString("\n")
	(*line)++
	for _, message := range m.queuedSteering {
		rendered := steeringStyle.Render("↳ queued steering: " + wrapText(strings.TrimSpace(message), m.transcriptTextWidth()-20))
		b.WriteString(rendered)
		b.WriteString("\n")
		*line += lineCount(rendered)
	}
	for _, message := range m.queuedFollowUps {
		rendered := steeringStyle.Render("↳ queued command: " + wrapText(strings.TrimSpace(message), m.transcriptTextWidth()-19))
		b.WriteString(rendered)
		b.WriteString("\n")
		*line += lineCount(rendered)
	}
	if trimmed := strings.TrimSpace(m.steerError); trimmed != "" {
		rendered := steeringErrorStyle.Render("⚠ " + wrapText(trimmed, m.transcriptTextWidth()-2))
		b.WriteString(rendered)
		b.WriteString("\n")
		*line += lineCount(rendered)
	}
}

func (m model) renderThoughtHeader(block assistantBlock) string {
	active := hasActiveThought(block)
	count := len(block.thoughts)
	word := "Thoughts"
	if count == 1 {
		word = "Thought"
	}
	if active {
		return thoughtHeaderStyle.Render(fmt.Sprintf("%s Thinking… ▾", m.spinnerGlyph()))
	}
	chevron := "▸"
	if block.expanded {
		chevron = "▾"
	}
	return thoughtHeaderStyle.Render(fmt.Sprintf("✓ Had %d %s %s", count, word, chevron))
}

func (m model) renderToolGroupHeader(group toolRenderGroup) string {
	if !group.plainHeader && (group.codeParent || group.clock || group.outcome != "") {
		style, glyph := toolHeaderStyle, "✓ "
		switch {
		case group.hasUnknown || group.outcome == tooltypes.OutcomeUnknown:
			style, glyph = uiNotificationWarningTitleStyle, "! "
		case group.active:
			glyph = m.spinnerGlyph() + " "
			if group.clock {
				group.label = group.runningLabel + "…"
			}
		case group.failed:
			style, glyph = steeringErrorStyle, "✗ "
		case group.outcome != "":
			style, glyph = mutedStyle, "– "
		}
		chevron := " ▸"
		if group.expanded {
			chevron = " ▾"
		}
		header := renderPersistentStyle(style, glyph+group.label+chevron)
		for index, part := range group.statusParts {
			separator := " · "
			if index == 0 {
				separator = "  "
			}
			header += renderPersistentStyle(mutedStyle, separator) + part
		}
		return wrapPreservingWhitespace(header, m.transcriptTextWidth()-group.indent)
	}
	if group.plainHeader {
		lines := strings.Split(wrapPreservingWhitespace(group.label, m.transcriptTextWidth()), "\n")
		for index, line := range lines {
			style := toolHeaderStyle
			if group.codeParent && group.failed {
				style = steeringErrorStyle
			}
			lines[index] = renderPersistentStyle(style, line)
		}
		return strings.Join(lines, "\n")
	}
	if group.active {
		prefix := m.spinnerGlyph() + " "
		suffix := "… ▾"
		if (group.codeParent || group.codeKey != "") && !group.expanded {
			suffix = "… ▸"
		}
		maxWidth := max(1, m.transcriptTextWidth()*2/3)
		labelWidth := max(1, maxWidth-lipgloss.Width(prefix)-lipgloss.Width(suffix))
		label := strings.TrimSpace(group.runningLabel)
		if lipgloss.Width(label) > labelWidth {
			label, _ = splitVisible(label, labelWidth)
			label = strings.TrimRight(label, " ")
		}
		return toolHeaderStyle.Render(prefix + label + suffix)
	}

	chevron := "▸"
	if group.expanded {
		chevron = "▾"
	}
	if group.failed {
		return toolHeaderStyle.Render(fmt.Sprintf("✗ %s %s", group.label, chevron))
	}
	if len(group.labelParts) > 0 {
		return renderToolGroupHeaderParts(group.labelParts, chevron)
	}
	return toolHeaderStyle.Render(fmt.Sprintf("✓ %s %s", group.label, chevron))
}

func renderToolGroupHeaderParts(parts []toolRenderLabelPart, chevron string) string {
	var b strings.Builder
	b.WriteString(renderPersistentStyle(toolHeaderStyle, "✓ "))
	for _, part := range parts {
		b.WriteString(renderToolGroupLabelPart(part))
	}
	b.WriteString(renderPersistentStyle(toolHeaderStyle, " "+chevron))
	return b.String()
}

func renderToolGroupLabelPart(part toolRenderLabelPart) string {
	switch part.kind {
	case diffview.LineAdded:
		return renderPersistentStyle(diffAddedStyle, part.text)
	case diffview.LineRemoved:
		return renderPersistentStyle(diffRemovedStyle, part.text)
	default:
		return renderPersistentStyle(toolHeaderStyle, part.text)
	}
}
