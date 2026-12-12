package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/jingkaihe/kodelet/pkg/diffview"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

type toolRenderGroup struct {
	toolStart    int
	toolEnd      int
	changeIndex  int
	label        string
	labelParts   []toolRenderLabelPart
	statusParts  []string
	outcome      tooltypes.ToolOutcome
	clock        bool
	hasUnknown   bool
	indent       int
	runningLabel string
	body         string
	bodyLines    []diffview.RenderedLine
	wrapBody     bool
	markdownBody bool
	expanded     bool
	active       bool
	failed       bool
	plainHeader  bool
	codeKey      string
	codeParent   bool
	// Image previews follow the header, or the body when expanded, wherever
	// the group shows the images' links.
	headerImages []tooltypes.ToolAttachment
	bodyImages   []tooltypes.ToolAttachment
}

type toolRenderLabelPart struct {
	kind diffview.LineKind
	text string
}

func (m *model) toolRenderGroups(block assistantBlock) []toolRenderGroup {
	groups := []toolRenderGroup{}

	for idx := 0; idx < len(block.tools); {
		tool := block.tools[idx]
		outcome := toolOutcome(tool)
		switch {
		case normalizedToolName(tool) == "code_execute":
			end := idx + 1
			for outcome == "" && end < len(block.tools) &&
				normalizedToolName(block.tools[end]) == "code_execute" && toolOutcome(block.tools[end]) == "" {
				end++
			}
			groups = append(groups, m.buildCodeExecutionRun(block, idx, end)...)
			idx = end

		case outcomeLabels[outcome] != "" || isClockTool(tool):
			group := buildOutcomeGroup(tool, outcome)
			group.toolStart, group.toolEnd = idx, idx
			group.expanded = block.expanded || tool.expanded
			groups = append(groups, group)
			idx++

		case normalizedToolName(tool) == "browser":
			groups = append(groups, m.buildBrowserToolGroup(block, idx))
			idx++

		case isImageAttachmentTool(tool):
			groups = append(groups, m.buildImageToolGroup(block, idx))
			idx++

		case isBashTool(tool):
			end := idx + 1
			for end < len(block.tools) && isBashTool(block.tools[end]) &&
				!isImageAttachmentTool(block.tools[end]) && toolOutcome(block.tools[end]) == "" {
				end++
			}
			groups = append(groups, m.buildBashToolGroup(block, idx, end))
			idx = end

		case isApplyPatchTool(tool):
			applyGroups := m.buildApplyPatchToolGroups(block, idx)
			groups = append(groups, applyGroups...)
			idx++

		case isFileChangeTool(tool):
			groups = append(groups, m.buildFileChangeToolGroup(block, idx))
			idx++

		case isTaskRunTool(tool):
			groups = append(groups, m.buildTaskRunToolGroup(block, idx))
			idx++

		case isDedicatedBuiltinTool(tool):
			groups = append(groups, buildDedicatedBuiltinToolGroup(block, idx))
			idx++

		case isExtensionPresentationTool(tool):
			groups = append(groups, buildExtensionPresentationToolGroup(block, idx))
			idx++

		default:
			end := idx + 1
			for end < len(block.tools) && isFallbackAggregateTool(block.tools[end]) {
				end++
			}
			groups = append(groups, buildFallbackToolGroup(block, idx, end))
			idx = end
		}
	}

	return groups
}

func (m *model) buildCodeExecutionRun(block assistantBlock, start, end int) []toolRenderGroup {
	parent := toolRenderGroup{
		toolStart: start, toolEnd: end - 1, changeIndex: -1, codeParent: true,
		label: fmt.Sprintf("%d code executions", end-start), failed: true,
	}
	var total, failed, blocked, cancelled, unknown, running, executionFailures int
	var durationMs int64
	timed, hasCalls, hasMedia := true, false, false
	for _, tool := range block.tools[start:end] {
		parent.active = parent.active || !tool.done
		parent.failed = parent.failed && tool.done && tool.failed
		var meta tooltypes.CodeExecutionMetadata
		if tool.structured == nil || !tooltypes.ExtractMetadata(tool.structured.Metadata, &meta) {
			timed = false
		} else {
			durationMs += meta.DurationMs
			timed = timed && meta.DurationMs >= 0
			hasCalls = hasCalls || meta.Calls != nil
			for _, item := range meta.Items {
				hasMedia = hasMedia || item.Type == "image" || item.Type == "artifact"
			}
		}
		counts := renderers.CodeExecutionOutcomes(meta.Calls)
		total += counts.Total
		failed += counts.Failed
		blocked += counts.Blocked
		cancelled += counts.Cancelled
		unknown += counts.Unknown
		running += counts.Running
		if tool.failed && toolOutcome(tool) == "" && counts.Failed+counts.Blocked+counts.Cancelled+counts.Unknown == 0 {
			executionFailures++
		}
	}
	parent.hasUnknown = unknown > 0
	addStatus := func(style lipgloss.Style, text string) {
		parent.statusParts = append(parent.statusParts, renderPersistentStyle(style, text))
	}
	if timed {
		duration := (time.Duration(durationMs) * time.Millisecond).String()
		if durationMs == 0 {
			duration = "<1ms"
		}
		addStatus(mutedStyle, duration)
	}
	if hasCalls {
		addStatus(mutedStyle, fmt.Sprintf("%d tool %s", total, pluralize(total, "call", "calls")))
	}
	if failed > 0 {
		addStatus(steeringErrorStyle, fmt.Sprintf("%d failed", failed))
	}
	if blocked > 0 {
		addStatus(mutedStyle, fmt.Sprintf("%d blocked", blocked))
	}
	if cancelled > 0 {
		addStatus(mutedStyle, fmt.Sprintf("%d cancelled", cancelled))
	}
	if unknown > 0 {
		addStatus(uiNotificationWarningTitleStyle, fmt.Sprintf("%d unknown", unknown))
	}
	if running > 0 {
		addStatus(mutedStyle, fmt.Sprintf("%d running", running))
	}
	if executionFailures > 0 {
		addStatus(steeringErrorStyle, fmt.Sprintf("%d %s failed", executionFailures, pluralize(executionFailures, "execution", "executions")))
	}
	if end-start == 1 {
		groups := m.buildCodeExecutionToolGroups(block, start, false)
		groups[0].statusParts = parent.statusParts
		groups[0].hasUnknown = parent.hasUnknown
		return groups
	}
	first := block.tools[start]
	parent.expanded = block.expanded || first.expanded || parent.active || hasMedia
	if expanded, ok := first.expandedCode[""]; ok {
		parent.expanded = expanded
	}
	groups := []toolRenderGroup{parent}
	if parent.expanded {
		nested := *m
		nested.width = max(1, m.width-2)
		nested.viewport.SetWidth(max(1, m.viewport.Width()-2))
		for idx := start; idx < end; idx++ {
			for _, child := range nested.buildCodeExecutionToolGroups(block, idx, true) {
				child.indent += 2
				groups = append(groups, child)
			}
		}
		m.transcriptElapsedClocks = nested.transcriptElapsedClocks
	}
	return groups
}

func (m *model) buildCodeExecutionToolGroups(block assistantBlock, idx int, grouped bool) []toolRenderGroup {
	tool := block.tools[idx]
	var meta tooltypes.CodeExecutionMetadata
	if tool.structured != nil {
		tooltypes.ExtractMetadata(tool.structured.Metadata, &meta)
	}
	label := "Code execution"
	if grouped {
		label = renderers.CodeExecutionSummary(meta)
	}
	expanded := func(key string) bool {
		if value, exists := tool.expandedCode[key]; exists {
			return value
		}
		return block.expanded || (key == "" && (tool.expanded || !tool.done))
	}
	parent := toolRenderGroup{
		toolStart: idx, toolEnd: idx, changeIndex: -1,
		codeParent: true,
		label:      label, runningLabel: label,
		expanded: grouped || expanded(""), plainHeader: grouped,
		active: !tool.done, failed: tool.failed,
	}
	if tool.failed {
		parent.body, parent.wrapBody = sanitizeExtensionTranscriptText(fileChangeErrorText(tool)), true
	}
	if outcome := toolOutcome(tool); outcomeLabels[outcome] != "" {
		group := buildOutcomeGroup(tool, outcome)
		parent.outcome, parent.label, parent.failed = group.outcome, group.label, group.failed
		if len(meta.Calls) == 0 && len(meta.Items) == 0 && len(meta.Outputs) == 0 {
			parent.body, parent.wrapBody = group.body, true
			return []toolRenderGroup{parent}
		}
	}
	groups := []toolRenderGroup{parent}
	if !parent.expanded {
		return groups
	}
	body := "Code is unavailable for this invocation."
	if code := stringField(toolInputFields(tool.input), "code"); code != "" {
		body = renderers.FencedCodeBlock("javascript", sanitizeExtensionTranscriptText(code))
	}
	var images []tooltypes.ToolAttachment
	if tool.done {
		images = imageAttachments(tool.structured)
		output := renderers.CodeExecutionOutput(meta)
		if tool.structured == nil && !tool.failed {
			output = tool.result
		}
		if output != "" {
			body += "\n\n" + renderers.FencedCodeBlock("text", sanitizeExtensionTranscriptText(output))
		}
		if tool.structured != nil {
			if images := renderers.ImageAttachmentLines(*tool.structured, m.serverURL); len(images) > 0 {
				body += "\n\n" + renderers.FencedCodeBlock("text", sanitizeExtensionTranscriptText(strings.Join(images, "\n")))
			}
		}
	}
	groups = append(groups, toolRenderGroup{
		toolStart: idx, toolEnd: idx, changeIndex: -1, codeKey: "code",
		indent: 2,
		label:  "Code", body: body, markdownBody: true, expanded: expanded("code"),
		bodyImages: images,
	})
	// Reuse normal tool bodies and per-file rendering at the nested width. Keep
	// commands separate so parallel output is only shown for expanded children.
	nested := *m
	nested.width = max(1, m.width-2)
	nested.viewport.SetWidth(max(1, m.viewport.Width()-2))
	for callIndex, call := range meta.Calls {
		for _, child := range nested.codeExecutionChildGroups(call, tool.done) {
			child.codeKey = fmt.Sprintf("%s:%d:%d", call.CallID, callIndex, child.changeIndex)
			child.indent = 2
			child.toolStart, child.toolEnd, child.changeIndex = idx, idx, -1
			child.expanded = expanded(child.codeKey)
			groups = append(groups, child)
		}
	}
	m.transcriptElapsedClocks = nested.transcriptElapsedClocks
	return groups
}

func (m *model) codeExecutionChildGroups(call tooltypes.CodeExecutionCall, parentDone bool) []toolRenderGroup {
	active := call.Status == "running" || call.Status == "queued"
	tool := toolCall{
		id: call.CallID, name: call.ToolName, input: string(call.Input), structured: call.Result,
		done: !active, failed: !active && (call.Status != "completed" || (call.Result != nil && !call.Result.Success)),
	}
	var group toolRenderGroup
	outcome := call.Outcome()
	switch {
	case outcomeLabels[outcome] != "" || isClockTool(tool):
		group = buildOutcomeGroup(tool, outcome)
		if call.ErrorKind != "" && (call.Result == nil || call.Result.Error == "") {
			group.body = strings.TrimSpace(group.body + "\nError kind: " + sanitizeExtensionUIText(call.ErrorKind))
		}
	case call.Result != nil || (call.ToolName == "bash" && len(call.Input) > 0):
		tool.result = structuredToolResultText(call.Result)
		children := m.toolRenderGroups(assistantBlock{tools: []toolCall{tool}})
		for i := range children {
			children[i].failed = tool.failed
			if call.ToolName == "bash" {
				if description := stringField(toolInputFields(tool.input), "description"); description != "" {
					children[i].label = sanitizeExtensionUIText("bash · " + description)
					children[i].runningLabel = children[i].label
				}
			}
		}
		return children
	default:
		label := sanitizeExtensionUIText(call.ToolName + " · " + call.Status)
		group = toolRenderGroup{
			label: label, runningLabel: label, wrapBody: true, changeIndex: -1,
			active: active, failed: tool.failed,
		}
	}
	if call.Result == nil && (group.body == "" || call.DetailsOmitted) {
		note := "Child tool details were not saved for this invocation."
		if call.DetailsOmitted {
			note = "Child tool details exceeded the storage limit."
		} else if !parentDone {
			note = "Child tool details are available when code execution finishes."
		}
		group.body = strings.TrimSpace(group.body + "\n" + note)
	}
	return []toolRenderGroup{group}
}

func (m model) buildBrowserToolGroup(block assistantBlock, idx int) toolRenderGroup {
	tool := block.tools[idx]
	var meta tooltypes.BrowserMetadata
	if tool.structured == nil || !tooltypes.ExtractMetadata(tool.structured.Metadata, &meta) {
		// Before a result arrives, only the invocation supplies the action/code.
		_ = json.Unmarshal([]byte(tool.input), &meta)
		meta.Output = ""
	}
	label := sanitizeExtensionUIText(renderers.BrowserActionLabel(meta))
	var parts []string
	if meta.Action == "evaluate" && strings.TrimSpace(meta.Expression) != "" {
		parts = append(parts, renderers.FencedCodeBlock("javascript", sanitizeExtensionTranscriptText(meta.Expression)))
	}
	if meta.Action == "stop" && meta.SessionID != "" {
		parts = append(parts, renderers.FencedCodeBlock("text", "Session: "+sanitizeExtensionTranscriptText(meta.SessionID)))
	}
	errorText := ""
	if tool.structured != nil {
		errorText = tool.structured.Error
	}
	if tool.failed && errorText == "" {
		// Transport failures can finish a call without a structured tool result.
		errorText = tool.result
	}
	if meta.Action != "screenshot" && strings.TrimSpace(meta.Output) != "" && meta.Output != errorText {
		parts = append(parts, renderers.FencedCodeBlock("text", sanitizeExtensionTranscriptText(meta.Output)))
	}
	if errorText != "" {
		parts = append(parts, renderers.FencedCodeBlock("text", "Error: "+sanitizeExtensionTranscriptText(errorText)))
	}
	var images []tooltypes.ToolAttachment
	if tool.done && tool.structured != nil {
		images = imageAttachments(tool.structured)
		links := renderers.ImageAttachmentLines(*tool.structured, m.serverURL)
		for i, link := range links {
			links[i] = strings.TrimPrefix(link, "Generated image - ")
		}
		if len(links) > 0 {
			parts = append(parts, renderers.FencedCodeBlock("text", sanitizeExtensionTranscriptText(strings.Join(links, "\n"))))
		}
	}
	return toolRenderGroup{
		toolStart: idx, toolEnd: idx, changeIndex: -1,
		label: label, runningLabel: label,
		body:         strings.Join(parts, "\n\n"),
		markdownBody: true,
		expanded:     block.expanded || tool.expanded || tool.failed,
		active:       !tool.done,
		failed:       tool.failed,
		bodyImages:   images,
	}
}

func isImageAttachmentTool(tool toolCall) bool {
	if !tool.done || tool.structured == nil {
		return false
	}
	for _, attachment := range tool.structured.Attachments {
		if attachment.Type == "image" {
			return true
		}
	}
	return false
}

func (m model) buildImageToolGroup(block assistantBlock, idx int) toolRenderGroup {
	tool := block.tools[idx]
	group := toolRenderGroup{
		toolStart:   idx,
		toolEnd:     idx,
		changeIndex: -1,
		wrapBody:    true,
		expanded:    block.expanded || tool.expanded || tool.failed,
		failed:      tool.failed,
	}
	lines := renderers.ImageAttachmentLines(*tool.structured, m.serverURL)
	images := imageAttachments(tool.structured)
	if normalizedToolName(tool) == "view_image" {
		group.bodyImages = images
		for i, line := range lines {
			lines[i] = strings.TrimPrefix(line, "Viewed image - ")
		}
		if errorText := strings.TrimSpace(tool.structured.Error); errorText != "" {
			lines = append([]string{"Error: " + errorText}, lines...)
		}
		group.label = sanitizeExtensionTranscriptText(viewImageToolLabel(tool))
		group.body = sanitizeExtensionTranscriptText(strings.Join(lines, "\n"))
	} else {
		group.label = sanitizeExtensionTranscriptText(strings.Join(lines, "\n"))
		group.body = joinTools([]toolCall{tool})
		group.plainHeader = true
		group.headerImages = images
	}
	return group
}

func imageAttachments(result *tooltypes.StructuredToolResult) []tooltypes.ToolAttachment {
	if result == nil {
		return nil
	}
	var images []tooltypes.ToolAttachment
	for _, attachment := range result.Attachments {
		if attachment.Type == "image" {
			images = append(images, attachment)
		}
	}
	return images
}

func (m *model) buildTaskRunToolGroup(block assistantBlock, idx int) toolRenderGroup {
	tool := block.tools[idx]
	snapshot, metadata, _ := tooltypes.ExtractTaskRunSnapshot(tool.structured)
	title := strings.TrimSpace(snapshot.Title)
	presentation, _, hasPresentation := tooltypes.ExtractExtensionToolPresentation(tool.structured)
	if hasPresentation {
		title = sanitizeExtensionUIText(presentation.Summary)
	}
	runningLabel := title
	if runningLabel == "" {
		runningLabel = "Running task"
	}
	if detail := strings.TrimSpace(snapshot.Detail); detail != "" && !hasPresentation {
		runningLabel += " - " + detail
	}

	label := title
	if label == "" {
		label = "Task"
	}
	elapsed := formatTaskRunElapsed(taskRunElapsedMS(snapshot, tool, time.Now()))
	if !tool.done && snapshot.Status == "running" && tool.structured != nil && !tool.structured.Timestamp.IsZero() {
		elapsed = m.transcriptElapsedPlaceholder(func(now time.Time) string {
			return formatTaskRunElapsed(taskRunElapsedMS(snapshot, tool, now))
		})
	}
	if tool.done && !hasPresentation {
		label = taskRunCompletionLabel(snapshot, label)
	}

	body := renderTaskRunProgressBody(*m, snapshot, elapsed)
	markdownBody := false
	if tool.done {
		body = strings.TrimSpace(metadata.Output)
		if tool.structured != nil {
			errorText := strings.TrimSpace(tool.structured.Error)
			if errorText != "" && errorText != body {
				if body == "" {
					body = errorText
				} else {
					body = "**Error:** " + errorText + "\n\n" + body
				}
			}
		}
		markdownBody = body != ""
	}

	return toolRenderGroup{
		toolStart:    idx,
		toolEnd:      idx,
		changeIndex:  -1,
		label:        label,
		runningLabel: runningLabel,
		body:         body,
		wrapBody:     !markdownBody,
		markdownBody: markdownBody,
		expanded:     block.expanded || tool.expanded || tool.failed || snapshot.Status == "failed",
		active:       !tool.done,
		failed:       tool.failed || snapshot.Status == "failed",
	}
}

func taskRunCompletionLabel(snapshot tooltypes.TaskRunSnapshot, fallback string) string {
	parts := []string{fallback}
	if total := snapshot.Counts.Total(); total > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", total, pluralize(total, "action", "actions")))
	}
	if snapshot.Counts.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", snapshot.Counts.Failed))
	}
	if elapsed := formatTaskRunElapsed(snapshot.ElapsedMS); elapsed != "" {
		parts = append(parts, elapsed)
	}
	return strings.Join(parts, " · ")
}

func renderTaskRunProgressBody(m model, snapshot tooltypes.TaskRunSnapshot, elapsed string) string {
	parts := []string{}
	counts := []string{}
	if snapshot.Counts.Succeeded > 0 {
		counts = append(counts, fmt.Sprintf("%d done", snapshot.Counts.Succeeded))
	}
	if snapshot.Counts.Failed > 0 {
		counts = append(counts, fmt.Sprintf("%d failed", snapshot.Counts.Failed))
	}
	if snapshot.Counts.Running > 0 {
		counts = append(counts, fmt.Sprintf("%d running", snapshot.Counts.Running))
	}
	if elapsed != "" {
		counts = append(counts, elapsed)
	}
	if len(counts) > 0 {
		parts = append(parts, strings.Join(counts, " · "))
	}

	activityLines := make([]string, 0, len(snapshot.Activities)+3)
	for _, activity := range snapshot.Activities {
		marker := "✓"
		switch activity.Status {
		case "running":
			marker = m.spinnerGlyph()
		case "failed":
			marker = "✗"
		}
		activityLines = append(activityLines, marker+" "+strings.TrimSpace(activity.Label))
		if preview := taskRunActivityPreview(activity.Preview); activity.Status == "failed" && preview != "" {
			activityLines = append(activityLines, "  "+preview)
		}
	}
	if snapshot.OmittedSucceeded > 0 {
		activityLines = append(activityLines, fmt.Sprintf("+%d earlier completed", snapshot.OmittedSucceeded))
	}
	if snapshot.OmittedFailed > 0 {
		activityLines = append(activityLines, fmt.Sprintf("+%d earlier failed", snapshot.OmittedFailed))
	}
	if snapshot.OmittedRunning > 0 {
		activityLines = append(activityLines, fmt.Sprintf("+%d more running", snapshot.OmittedRunning))
	}
	if len(activityLines) > 0 {
		if len(parts) > 0 {
			parts = append(parts, "")
		}
		parts = append(parts, activityLines...)
	}
	return strings.Join(parts, "\n")
}

func taskRunElapsedMS(snapshot tooltypes.TaskRunSnapshot, tool toolCall, now time.Time) int64 {
	elapsedMS := snapshot.ElapsedMS
	if tool.structured == nil {
		return elapsedMS
	}
	observedAt := tool.structured.Timestamp
	if tool.done || snapshot.Status != "running" || observedAt.IsZero() {
		return elapsedMS
	}
	delta := now.Sub(observedAt).Milliseconds()
	if delta <= 0 {
		return elapsedMS
	}
	return elapsedMS + delta
}

func taskRunActivityPreview(value string) string {
	preview := ""
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			continue
		}
		preview = line
	}
	return preview
}

func (m model) spinnerGlyph() string {
	return strings.TrimSpace(m.spinner.View())
}

func formatTaskRunElapsed(elapsedMS int64) string {
	if elapsedMS <= 0 {
		return ""
	}
	duration := time.Duration(elapsedMS) * time.Millisecond
	if duration < time.Minute {
		return fmt.Sprintf("%ds", int(duration.Round(time.Second)/time.Second))
	}
	if duration < time.Hour {
		minutes := int(duration / time.Minute)
		seconds := int((duration % time.Minute).Round(time.Second) / time.Second)
		if seconds == 60 {
			minutes++
			seconds = 0
		}
		return fmt.Sprintf("%dm %02ds", minutes, seconds)
	}
	hours := int(duration / time.Hour)
	minutes := int((duration % time.Hour) / time.Minute)
	return fmt.Sprintf("%dh %02dm", hours, minutes)
}

func (m *model) buildBashToolGroup(block assistantBlock, start, end int) toolRenderGroup {
	bashTools := block.tools[start:end]
	count := len(bashTools)
	return toolRenderGroup{
		toolStart:    start,
		toolEnd:      end - 1,
		changeIndex:  -1,
		label:        fmt.Sprintf("Ran %d %s", count, pluralize(count, "command", "commands")),
		runningLabel: fmt.Sprintf("Running %d %s", count, pluralize(count, "command", "commands")),
		body:         m.renderBashToolsBody(bashTools, time.Now(), m.transcriptTextWidth()-2),
		wrapBody:     true,
		expanded:     block.expanded || anyExpandedTool(bashTools),
		active:       hasActiveToolRange(bashTools),
		failed:       anyFailedTool(bashTools),
	}
}

// renderBashToolsBody renders bash calls as the shell transcript they are,
// instead of dumping raw tool input JSON alongside CLI-oriented results.
func (m *model) renderBashToolsBody(tools []toolCall, now time.Time, width int) string {
	parts := make([]string, 0, len(tools))
	for _, tool := range tools {
		if part := m.renderBashToolBody(tool, now, width); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n\n")
}

func bashToolBody(tool toolCall, now time.Time, width int) string {
	var meta tooltypes.BashMetadata
	hasMeta := tool.structured != nil && tooltypes.ExtractMetadata(tool.structured.Metadata, &meta)
	return bashToolBodyWithElapsed(tool, meta, hasMeta, bashElapsed(tool, meta, now), width)
}

func (m *model) renderBashToolBody(tool toolCall, now time.Time, width int) string {
	var meta tooltypes.BashMetadata
	hasMeta := tool.structured != nil && tooltypes.ExtractMetadata(tool.structured.Metadata, &meta)
	elapsed := bashElapsed(tool, meta, now)
	if bashElapsedIsLive(tool, meta) {
		elapsed = m.transcriptElapsedPlaceholder(func(now time.Time) string {
			return bashElapsed(tool, meta, now)
		})
	}
	return bashToolBodyWithElapsed(tool, meta, hasMeta, elapsed, width)
}

func bashToolBodyWithElapsed(tool toolCall, meta tooltypes.BashMetadata, hasMeta bool, elapsed string, width int) string {
	lines := make([]string, 0, 3)
	command := strings.TrimSpace(meta.Command)
	if command == "" {
		command = stringField(toolInputFields(tool.input), "command")
	}
	if command != "" {
		lines = append(lines, bashCommandLine(command, elapsed, width))
	}

	errorText := bashErrorText(tool)
	output := strings.TrimRight(meta.Output, "\n")
	if !hasMeta && errorText == "" {
		// Results without metadata (older conversations) only carry rendered text.
		output = strings.TrimSpace(tool.result)
	}
	if strings.TrimSpace(output) != "" {
		lines = append(lines, output)
	}
	if errorText != "" {
		lines = append(lines, errorText)
	}

	if len(lines) == 0 {
		return strings.TrimSpace(tool.result)
	}
	return strings.Join(lines, "\n")
}

func bashCommandLine(command, elapsed string, width int) string {
	width = max(10, width)
	commandLines := strings.Split(wrapPreservingWhitespace("$ "+command, width), "\n")
	rendered := make([]string, 0, len(commandLines)+1)
	for _, line := range commandLines {
		rendered = append(rendered, renderPersistentStyle(bashCommandStyle, line))
	}
	if elapsed == "" {
		return strings.Join(rendered, "\n")
	}

	suffix := "  ·  " + elapsed
	last := len(rendered) - 1
	if lipgloss.Width(commandLines[last])+lipgloss.Width(suffix) <= width {
		rendered[last] += renderPersistentStyle(mutedStyle, suffix)
		return strings.Join(rendered, "\n")
	}
	for _, line := range strings.Split(wrapPreservingWhitespace(suffix, width), "\n") {
		rendered = append(rendered, renderPersistentStyle(mutedStyle, line))
	}
	return strings.Join(rendered, "\n")
}

func bashElapsed(tool toolCall, meta tooltypes.BashMetadata, now time.Time) string {
	elapsed := meta.ExecutionTime
	if !tool.done {
		if tool.structured != nil && !tool.structured.Timestamp.IsZero() {
			if delta := now.Sub(tool.structured.Timestamp); delta > 0 {
				elapsed += delta
			}
		} else if elapsed <= 0 && !tool.startedAt.IsZero() {
			elapsed = now.Sub(tool.startedAt)
		}
	}
	if elapsed <= 0 || (tool.done && elapsed < time.Second) {
		return ""
	}
	return formatTaskRunElapsed(elapsed.Milliseconds())
}

func bashElapsedIsLive(tool toolCall, meta tooltypes.BashMetadata) bool {
	if tool.done {
		return false
	}
	if tool.structured != nil && !tool.structured.Timestamp.IsZero() {
		return true
	}
	return meta.ExecutionTime <= 0 && !tool.startedAt.IsZero()
}

func bashErrorText(tool toolCall) string {
	if !tool.done || tool.structured == nil {
		return ""
	}
	return strings.TrimSpace(tool.structured.Error)
}

func buildFallbackToolGroup(block assistantBlock, start, end int) toolRenderGroup {
	count := end - start
	return toolRenderGroup{
		toolStart:    start,
		toolEnd:      end - 1,
		changeIndex:  -1,
		label:        fmt.Sprintf("Ran %d %s", count, pluralize(count, "tool", "tools")),
		runningLabel: fmt.Sprintf("Running %d %s", count, pluralize(count, "tool", "tools")),
		body:         joinTools(block.tools[start:end]),
		wrapBody:     true,
		expanded:     block.expanded || anyExpandedTool(block.tools[start:end]),
		active:       hasActiveToolRange(block.tools[start:end]),
		failed:       anyFailedTool(block.tools[start:end]),
	}
}

func buildDedicatedBuiltinToolGroup(block assistantBlock, idx int) toolRenderGroup {
	tool := block.tools[idx]
	label, runningLabel := dedicatedBuiltinToolLabels(tool)
	body := joinTools([]toolCall{tool})
	if normalizedToolName(tool) == reloadResourcesToolName {
		body = reloadResourcesToolBody(tool)
	}
	return toolRenderGroup{
		toolStart:    idx,
		toolEnd:      idx,
		changeIndex:  -1,
		label:        label,
		runningLabel: runningLabel,
		body:         body,
		wrapBody:     true,
		expanded:     block.expanded || tool.expanded,
		active:       !tool.done,
		failed:       tool.failed,
	}
}

func buildExtensionPresentationToolGroup(block assistantBlock, idx int) toolRenderGroup {
	tool := block.tools[idx]
	presentation, metadata, _ := tooltypes.ExtractExtensionToolPresentation(tool.structured)
	label := sanitizeExtensionUIText(presentation.Summary)
	hasPresentationBody := presentation.HasBody()
	body := presentation.Body
	if !hasPresentationBody {
		body = metadata.Output
	}
	if tool.structured != nil {
		errorText := strings.TrimSpace(tool.structured.Error)
		if errorText != "" && errorText != strings.TrimSpace(body) {
			if strings.TrimSpace(body) == "" {
				body = "Error: " + errorText
			} else {
				body = "Error: " + errorText + "\n\n" + body
			}
		}
	}
	body = sanitizeExtensionTranscriptText(body)
	markdownBody := hasPresentationBody && presentation.Format == "markdown" && body != ""
	return toolRenderGroup{
		toolStart:    idx,
		toolEnd:      idx,
		changeIndex:  -1,
		label:        label,
		runningLabel: label,
		body:         body,
		wrapBody:     !markdownBody,
		markdownBody: markdownBody,
		expanded:     block.expanded || tool.expanded || tool.failed,
		active:       !tool.done,
		failed:       tool.failed,
	}
}

func (m model) buildFileChangeToolGroup(block assistantBlock, idx int) toolRenderGroup {
	tool := block.tools[idx]
	summary := fileChangeSummary(tool)
	label, runningLabel := "Edited file", "Editing file"
	if normalizedToolName(tool) == "file_write" {
		label, runningLabel = "Wrote file", "Writing file"
		if tool.failed {
			label = "File write failed"
		}
	} else if tool.failed {
		label = "File edit failed"
	}
	if len(summary.Files) == 0 {
		return toolRenderGroup{
			toolStart:    idx,
			toolEnd:      idx,
			changeIndex:  -1,
			label:        label,
			runningLabel: runningLabel,
			body:         joinTools([]toolCall{tool}),
			wrapBody:     true,
			expanded:     block.expanded || tool.expanded,
			active:       !tool.done,
			failed:       tool.failed,
		}
	}

	file := summary.Files[0]
	bodyLines := diffview.RenderFileBodyWidth(file, m.transcriptTextWidth()-2)
	if tool.failed {
		if errorText := fileChangeErrorText(tool); errorText != "" {
			if len(bodyLines) > 0 {
				bodyLines = append(bodyLines, diffview.RenderedLine{Kind: diffview.LinePlain, Text: ""})
			}
			bodyLines = append(bodyLines, diffview.RenderedLine{Kind: diffview.LineMeta, Text: errorText})
		}
	}

	return toolRenderGroup{
		toolStart:    idx,
		toolEnd:      idx,
		changeIndex:  -1,
		label:        file.Header(),
		labelParts:   diffLabelParts(file),
		runningLabel: runningLabel,
		body:         diffview.RenderedText(bodyLines),
		bodyLines:    bodyLines,
		expanded:     block.expanded || tool.expanded,
		active:       !tool.done,
		failed:       tool.failed,
	}
}

func (m model) buildApplyPatchToolGroups(block assistantBlock, idx int) []toolRenderGroup {
	tool := block.tools[idx]
	summary := applyPatchSummary(tool)
	if len(summary.Files) == 0 {
		label := "Applied patch"
		if tool.failed {
			label = "Apply patch failed"
		}
		return []toolRenderGroup{{
			toolStart:    idx,
			toolEnd:      idx,
			changeIndex:  -1,
			label:        label,
			runningLabel: "Applying patch",
			body:         joinTools([]toolCall{tool}),
			wrapBody:     true,
			expanded:     block.expanded || tool.expanded,
			active:       !tool.done,
			failed:       tool.failed,
		}}
	}

	groups := make([]toolRenderGroup, 0, len(summary.Files))
	for changeIdx, file := range summary.Files {
		bodyLines := diffview.RenderFileBodyWidth(file, m.transcriptTextWidth()-2)
		body := diffview.RenderedText(bodyLines)
		wrapBody := false
		if tool.failed {
			errorText := applyPatchErrorText(tool)
			if strings.TrimSpace(errorText) != "" {
				bodyLines = append(bodyLines, diffview.RenderedLine{Kind: diffview.LinePlain, Text: ""})
				bodyLines = append(bodyLines, diffview.RenderedLine{Kind: diffview.LineMeta, Text: strings.TrimSpace(errorText)})
				body = diffview.RenderedText(bodyLines)
				wrapBody = false
			}
		}

		groups = append(groups, toolRenderGroup{
			toolStart:    idx,
			toolEnd:      idx,
			changeIndex:  changeIdx,
			label:        file.Header(),
			labelParts:   diffLabelParts(file),
			runningLabel: "Applying patch",
			body:         body,
			bodyLines:    bodyLines,
			wrapBody:     wrapBody,
			expanded:     block.expanded || tool.expanded || tool.expandedChanges[changeIdx],
			active:       !tool.done,
		})
	}

	return groups
}

func diffLabelParts(file diffview.FileDiff) []toolRenderLabelPart {
	return []toolRenderLabelPart{
		{kind: diffview.LinePlain, text: fmt.Sprintf("%s %s (", file.OperationLabel(), file.DisplayPath())},
		{kind: diffview.LineAdded, text: fmt.Sprintf("+%d", file.Added)},
		{kind: diffview.LinePlain, text: " "},
		{kind: diffview.LineRemoved, text: fmt.Sprintf("-%d", file.Removed)},
		{kind: diffview.LinePlain, text: ")"},
	}
}

func fileChangeSummary(tool toolCall) diffview.Summary {
	if tool.structured == nil {
		return diffview.Summary{}
	}

	if normalizedToolName(tool) == "file_write" {
		var meta tooltypes.FileWriteMetadata
		if !tooltypes.ExtractMetadata(tool.structured.Metadata, &meta) {
			return diffview.Summary{}
		}
		return diffview.FromFileWriteMetadata(meta)
	}

	var meta tooltypes.FileEditMetadata
	if !tooltypes.ExtractMetadata(tool.structured.Metadata, &meta) {
		return diffview.Summary{}
	}

	return diffview.FromFileEditMetadata(meta)
}

func fileChangeErrorText(tool toolCall) string {
	if tool.structured != nil && strings.TrimSpace(tool.structured.Error) != "" {
		return strings.TrimSpace(tool.structured.Error)
	}
	return strings.TrimSpace(tool.result)
}

func applyPatchSummary(tool toolCall) diffview.Summary {
	if tool.structured == nil {
		return diffview.Summary{}
	}

	var meta tooltypes.ApplyPatchMetadata
	if !tooltypes.ExtractMetadata(tool.structured.Metadata, &meta) {
		return diffview.Summary{}
	}

	return diffview.FromApplyPatchMetadata(meta)
}

func applyPatchErrorText(tool toolCall) string {
	if tool.structured != nil && strings.TrimSpace(tool.structured.Error) != "" {
		return strings.TrimSpace(tool.structured.Error)
	}
	return strings.TrimSpace(tool.result)
}

func renderDiffRenderedLines(lines []diffview.RenderedLine) string {
	rendered := make([]string, 0, len(lines))
	for _, line := range lines {
		rendered = append(rendered, renderDiffRenderedLine(line))
	}
	return strings.Join(rendered, "\n")
}

func renderDiffRenderedLine(line diffview.RenderedLine) string {
	switch line.Kind {
	case diffview.LineAdded:
		return diffAddedStyle.Render(line.Text)
	case diffview.LineRemoved:
		return diffRemovedStyle.Render(line.Text)
	default:
		return toolBodyStyle.Render(line.Text)
	}
}

func dedicatedBuiltinToolLabels(tool toolCall) (string, string) {
	switch normalizedToolName(tool) {
	case "openai_web_search", "web_search":
		return webSearchToolLabel(tool), "Searching web"
	case "web_fetch":
		return webFetchToolLabel(tool), "Fetching web page"
	case "view_image":
		return viewImageToolLabel(tool), "Viewing image"
	case "skill":
		return skillToolLabel(tool), "Loading skill"
	case reloadResourcesToolName:
		if tool.failed {
			return "Reload not requested", "Requesting reload"
		}
		return "Reload requested", "Requesting reload"
	default:
		name := normalizedToolName(tool)
		if name == "" {
			name = "tool"
		}
		return fmt.Sprintf("Ran %s", name), fmt.Sprintf("Running %s", name)
	}
}

func webSearchToolLabel(tool toolCall) string {
	if tool.structured != nil {
		var meta tooltypes.OpenAIWebSearchMetadata
		if tooltypes.ExtractMetadata(tool.structured.Metadata, &meta) {
			switch strings.ToLower(strings.TrimSpace(meta.Action)) {
			case "open_page":
				return fmt.Sprintf("Opened %s", firstNonEmpty(meta.URL, "web page"))
			case "find_in_page":
				if meta.Pattern != "" {
					return fmt.Sprintf("Searched %s for %q", firstNonEmpty(meta.URL, "web page"), meta.Pattern)
				}
				return fmt.Sprintf("Searched %s", firstNonEmpty(meta.URL, "web page"))
			case "search":
				if len(meta.Queries) > 0 {
					return fmt.Sprintf("Searched web for %q", meta.Queries[0])
				}
			}
		}
	}

	fields := toolInputFields(tool.input)
	if queries, ok := stringSliceField(fields, "queries"); ok && len(queries) > 0 {
		return fmt.Sprintf("Searched web for %q", queries[0])
	}
	if query := stringField(fields, "query"); query != "" {
		return fmt.Sprintf("Searched web for %q", query)
	}
	if url := stringField(fields, "url"); url != "" {
		return fmt.Sprintf("Opened %s", url)
	}
	return "Searched web"
}

func webFetchToolLabel(tool toolCall) string {
	if tool.structured != nil {
		var meta tooltypes.WebFetchMetadata
		if tooltypes.ExtractMetadata(tool.structured.Metadata, &meta) && strings.TrimSpace(meta.URL) != "" {
			return fmt.Sprintf("Fetched %s", meta.URL)
		}
	}
	if url := stringField(toolInputFields(tool.input), "url"); url != "" {
		return fmt.Sprintf("Fetched %s", url)
	}
	return "Fetched web page"
}

func viewImageToolLabel(tool toolCall) string {
	if tool.structured != nil {
		var meta tooltypes.ViewImageMetadata
		if tooltypes.ExtractMetadata(tool.structured.Metadata, &meta) && strings.TrimSpace(meta.Path) != "" {
			return fmt.Sprintf("Viewed image %s", meta.Path)
		}
	}
	if path := stringField(toolInputFields(tool.input), "path"); path != "" {
		return fmt.Sprintf("Viewed image %s", path)
	}
	if tool.structured != nil {
		for _, attachment := range tool.structured.Attachments {
			if attachment.Type == "image" && strings.TrimSpace(attachment.Filename) != "" {
				return fmt.Sprintf("Viewed image %s", attachment.Filename)
			}
		}
	}
	return "Viewed image"
}

func skillToolLabel(tool toolCall) string {
	if tool.structured != nil {
		var meta tooltypes.SkillMetadata
		if tooltypes.ExtractMetadata(tool.structured.Metadata, &meta) && strings.TrimSpace(meta.SkillName) != "" {
			return fmt.Sprintf("Loaded skill %s", meta.SkillName)
		}
	}
	if skillName := stringField(toolInputFields(tool.input), "skill_name"); skillName != "" {
		return fmt.Sprintf("Loaded skill %s", skillName)
	}
	if skillName := stringField(toolInputFields(tool.input), "skillName"); skillName != "" {
		return fmt.Sprintf("Loaded skill %s", skillName)
	}
	return "Loaded skill"
}

func isExtensionPresentationTool(tool toolCall) bool {
	_, _, ok := tooltypes.ExtractExtensionToolPresentation(tool.structured)
	return ok
}

func isFallbackAggregateTool(tool toolCall) bool {
	return toolOutcome(tool) == "" && !isClockTool(tool) &&
		normalizedToolName(tool) != "browser" &&
		normalizedToolName(tool) != "code_execute" &&
		!isBashTool(tool) &&
		!isApplyPatchTool(tool) &&
		!isFileChangeTool(tool) &&
		!isTaskRunTool(tool) &&
		!isDedicatedBuiltinTool(tool) &&
		!isExtensionPresentationTool(tool) &&
		!isImageAttachmentTool(tool)
}

func isBashTool(tool toolCall) bool {
	return normalizedToolName(tool) == "bash"
}

func isApplyPatchTool(tool toolCall) bool {
	return normalizedToolName(tool) == "apply_patch"
}

func isFileChangeTool(tool toolCall) bool {
	name := normalizedToolName(tool)
	return name == "file_edit" || name == "file_write"
}

func isTaskRunTool(tool toolCall) bool {
	_, _, ok := tooltypes.ExtractTaskRunSnapshot(tool.structured)
	return ok
}

// reloadResourcesToolName is the host-owned tool that queues a resource reload.
// Its outcome is shown separately as a transcript marker.
const reloadResourcesToolName = "reload_resources"

// reloadResourcesToolBody explains a reload request instead of showing the
// generic structured result, which carries no output for this tool.
func reloadResourcesToolBody(tool toolCall) string {
	if !tool.done {
		return ""
	}
	if tool.failed {
		if tool.structured != nil && strings.TrimSpace(tool.structured.Error) != "" {
			return strings.TrimSpace(tool.structured.Error)
		}
		return strings.TrimSpace(tool.result)
	}
	return "Resources reload after the current tool batch."
}

func isDedicatedBuiltinTool(tool toolCall) bool {
	switch normalizedToolName(tool) {
	case "openai_web_search", "web_search", "web_fetch", "view_image", "skill", reloadResourcesToolName:
		return true
	default:
		return false
	}
}

func normalizedToolName(tool toolCall) string {
	if tool.structured != nil {
		if tool.structured.Metadata != nil {
			if metadataType := strings.TrimSpace(tool.structured.Metadata.ToolType()); metadataType != "" {
				return strings.ToLower(metadataType)
			}
		}
		if name := strings.TrimSpace(tool.structured.ToolName); name != "" {
			return strings.ToLower(name)
		}
	}
	return strings.ToLower(strings.TrimSpace(tool.name))
}

func anyExpandedTool(tools []toolCall) bool {
	for _, tool := range tools {
		if tool.expanded {
			return true
		}
	}
	return false
}

func anyFailedTool(tools []toolCall) bool {
	for _, tool := range tools {
		if tool.failed {
			return true
		}
	}
	return false
}

func hasActiveToolRange(tools []toolCall) bool {
	for _, tool := range tools {
		if !tool.done {
			return true
		}
	}
	return false
}

func pluralize(count int, singular, plural string) string {
	if count == 1 {
		return singular
	}
	return plural
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func toolInputFields(input string) map[string]any {
	var fields map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(input)), &fields); err != nil {
		return nil
	}
	return fields
}

func stringField(fields map[string]any, key string) string {
	if len(fields) == 0 {
		return ""
	}
	value, _ := fields[key].(string)
	return strings.TrimSpace(value)
}

func stringSliceField(fields map[string]any, key string) ([]string, bool) {
	if len(fields) == 0 {
		return nil, false
	}
	value, ok := fields[key]
	if !ok {
		return nil, false
	}

	switch typed := value.(type) {
	case []string:
		return typed, true
	case []any:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				items = append(items, strings.TrimSpace(text))
			}
		}
		return items, len(items) > 0
	default:
		return nil, false
	}
}
