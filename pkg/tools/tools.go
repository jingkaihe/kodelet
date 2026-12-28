// Package tools provides the core tool execution framework for Kodelet.
// It defines the available tools, manages tool registration, and handles
// tool execution with proper validation, tracing, and error handling.
package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/invopop/jsonschema"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/telemetry"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// GenerateSchema generates a JSON schema for the given type
func GenerateSchema[T any]() *jsonschema.Schema {
	reflector := jsonschema.Reflector{
		AllowAdditionalProperties: false,
		DoNotReference:            true,
	}
	var v T

	return reflector.Reflect(v)
}

// toolRegistry holds all available tools mapped by their names
var toolRegistry = map[string]tooltypes.Tool{
	"code_execute": &CodeExecuteTool{},
	"bash":         &BashTool{},
	"apply_patch":  &ApplyPatchTool{},
	"file_read":    &FileReadTool{},
	"file_write":   &FileWriteTool{},
	"file_edit":    &FileEditTool{},
	"grep_tool":    &GrepTool{},
	"glob_tool":    &GlobTool{},
	"web_fetch":    &WebFetchTool{},
	"view_image":   NewViewImageTool("", ""),
	"skill":        NewSkillTool(nil, false, false),

	ClockNowToolName:   clockNowTool{},
	ClockSleepToolName: clockSleepTool{},
}

var virtualToolNames = []string{
	"openai_web_search",
	"anthropic_web_search",
}

// VirtualToolNames returns tool names that are exposed directly by providers
// rather than through the executable tool registry.
func VirtualToolNames() []string {
	return append([]string(nil), virtualToolNames...)
}

// NoToolsMarker is a special value indicating no tools should be enabled
const NoToolsMarker = "none"

// metaTools are enabled by default for basic navigation unless feature toggles disable them.
var metaTools = []string{
	"grep_tool",
	"glob_tool",
}

// defaultMainTools are the default tools for main agent
var defaultMainTools = []string{
	"bash",
	"file_write",
	"file_edit",
	"grep_tool",
	"glob_tool",
	"web_fetch",
	"view_image",
	"skill",
	ClockNowToolName,
	ClockSleepToolName,
}

func isClockTool(tool tooltypes.Tool) bool {
	name := tool.Name()
	return name == ClockNowToolName || name == ClockSleepToolName
}

// BuiltinToolNames returns the executable built-in tool names in name order.
// Provider-native virtual tools are excluded.
func BuiltinToolNames() []string {
	names := make([]string, 0, len(toolRegistry))
	for name := range toolRegistry {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// getAvailableToolNames returns a list of all available tool names
func getAvailableToolNames() []string {
	var tools []string
	for toolName := range toolRegistry {
		tools = append(tools, toolName)
	}
	tools = append(tools, virtualToolNames...)
	return tools
}

// ValidateTools validates that all tool names are available
func ValidateTools(toolNames []string) error {
	var unknownTools []string
	for _, toolName := range toolNames {
		if _, exists := toolRegistry[toolName]; exists {
			continue
		}
		if isVirtualToolName(toolName) {
			continue
		}
		if _, exists := toolRegistry[toolName]; !exists {
			unknownTools = append(unknownTools, toolName)
		}
	}

	if len(unknownTools) > 0 {
		availableTools := getAvailableToolNames()
		if len(unknownTools) == 1 {
			return errors.Errorf("unknown tool: %s\nAvailable tools: %s", unknownTools[0], strings.Join(availableTools, ", "))
		}
		return errors.Errorf("unknown tools: %s\nAvailable tools: %s", strings.Join(unknownTools, ", "), strings.Join(availableTools, ", "))
	}
	return nil
}

func isVirtualToolName(toolName string) bool {
	for _, virtualToolName := range virtualToolNames {
		if toolName == virtualToolName {
			return true
		}
	}
	return false
}

func metaToolsWithOptions(enableFSSearchTools bool) []string {
	if enableFSSearchTools {
		return metaTools
	}

	return filterOutFSSearchTools(metaTools)
}

// GetToolsFromNames returns a list of tools from the given tool names
func GetToolsFromNames(toolNames []string) []tooltypes.Tool {
	return getToolsFromNamesWithOptions(toolNames, false)
}

func getToolsFromNamesWithOptions(toolNames []string, enableFSSearchTools bool) []tooltypes.Tool {
	return getToolsFromNamesWithMetaTools(toolNames, metaToolsWithOptions(enableFSSearchTools))
}

func getToolsFromNamesWithMetaTools(toolNames []string, metaTools []string) []tooltypes.Tool {
	if len(toolNames) == 0 {
		return nil
	}

	toolSet := make(map[string]bool)
	var orderedToolNames []string

	// Always include meta tools first
	for _, metaTool := range metaTools {
		if !toolSet[metaTool] {
			toolSet[metaTool] = true
			orderedToolNames = append(orderedToolNames, metaTool)
		}
	}

	// Add requested tools in the order provided
	for _, toolName := range toolNames {
		if !toolSet[toolName] {
			toolSet[toolName] = true
			orderedToolNames = append(orderedToolNames, toolName)
		}
	}

	// Convert ordered names to tools
	var tools []tooltypes.Tool
	for _, toolName := range orderedToolNames {
		if tool, exists := toolRegistry[toolName]; exists {
			tools = append(tools, tool)
		}
	}

	return tools
}

func filterOutFSSearchTools(toolNames []string) []string {
	filtered := make([]string, 0, len(toolNames))
	for _, toolName := range toolNames {
		if toolName != "grep_tool" && toolName != "glob_tool" {
			filtered = append(filtered, toolName)
		}
	}
	return filtered
}

// GetMainTools returns the main tools available for the agent
func GetMainTools(ctx context.Context, allowedTools []string) []tooltypes.Tool {
	return GetMainToolsWithOptions(ctx, allowedTools, false)
}

// GetMainToolsWithOptions returns the main tools available for the agent with feature toggles applied.
func GetMainToolsWithOptions(ctx context.Context, allowedTools []string, enableFSSearchTools bool) []tooltypes.Tool {
	explicitAllowlist := len(allowedTools) > 0
	if !enableFSSearchTools {
		allowedTools = filterOutFSSearchTools(allowedTools)
	}
	if len(allowedTools) == 1 && allowedTools[0] == NoToolsMarker {
		return nil
	}

	if len(allowedTools) == 0 {
		if !explicitAllowlist {
			allowedTools = append([]string{}, defaultMainTools...)
		}
	}
	if !enableFSSearchTools {
		allowedTools = filterOutFSSearchTools(allowedTools)
	}

	if err := ValidateTools(allowedTools); err != nil {
		logger.G(ctx).WithError(err).Warn("Invalid or externally provided main agent tool names will be ignored by the built-in tool resolver")
		filtered := make([]string, 0, len(allowedTools))
		for _, name := range allowedTools {
			if _, exists := toolRegistry[name]; exists || isVirtualToolName(name) {
				filtered = append(filtered, name)
			}
		}
		allowedTools = filtered
	}

	return getToolsFromNamesWithOptions(allowedTools, enableFSSearchTools)
}

var tracer = telemetry.Tracer("kodelet.tools")

// RunTool executes a tool by name with the given parameters
func RunTool(ctx context.Context, state tooltypes.State, toolName string, parameters string) tooltypes.ToolResult {
	return RunToolWithUpdates(ctx, state, toolName, parameters, nil)
}

// RunToolWithUpdates executes a tool and forwards transient result snapshots
// when the selected tool implements tooltypes.StreamingTool.
func RunToolWithUpdates(
	ctx context.Context,
	state tooltypes.State,
	toolName string,
	parameters string,
	onUpdate tooltypes.ToolUpdateCallback,
) tooltypes.ToolResult {
	tool, err := findTool(toolName, state)
	if err != nil {
		return tooltypes.BaseToolResult{
			Error:          errors.Wrap(err, "failed to find tool").Error(),
			FailureKind:    "blocked",
			FailureOutcome: "not_started",
		}
	}
	return RunToolImplementationWithUpdates(ctx, state, tool, parameters, onUpdate)
}

// RunToolImplementationWithUpdates validates and executes a specific tool implementation.
func RunToolImplementationWithUpdates(
	ctx context.Context,
	state tooltypes.State,
	tool tooltypes.Tool,
	parameters string,
	onUpdate tooltypes.ToolUpdateCallback,
) tooltypes.ToolResult {
	if tool == nil {
		return tooltypes.BaseToolResult{
			Error:          "tool implementation is required",
			FailureKind:    "blocked",
			FailureOutcome: "not_started",
		}
	}

	var kvs []attribute.KeyValue
	if telemetry.ContentEnabled() {
		var err error
		kvs, err = tool.TracingKVs(parameters)
		if err != nil {
			logger.G(ctx).WithError(err).Error("failed to get tracing kvs")
		}
	}
	kvs = append(kvs, attribute.String("gen_ai.tool.name", tool.Name()))

	ctx, span := tracer.Start(
		ctx,
		fmt.Sprintf("tools.run_tool.%s", tool.Name()),
		trace.WithAttributes(kvs...),
	)
	defer span.End()

	err := tool.ValidateInput(state, parameters)
	if err != nil {
		telemetry.RecordSpanError(span, err)
		return tooltypes.BaseToolResult{
			Error:          err.Error(),
			FailureKind:    "invalid_input",
			FailureOutcome: "not_started",
		}
	}

	var result tooltypes.ToolResult
	if streamingTool, ok := tool.(tooltypes.StreamingTool); ok && onUpdate != nil {
		result = streamingTool.ExecuteStreaming(ctx, state, parameters, onUpdate)
	} else {
		result = tool.Execute(ctx, state, parameters)
	}
	if result == nil {
		result = tooltypes.BaseToolResult{Error: tool.Name() + " returned no result"}
	}

	if result.IsError() {
		telemetry.RecordSpanError(span, errors.New(result.GetError()))
	} else {
		span.SetStatus(codes.Ok, "")
	}

	return result
}
