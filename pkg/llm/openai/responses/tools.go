package responses

import (
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"

	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"
)

// requestTools builds the same declarations for normal turns and compaction.
func (t *Thread) requestTools(noToolUse bool) []responses.ToolUnionParam {
	if noToolUse || t.Config.ExecutionOptions.ToolsDisabled() {
		return nil
	}

	platform := resolvePlatformName(t.Config)
	llmConfig := llmtypesConfig{
		platform:    platform,
		baseURL:     getBaseURL(t.Config),
		useCopilot:  platform == "copilot",
		allowedFile: t.Config.AllowedDomainsFile,
	}
	if t.Config.OpenAI != nil {
		llmConfig.enableSearch = t.Config.OpenAI.EnableSearch
	}

	var result []responses.ToolUnionParam
	// Native search runs at the provider, outside the environment catalog.
	if t.Config.EffectiveCodeMode() != "only" && shouldEnableNativeOpenAISearch(llmConfig) &&
		base.ToolAllowedForThread(t, openAISearchToolName) {
		result = append(result, buildNativeOpenAISearchTool(llmConfig))
	}
	available := base.AvailableEnvironmentToolsForThread(t, false)
	return append(result, toResponsesAPITools(available)...)
}

// toResponsesAPITools converts internal tool definitions to Responses API format.
func toResponsesAPITools(internalTools []tooltypes.Tool) []responses.ToolUnionParam {
	result := make([]responses.ToolUnionParam, len(internalTools))

	for i, tool := range internalTools {
		result[i] = responses.ToolUnionParam{
			OfFunction: &responses.FunctionToolParam{
				Name:        tool.Name(),
				Description: param.NewOpt(tool.Description()),
				Parameters:  tooltypes.JSONSchemaForTool(tool),
				// Note: Strict mode requires ALL properties to be in 'required' array.
				// Our tools have optional parameters, so we disable strict mode.
				Strict: param.NewOpt(false),
			},
		}
	}

	return result
}
