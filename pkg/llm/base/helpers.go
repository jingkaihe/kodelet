package base

import (
	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/codemode"
	"github.com/jingkaihe/kodelet/pkg/logger"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

const extensionAllowedToolsMetadataKey = "allowed_tools"

// ToolAllowedForThread checks host/request restrictions and extension tool-list patches.
// Provider-native tools must use this gate because they bypass the runner tool catalog.
func ToolAllowedForThread(thread llmtypes.Thread, name string) bool {
	return toolDenialForThread(thread, name) == ""
}

func toolDenialForThread(thread llmtypes.Thread, name string) tooltypes.ToolOutcome {
	if thread == nil {
		return ""
	}
	return currentAllowedTools(thread).Denial(thread.GetConfig(), name)
}

// AvailableTools returns tools from state while handling disabled tool use and nil state.
func AvailableTools(state tooltypes.State, noToolUse bool) []tooltypes.Tool {
	if noToolUse || state == nil {
		return []tooltypes.Tool{}
	}
	return state.Tools()
}

// AvailableToolsForThread returns the tools to declare to the model this turn.
func AvailableToolsForThread(thread llmtypes.Thread, state tooltypes.State, noToolUse bool) []tooltypes.Tool {
	if noToolUse || thread == nil {
		return AvailableTools(state, noToolUse)
	}
	var available []tooltypes.Tool
	var manifest agentenv.Manifest
	if environment := EnvironmentForThread(thread); environment != nil && environment.IsOpen() {
		manifest = environment.Manifest()
		available = manifest.AvailableTools()
	} else {
		available = AvailableTools(state, false)
	}

	// Recipes can narrow permissions after the catalog is pinned. Apply the
	// same policy as execution without changing the catalog for later turns.
	config, allowed := thread.GetConfig(), currentAllowedTools(thread)
	filtered := make([]tooltypes.Tool, 0, len(available))
	for _, tool := range available {
		if tool != nil && allowed.ToolAllowed(config, tool.Name()) {
			filtered = append(filtered, tool)
		}
	}
	if config.EffectiveCodeMode() == "only" {
		return codeOnlyTools(thread, filtered, manifest)
	}
	return filtered
}

// AvailableEnvironmentToolsForThread returns tools from the run-pinned environment manifest.
func AvailableEnvironmentToolsForThread(thread llmtypes.Thread, noToolUse bool) []tooltypes.Tool {
	return AvailableToolsForThread(thread, threadState(thread), noToolUse)
}

func codeOnlyTools(thread llmtypes.Thread, available []tooltypes.Tool, manifest agentenv.Manifest) []tooltypes.Tool {
	// Advertisement is separate from authorization: the full permitted catalog
	// remains callable inside code_execute, including core tools. No fallback
	// exposes those tools directly when the parent is unavailable or denied.
	// Model-only tools, such as skill, are never script-callable, so they stay
	// declared directly whenever they are permitted.
	var advertised []tooltypes.Tool
	parentAdvertised, hidden := false, 0
	for _, tool := range available {
		switch {
		case tool.Name() == "code_execute":
			parentAdvertised = true
			// The hidden tools are listed in its description instead, so the
			// model knows every callable tool without a discovery round trip.
			advertised = append(advertised, indexedCodeExecuteTool{
				Tool:        tool,
				description: tool.Description() + "\n\n" + codemode.ToolIndex(codeIndexDefinitions(thread, available, manifest)),
			})
		case tooltypes.IsModelOnly(tool):
			advertised = append(advertised, tool)
		default:
			hidden++
		}
	}
	if !parentAdvertised && hidden > 0 {
		warnCodeModeHidesTools(thread, hidden)
	}
	return advertised
}

type codeModeHiddenWarningClaimer interface {
	claimCodeModeHiddenWarning() bool
}

// warnCodeModeHidesTools reports a turn whose tools are all hidden: code_mode
// only hides script-callable tools, but this turn's tool list (for example an
// extension's agent.init patch) excludes code_execute. Run-level allowlists that
// exclude code_execute turn code mode off instead, so only per-turn patches reach
// this. Threads that can track it warn once; others warn on every occurrence.
func warnCodeModeHidesTools(thread llmtypes.Thread, hidden int) {
	if claimer, ok := thread.(codeModeHiddenWarningClaimer); ok && !claimer.claimCodeModeHiddenWarning() {
		return
	}
	logger.L.WithField("conversation_id", thread.GetConversationID()).WithField("hidden_tools", hidden).Warn(
		"code_mode only hides every permitted tool this turn because code_execute is not in the turn's tool list; " +
			"include code_execute in the extension's agent.init tool list or use code_mode on")
}

// indexedCodeExecuteTool advertises code_execute with the turn's callable tool
// index appended to its description. Execution still uses the pinned tool.
type indexedCodeExecuteTool struct {
	tooltypes.Tool
	description string
}

func (t indexedCodeExecuteTool) Description() string { return t.description }

// RawInputSchema keeps the parent's schema exactly as it would be advertised unwrapped.
func (t indexedCodeExecuteTool) RawInputSchema() map[string]any {
	return tooltypes.JSONSchemaForTool(t.Tool)
}

// codeCallableDefinitions returns the pinned definitions a code_execute script
// may call this turn. It drives both the callable set sent with the parent and
// the tool index in its description, so the two can never disagree.
func codeCallableDefinitions(thread llmtypes.Thread, manifest agentenv.Manifest) []agentenv.ToolDefinition {
	config, allowed := thread.GetConfig(), currentAllowedTools(thread)
	var callable []agentenv.ToolDefinition
	// A script on the runner cannot call control-plane tools, and the runner
	// rejects a set that names them.
	parent, _ := manifest.ToolDefinition("code_execute")
	central := parent.Placement == agentenv.ToolPlacementControlPlane
	for _, definition := range manifest.Tools {
		// Model-only tools are declared directly and never callable from scripts.
		if definition.Name != "code_execute" && !definition.ModelOnly &&
			(central || definition.Placement != agentenv.ToolPlacementControlPlane) && allowed.ToolAllowed(config, definition.Name) {
			callable = append(callable, definition)
		}
	}
	return callable
}

// codeIndexDefinitions describes the tools listed in the code_execute
// description. With an open environment it uses the same pinned definitions as
// the callable set; otherwise it falls back to the advertised state tools.
func codeIndexDefinitions(thread llmtypes.Thread, available []tooltypes.Tool, manifest agentenv.Manifest) []codemode.Definition {
	var definitions []codemode.Definition
	if manifest.Tools != nil {
		for _, definition := range codeCallableDefinitions(thread, manifest) {
			definitions = append(definitions, codemode.Definition{
				Name:         definition.Name,
				Description:  definition.Description,
				Group:        definition.Group,
				Short:        definition.Short,
				InputSchema:  definition.InputSchema,
				OutputSchema: definition.OutputSchema,
			})
		}
		return definitions
	}
	for _, tool := range available {
		if tool.Name() == "code_execute" || tooltypes.IsModelOnly(tool) {
			continue
		}
		definition := codemode.Definition{
			Name:         tool.Name(),
			Description:  tool.Description(),
			Short:        tooltypes.ShortForTool(tool),
			InputSchema:  tooltypes.JSONSchemaForTool(tool),
			OutputSchema: tooltypes.OutputSchemaForTool(tool),
		}
		if grouped, ok := tool.(tooltypes.ToolGroupProvider); ok {
			definition.Group = grouped.ToolGroup()
		}
		definitions = append(definitions, definition)
	}
	return definitions
}

func currentAllowedTools(thread llmtypes.Thread) agentenv.TurnTools {
	switch allowed := thread.GetMetadata()[extensionAllowedToolsMetadataKey].(type) {
	case []string:
		return allowed
	case []any: // JSON-decoded metadata
		converted := make(agentenv.TurnTools, 0, len(allowed))
		for _, raw := range allowed {
			if name, ok := raw.(string); ok {
				converted = append(converted, name)
			}
		}
		return converted
	}
	return nil
}
