package conversations

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

// StreamableMessage represents a normalized entry from a persisted conversation.
type StreamableMessage struct {
	// Display identities and coding-message positions from the Web transcript.
	ID     string `json:"id,omitempty"`
	Anchor *int   `json:"anchor,omitempty"`
	// ExtensionID is trusted host attribution for visible extension input.
	ExtensionID string `json:"extensionId,omitempty"`

	ResourceReloadID string                     `json:"resourceReloadId,omitempty"`
	Compaction       *llmtypes.CompactionMarker `json:"compaction,omitempty"`
	Kind             string                     `json:"kind"`                 // "text", "tool-use", "tool-result", "thinking"
	Role             string                     `json:"role"`                 // "user", "assistant", "system"
	Content          string                     `json:"content,omitempty"`    // Text content
	RawItem          json.RawMessage            `json:"rawItem,omitempty"`    // Original provider item when needed for rich content
	ToolName         string                     `json:"toolName,omitempty"`   // For tool use/result
	ToolCallID       string                     `json:"toolCallId,omitempty"` // For matching tool results
	Input            string                     `json:"input,omitempty"`      // For tool use (JSON string)
	ToolOutput       string                     `json:"toolOutput,omitempty"` // Display output retained alongside structured results
}

const (
	DefaultMaxToolResultCharacters = 2000
	DefaultMaxToolResultBytes      = 100 * 1024
	ToolResultTruncationMarker     = "\n[ ... omitted remaining lines to make summarizing use less tokens ... ]"
)

var truncatableToolResultFields = []string{"text", "diff", "output"}

// MarkdownOptions controls markdown rendering for conversation messages.
type MarkdownOptions struct {
	TruncateToolResults bool
	MaxToolResultChars  int
	MaxToolResultBytes  int
	ExcludeThinking     bool
}

// RenderHeaderMarkdown renders a saved conversation's metadata and usage as Markdown.
func RenderHeaderMarkdown(record convtypes.ConversationRecord) string {
	platform, apiMode := ProviderMetadata(record.Provider, record.Metadata)
	var output strings.Builder

	output.WriteString("# Conversation\n\n")
	output.WriteString("## Info\n\n")
	fmt.Fprintf(&output, "- **ID:** %s\n", inlineMarkdownCode(record.ID))
	fmt.Fprintf(&output, "- **Provider:** %s\n", ProviderDisplayName(record.Provider))
	if platform != "" {
		fmt.Fprintf(&output, "- **Platform:** %s\n", inlineMarkdownCode(platform))
	}
	if apiMode != "" {
		fmt.Fprintf(&output, "- **API Mode:** %s\n", inlineMarkdownCode(apiMode))
	}
	fmt.Fprintf(&output, "- **Created:** %s\n", inlineMarkdownCode(record.CreatedAt.Format(time.RFC3339)))
	fmt.Fprintf(&output, "- **Updated:** %s\n", inlineMarkdownCode(record.UpdatedAt.Format(time.RFC3339)))
	if record.Summary != "" {
		fmt.Fprintf(&output, "- **Summary:** %s\n", strings.ReplaceAll(record.Summary, "\n", " "))
	}

	usage := record.Usage
	output.WriteString("\n## Usage\n\n")
	fmt.Fprintf(&output, "- **Input Tokens:** %d\n", usage.InputTokens)
	fmt.Fprintf(&output, "- **Output Tokens:** %d\n", usage.OutputTokens)
	if usage.CacheReadInputTokens > 0 || usage.CacheCreationInputTokens > 0 {
		fmt.Fprintf(&output, "- **Cache Read:** %d\n", usage.CacheReadInputTokens)
		fmt.Fprintf(&output, "- **Cache Creation:** %d\n", usage.CacheCreationInputTokens)
	}
	fmt.Fprintf(&output, "- **Total Cost:** $%.4f\n", usage.TotalCost())
	if usage.MaxContextWindow > 0 {
		fmt.Fprintf(&output, "- **Context Window:** %d / %d\n", usage.CurrentContextWindow, usage.MaxContextWindow)
	}

	return output.String()
}

func normalizeProviderMetadataString(value any) string {
	strValue, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(strings.ToLower(strValue))
}

// ProviderMetadata returns normalized platform and API mode values for a saved provider.
func ProviderMetadata(provider string, metadata map[string]any) (string, string) {
	normalizedProvider := strings.TrimSpace(strings.ToLower(provider))

	platform := ""
	apiMode := ""
	if metadata != nil {
		if platformValue, exists := metadata["platform"]; exists {
			platform = normalizeProviderMetadataString(platformValue)
		}
		if modeValue, exists := metadata["api_mode"]; exists {
			apiMode = normalizeProviderMetadataString(modeValue)
		}
	}

	switch apiMode {
	case "chat", "chatcompletions":
		apiMode = "chat_completions"
	}

	if normalizedProvider == "openai-responses" && apiMode == "" {
		apiMode = "responses"
	}

	return platform, apiMode
}

// ProviderDisplayName returns the display label for a saved provider.
func ProviderDisplayName(provider string) string {
	switch strings.TrimSpace(strings.ToLower(provider)) {
	case "anthropic":
		return "Anthropic"
	case "openai", "openai-responses":
		return "OpenAI"
	case "google":
		return "Google"
	default:
		return provider
	}
}

// RenderMarkdown converts conversation entries into markdown.
func RenderMarkdown(
	messages []StreamableMessage,
	toolResults map[string]tooltypes.StructuredToolResult,
	opts MarkdownOptions,
) string {
	var output strings.Builder
	output.WriteString("## Messages\n\n")

	opts = normalizeMarkdownOptions(opts)
	registry := renderers.NewRendererRegistry()
	consumedResults := make(map[int]struct{})
	renderedMessages := 0

	for i, msg := range messages {
		if opts.ExcludeThinking && msg.Kind == "thinking" {
			continue
		}

		if _, consumed := consumedResults[i]; consumed {
			continue
		}

		if renderedMessages > 0 {
			output.WriteString("\n")
		}

		if IsResourceReloadDisplayKind(msg.Kind) {
			label := strings.TrimSpace(msg.Content)
			if label == "" {
				label = "Resources reloaded"
			}
			output.WriteString("### " + label + "\n")
			renderedMessages++
			continue
		}

		if msg.Kind == "context-compacted" && msg.Compaction != nil {
			if msg.Compaction.Summary == "" {
				output.WriteString("### Context compacted\n")
			} else {
				output.WriteString("<details>\n<summary>Context compacted</summary>\n\n")
				output.WriteString(msg.Compaction.Summary)
				output.WriteString("\n\n</details>\n")
			}
			renderedMessages++
			continue
		}

		if msg.Kind == "tool-use" {
			resultIndex, resultMsg, hasResult := findMatchingToolResult(messages, i, consumedResults)
			fmt.Fprintf(&output, "### %s\n\n", markdownRoleHeading(msg.Role, "tool-invocation"))
			output.WriteString(renderToolInvocationMarkdown(msg, resultMsg, hasResult, toolResults, registry, opts))
			if hasResult {
				consumedResults[resultIndex] = struct{}{}
			}
			renderedMessages++
			continue
		}

		heading := markdownRoleHeading(msg.Role, msg.Kind)
		if msg.ExtensionID != "" {
			heading = "Extension: " + inlineMarkdownCode(msg.ExtensionID)
		}
		fmt.Fprintf(&output, "### %s\n\n", heading)

		switch msg.Kind {
		case "text":
			output.WriteString(renderTextBlockMarkdown(msg))
		case "thinking":
			output.WriteString("<details>\n<summary>Thinking</summary>\n\n")
			output.WriteString(markdownCodeFence("text", msg.Content))
			output.WriteString("\n\n</details>")
		case "tool-result":
			output.WriteString(renderToolResultMarkdown(msg, toolResults, registry, opts))
		default:
			output.WriteString(renderTextBlockMarkdown(msg))
		}

		renderedMessages++
	}

	if renderedMessages == 0 {
		output.WriteString("_No messages._\n")
	}

	return strings.TrimRight(output.String(), "\n") + "\n"
}

func markdownRoleHeading(role string, kind string) string {
	base := "Message"
	switch role {
	case "user":
		base = "User"
	case "assistant":
		base = "Assistant"
	case "system":
		base = "System"
	default:
		if role != "" {
			base = strings.ToUpper(role[:1]) + role[1:]
		}
	}

	switch kind {
	case "thinking":
		return base + " · Thinking"
	case "tool-invocation":
		return base + " · Tool"
	case "tool-use":
		return base + " · Tool Call"
	case "tool-result":
		return base + " · Tool Result"
	default:
		return base
	}
}

// MessageText returns a text message's content, preferring a provider raw
// item's text parts the way Markdown export does.
func MessageText(msg StreamableMessage) string {
	if rendered := renderOpenAIResponsesRawItemMarkdown(msg.RawItem); strings.TrimSpace(rendered) != "" {
		return rendered
	}
	return msg.Content
}

func renderTextBlockMarkdown(msg StreamableMessage) string {
	if rendered := renderOpenAIResponsesRawItemMarkdown(msg.RawItem); strings.TrimSpace(rendered) != "" {
		return rendered
	}

	trimmed := strings.TrimSpace(msg.Content)
	if trimmed == "" {
		return "_Empty message._"
	}
	return msg.Content
}

func renderOpenAIResponsesRawItemMarkdown(rawItem json.RawMessage) string {
	if len(rawItem) == 0 {
		return ""
	}

	var rawMessage struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(rawItem, &rawMessage); err != nil || len(rawMessage.Content) == 0 {
		return ""
	}

	var textContent string
	if err := json.Unmarshal(rawMessage.Content, &textContent); err == nil {
		return textContent
	}

	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text,omitempty"`
		ImageURL string `json:"image_url,omitempty"`
	}
	if err := json.Unmarshal(rawMessage.Content, &parts); err != nil {
		return ""
	}

	renderedParts := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case "input_text", "output_text":
			if strings.TrimSpace(part.Text) != "" {
				renderedParts = append(renderedParts, part.Text)
			}
		case "input_image":
			if imageMarkdown := renderInputImageMarkdown(part.ImageURL); imageMarkdown != "" {
				renderedParts = append(renderedParts, imageMarkdown)
			}
		}
	}

	return strings.Join(renderedParts, "\n\n")
}

func renderInputImageMarkdown(imageURL string) string {
	if imageURL == "" {
		return ""
	}

	if strings.HasPrefix(imageURL, "data:") {
		mediaType := mediaTypeFromDataURL(imageURL)
		if mediaType == "" {
			return "_Inline image input._"
		}
		return fmt.Sprintf("_Inline image input (%s)._", mediaType)
	}

	return fmt.Sprintf("Image input: <%s>", imageURL)
}

func mediaTypeFromDataURL(dataURL string) string {
	if !strings.HasPrefix(dataURL, "data:") {
		return ""
	}

	trimmedDataURL := strings.TrimPrefix(dataURL, "data:")
	metadata := cutBefore(trimmedDataURL, ",")
	if metadata == trimmedDataURL {
		return ""
	}

	return cutBefore(metadata, ";")
}

func renderToolInvocationMarkdown(
	toolUse StreamableMessage,
	toolResult StreamableMessage,
	hasResult bool,
	toolResults map[string]tooltypes.StructuredToolResult,
	registry *renderers.RendererRegistry,
	opts MarkdownOptions,
) string {
	var output strings.Builder
	toolName := toolUse.ToolName
	if toolName == "" && hasResult {
		toolName = inferToolNameFromResult(toolResult, toolResults)
	}

	if toolName != "" {
		fmt.Fprintf(&output, "- **Tool:** %s\n", inlineMarkdownCode(toolName))
	}
	if toolUse.ToolCallID != "" {
		fmt.Fprintf(&output, "- **Call ID:** %s\n", inlineMarkdownCode(toolUse.ToolCallID))
	}

	renderedInput := registry.RenderToolUseMarkdown(toolUse.ToolName, toolUse.Input)
	if strings.TrimSpace(renderedInput) != "" {
		output.WriteString("\n")
		output.WriteString(renderedInput)
	}

	if hasResult {
		resultBody := renderMergedToolResultMarkdown(toolResult, toolResults, registry, opts)
		if strings.TrimSpace(resultBody) != "" {
			output.WriteString("\n\n**Result**\n\n")
			output.WriteString(resultBody)
		}
	}

	return strings.TrimSpace(output.String())
}

func renderMergedToolResultMarkdown(
	toolResult StreamableMessage,
	toolResults map[string]tooltypes.StructuredToolResult,
	registry *renderers.RendererRegistry,
	opts MarkdownOptions,
) string {
	structuredResult, ok := lookupStructuredToolResult(toolResult, toolResults)
	if !ok {
		return renderRawToolPayloadMarkdown(toolResult.Content, opts)
	}

	structuredResult, hardCappedPayload, hardCapped := prepareStructuredToolResultForMarkdown(structuredResult, opts)
	if hardCapped {
		return renderToolPayloadValueMarkdown(hardCappedPayload)
	}

	return registry.RenderMergedMarkdown(structuredResult)
}

func findMatchingToolResult(
	messages []StreamableMessage,
	toolUseIndex int,
	consumedResults map[int]struct{},
) (int, StreamableMessage, bool) {
	toolUse := messages[toolUseIndex]
	for i := toolUseIndex + 1; i < len(messages); i++ {
		if _, consumed := consumedResults[i]; consumed {
			continue
		}
		candidate := messages[i]
		if candidate.Kind != "tool-result" {
			continue
		}
		if toolUse.ToolCallID != "" && candidate.ToolCallID == toolUse.ToolCallID {
			return i, candidate, true
		}
		if toolUse.ToolCallID == "" && toolUse.ToolName != "" && candidate.ToolName == toolUse.ToolName {
			return i, candidate, true
		}
	}

	return -1, StreamableMessage{}, false
}

func renderToolResultMarkdown(
	msg StreamableMessage,
	toolResults map[string]tooltypes.StructuredToolResult,
	registry *renderers.RendererRegistry,
	opts MarkdownOptions,
) string {
	var output strings.Builder
	toolName := msg.ToolName
	if toolName == "" {
		toolName = inferToolNameFromResult(msg, toolResults)
	}
	if toolName != "" {
		fmt.Fprintf(&output, "- **Tool:** %s\n", inlineMarkdownCode(toolName))
	}
	if msg.ToolCallID != "" {
		fmt.Fprintf(&output, "- **Call ID:** %s\n", inlineMarkdownCode(msg.ToolCallID))
	}

	if structuredResult, ok := lookupStructuredToolResult(msg, toolResults); ok {
		structuredResult, hardCappedPayload, hardCapped := prepareStructuredToolResultForMarkdown(structuredResult, opts)
		output.WriteString("\n")
		if hardCapped {
			output.WriteString(renderToolPayloadValueMarkdown(hardCappedPayload))
			return strings.TrimSpace(output.String())
		}
		output.WriteString(registry.RenderMarkdown(structuredResult))
		return strings.TrimSpace(output.String())
	}

	if rawPayload := renderRawToolPayloadMarkdown(msg.Content, opts); rawPayload != "" {
		output.WriteString("\n")
		output.WriteString(rawPayload)
	}

	return strings.TrimSpace(output.String())
}

func normalizeMarkdownOptions(opts MarkdownOptions) MarkdownOptions {
	if opts.MaxToolResultChars <= 0 {
		opts.MaxToolResultChars = DefaultMaxToolResultCharacters
	}
	if opts.MaxToolResultBytes <= 0 {
		opts.MaxToolResultBytes = DefaultMaxToolResultBytes
	}
	return opts
}

func prepareStructuredToolResultForMarkdown(
	result tooltypes.StructuredToolResult,
	opts MarkdownOptions,
) (tooltypes.StructuredToolResult, any, bool) {
	rawResult, err := structuredToolResultToMap(result)
	if err != nil {
		return result, nil, false
	}

	if errorText, ok := rawResult["error"].(string); ok {
		rawResult["error"] = truncateToolPayloadString(errorText, opts.MaxToolResultChars)
	}

	if metadata, ok := rawResult["metadata"]; ok {
		processedMetadata, hardCapped := prepareToolPayloadForMarkdown(metadata, opts)
		if hardCapped {
			return tooltypes.StructuredToolResult{}, processedMetadata, true
		}
		rawResult["metadata"] = processedMetadata
	}

	truncatedResult, err := structuredToolResultFromMap(rawResult)
	if err != nil {
		return result, nil, false
	}

	return truncatedResult, nil, false
}

func structuredToolResultToMap(result tooltypes.StructuredToolResult) (map[string]any, error) {
	data, err := result.MarshalJSON()
	if err != nil {
		return nil, err
	}

	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}

	return raw, nil
}

func structuredToolResultFromMap(raw map[string]any) (tooltypes.StructuredToolResult, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return tooltypes.StructuredToolResult{}, err
	}

	var result tooltypes.StructuredToolResult
	if err := result.UnmarshalJSON(data); err != nil {
		return tooltypes.StructuredToolResult{}, err
	}

	return result, nil
}

func renderRawToolPayloadMarkdown(content string, opts MarkdownOptions) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return ""
	}

	var payload any
	if json.Unmarshal([]byte(trimmed), &payload) == nil {
		processedPayload, _ := prepareToolPayloadForMarkdown(payload, opts)
		return renderToolPayloadValueMarkdown(processedPayload)
	}

	processedPayload, _ := prepareToolPayloadForMarkdown(trimmed, opts)
	if processedText, ok := processedPayload.(string); ok {
		return markdownCodeFence("text", processedText)
	}
	return renderToolPayloadValueMarkdown(processedPayload)
}

func renderToolPayloadValueMarkdown(value any) string {
	if text, ok := value.(string); ok {
		return markdownCodeFence("text", text)
	}

	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return markdownCodeFence("text", fmt.Sprintf("%v", value))
	}

	return markdownCodeFence("json", string(encoded))
}

func prepareToolPayloadForMarkdown(value any, opts MarkdownOptions) (any, bool) {
	processed := filterTopLevelToolPayloadImages(value)
	if opts.TruncateToolResults {
		processed = truncateToolPayloadValue(processed, opts.MaxToolResultChars)
	}

	byteLen := toolPayloadByteLength(processed)
	if byteLen <= opts.MaxToolResultBytes {
		return processed, false
	}

	return toolPayloadByteLimitPlaceholder(processed, byteLen, opts.MaxToolResultBytes), true
}

func filterTopLevelToolPayloadImages(value any) any {
	items, ok := value.([]any)
	if !ok {
		return value
	}

	filtered := make([]any, 0, len(items))
	for _, item := range items {
		if isToolPayloadImage(item) {
			continue
		}
		filtered = append(filtered, item)
	}

	return filtered
}

func isToolPayloadImage(value any) bool {
	object, ok := value.(map[string]any)
	if !ok {
		return false
	}

	itemType, ok := object["type"].(string)
	return ok && itemType == "image"
}

func truncateToolPayloadValue(value any, maxChars int) any {
	switch v := value.(type) {
	case string:
		return truncateToolPayloadString(v, maxChars)
	case []any:
		return truncateToolPayloadArray(v, maxChars)
	case map[string]any:
		return truncateToolPayloadObject(v, maxChars)
	default:
		return value
	}
}

func truncateToolPayloadArray(items []any, maxChars int) []any {
	totalLength := 0
	truncated := make([]any, 0, len(items))

	for _, item := range items {
		candidate := item
		switch v := item.(type) {
		case string:
			candidate = truncateToolPayloadString(v, maxChars)
		case map[string]any:
			candidate = truncateToolPayloadObject(v, maxChars)
		}

		candidateLength := toolPayloadSerializedLength(candidate)
		originalLength := toolPayloadSerializedLength(item)
		if totalLength+candidateLength > maxChars {
			if totalLength == 0 && originalLength > candidateLength {
				truncated = append(truncated, candidate)
			} else {
				truncated = append(truncated, ToolResultTruncationMarker)
			}
			break
		}

		totalLength += candidateLength
		truncated = append(truncated, candidate)
	}

	return truncated
}

func truncateToolPayloadObject(object map[string]any, maxChars int) map[string]any {
	cloned := make(map[string]any, len(object))
	for key, value := range object {
		cloned[key] = value
	}

	for _, field := range truncatableToolResultFields {
		if fieldValue, ok := cloned[field].(string); ok {
			cloned[field] = truncateToolPayloadString(fieldValue, maxChars)
		}
	}

	return cloned
}

func truncateToolPayloadString(value string, maxChars int) string {
	if maxChars <= 0 || len(value) <= maxChars {
		return value
	}
	return value[:maxChars] + ToolResultTruncationMarker
}

func toolPayloadSerializedLength(value any) int {
	switch v := value.(type) {
	case string:
		return len(v)
	default:
		return len(toolPayloadJSON(value))
	}
}

func toolPayloadByteLength(value any) int {
	return len(toolPayloadJSON(value))
}

func toolPayloadJSON(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		return []byte(fmt.Sprintf("%v", value))
	}
	return data
}

func toolPayloadByteLimitPlaceholder(value any, actualBytes int, maxBytes int) any {
	message := fmt.Sprintf(
		"[Tool result truncated: %dKB exceeds limit of %dKB. Please refine the query.]",
		int(math.Round(float64(actualBytes)/1024)),
		int(math.Round(float64(maxBytes)/1024)),
	)

	if _, ok := value.([]any); ok {
		return []any{message}
	}

	return message
}

func lookupStructuredToolResult(msg StreamableMessage, toolResults map[string]tooltypes.StructuredToolResult) (tooltypes.StructuredToolResult, bool) {
	if msg.ToolCallID != "" {
		if result, ok := toolResults[msg.ToolCallID]; ok {
			return result, true
		}
	}
	if msg.ToolName != "" {
		if result, ok := toolResults[msg.ToolName]; ok {
			return result, true
		}
	}
	return tooltypes.StructuredToolResult{}, false
}

func inferToolNameFromResult(msg StreamableMessage, toolResults map[string]tooltypes.StructuredToolResult) string {
	if result, ok := lookupStructuredToolResult(msg, toolResults); ok {
		return result.ToolName
	}
	return msg.ToolName
}

func markdownCodeFence(language string, content string) string {
	return renderers.FencedCodeBlock(language, content)
}

func inlineMarkdownCode(value string) string {
	if strings.Contains(value, "`") {
		return fmt.Sprintf("``%s``", value)
	}
	return fmt.Sprintf("`%s`", value)
}

func cutBefore(value string, sep string) string {
	if idx := strings.Index(value, sep); idx >= 0 {
		return value[:idx]
	}
	return value
}
