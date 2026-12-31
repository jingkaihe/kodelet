package responses

import (
	"encoding/json"

	"github.com/jingkaihe/kodelet/pkg/llm/base"
	openaipreset "github.com/jingkaihe/kodelet/pkg/llm/openai/preset/openai"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"

	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"
	"github.com/pkg/errors"
)

// customToolFields maps only the custom tools advertised for this exchange to
// the JSON field that holds their raw input in Kodelet.
type customToolFields map[string]string

// requestTools builds the same declarations for normal turns and compaction.
func (t *Thread) requestTools(model string, noToolUse bool) ([]responses.ToolUnionParam, customToolFields) {
	if noToolUse || t.Config.ExecutionOptions.ToolsDisabled() {
		return nil, nil
	}

	var result []responses.ToolUnionParam
	// Native search runs at the provider, outside the environment catalog.
	if t.Config.EffectiveCodeMode() != "only" && shouldEnableNativeOpenAISearch(t.Config) &&
		base.ToolAllowedForThread(t, openAISearchToolName) {
		result = append(result, buildNativeOpenAISearchTool(t.Config.AllowedDomainsFile))
	}
	available := base.AvailableEnvironmentToolsForThread(t, false)
	allowCustom := usesNativeResponsesEndpoint(t.Config) && openaipreset.SupportsCustomTools(model)
	tools, fields := toResponsesAPITools(available, allowCustom)
	return append(result, tools...), fields
}

// toResponsesAPITools converts internal tool definitions to Responses API format.
func toResponsesAPITools(internalTools []tooltypes.Tool, allowCustom bool) ([]responses.ToolUnionParam, customToolFields) {
	result := make([]responses.ToolUnionParam, len(internalTools))
	fields := make(customToolFields)

	for i, tool := range internalTools {
		if input := tooltypes.FreeformInputForTool(tool); allowCustom && input.Field != "" {
			custom := responses.ToolParamOfCustom(tool.Name())
			custom.OfCustom.Description = param.NewOpt(tool.Description())
			if input.LarkGrammar != "" {
				custom.OfCustom.Format = shared.CustomToolInputFormatParamOfGrammar(input.LarkGrammar, "lark")
			} else {
				custom.OfCustom.Format.OfText = &shared.CustomToolInputFormatTextParam{}
			}
			fields[tool.Name()] = input.Field
			result[i] = custom
			continue
		}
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

	return result, fields
}

// invocation restores the normal JSON contract before tool validation, hooks,
// execution and persistence. Never infer a field from a model-supplied name.
func (fields customToolFields) invocation(item *responses.ResponseOutputItemUnion, index int64) (functionCallInvocation, error) {
	call := functionCallInvocation{outputIndex: index, callID: item.CallID, name: item.Name}
	if item.Type == "function_call" {
		call.arguments = item.AsFunctionCall().Arguments
		return call, nil
	}
	field, advertised := fields[item.Name]
	if !advertised {
		return call, errors.Errorf("unexpected custom tool call %q", item.Name)
	}
	if item.CallID == "" || !item.JSON.Input.Valid() || (item.Status != "" && item.Status != "completed") {
		return call, errors.Errorf("incomplete custom tool call %q", item.Name)
	}
	args, err := json.Marshal(map[string]string{field: item.Input})
	if err != nil {
		return call, errors.Wrap(err, "encode custom tool input")
	}
	call.arguments = string(args)
	return call, nil
}

// encodeHistory rewrites only a private request snapshot. Keep ordinary JSON
// calls in history so old conversations, model changes and tool restrictions
// all use the format of the current declarations, without a storage migration.
func (fields customToolFields) encodeHistory(items []responses.ResponseInputItemUnionParam) {
	if len(fields) == 0 {
		return
	}
	customIDs := make(map[string]bool)
	for i, item := range items {
		if call := item.OfFunctionCall; call != nil {
			field, ok := fields[call.Name]
			if !ok {
				continue
			}
			// Malformed legacy calls and their error results must stay paired
			// as functions. Never discard unexpected arguments on replay.
			var args map[string]any
			if json.Unmarshal([]byte(call.Arguments), &args) != nil || len(args) != 1 {
				continue
			}
			if raw, ok := args[field].(string); ok {
				items[i] = responses.ResponseInputItemParamOfCustomToolCall(call.CallID, raw, call.Name)
				customIDs[call.CallID] = true
			}
		}
		if output := item.OfFunctionCallOutput; output != nil && customIDs[output.CallID.Value] {
			id := output.CallID.Value
			items[i] = responses.ResponseInputItemParamOfCustomToolCallOutput(id, output.Output.OfString.Value)
			if parts := output.Output.OfResponseFunctionCallOutputItemArray; parts != nil {
				// The SDK gives the two identical wire content lists distinct Go types.
				items[i].OfCustomToolCallOutput.Output = param.Override[responses.ResponseCustomToolCallOutputOutputUnionParam](parts)
			}
		}
	}
}
