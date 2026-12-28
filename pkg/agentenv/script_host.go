package agentenv

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/codemode"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/jingkaihe/kodelet/pkg/vision"
	"github.com/pkg/errors"
)

const codeExecuteToolName = "code_execute"

// executeScript runs code_execute here. The script's calls go through
// ExecuteTool like the model's own, so both follow the same rules.
func (e *ControlPlaneEnvironment) executeScript(ctx context.Context, tool tooltypes.Tool, request ToolRequest, updates ToolUpdateSink) (ToolExecution, error) {
	authority, err := e.scriptAuthority(request)
	if err != nil {
		return ToolExecution{}, err
	}
	execution, err := e.executeControlPlaneTool(tools.ContextWithCodeExecution(ctx, authority), tool, request, updates)
	if err != nil {
		return ToolExecution{}, err
	}
	return e.finishScript(ctx, execution), nil
}

// scriptAuthority pins what one script may call. It narrows the set the agent
// loop authorized and never adds to it.
func (e *ControlPlaneEnvironment) scriptAuthority(request ToolRequest) (tools.CodeExecutionContext, error) {
	if request.CallableTools == nil {
		return tools.CodeExecutionContext{}, errors.New("code execution requires a host-owned set of callable tools")
	}
	manifest := e.Manifest()
	callable := map[string]bool{}
	var definitions []codemode.Definition
	for _, definition := range manifest.Tools {
		if definition.Name == codeExecuteToolName || definition.ModelOnly ||
			!slices.Contains(*request.CallableTools, definition.Name) || e.toolDenial(definition.Name) != "" {
			continue
		}
		callable[definition.Name] = true
		definitions = append(definitions, codemode.Definition{
			Name:         definition.Name,
			Description:  definition.Description,
			Group:        definition.Group,
			Short:        definition.Short,
			InputSchema:  definition.InputSchema,
			OutputSchema: definition.OutputSchema,
		})
	}
	return tools.CodeExecutionContext{
		Definitions: definitions,
		Denial: func(name string) tooltypes.ToolOutcome {
			if definition, exists := manifest.ToolDefinition(name); !exists || definition.ModelOnly {
				return tooltypes.OutcomeBlocked
			}
			return e.toolDenial(name)
		},
		ValidateImage: func(detail string) error {
			if !callable["view_image"] {
				return errors.New("image emission requires view_image permission")
			}
			_, config := e.runnerManifest()
			_, err := vision.NormalizeViewImageDetail(detail, config.Model)
			return err
		},
		Call: func(ctx context.Context, name, input, callID string, updates func(tools.CodeToolReply)) (tools.CodeToolReply, error) {
			fail := func(kind, outcome, message string) (tools.CodeToolReply, error) {
				return tools.CodeToolReply{}, &tools.CodeToolError{Kind: kind, Tool: name, CallID: callID, Outcome: outcome, Message: message}
			}
			if !callable[name] {
				return fail("blocked", "not_started", "tool is not in the authorized catalog")
			}
			var sink ToolUpdateSink
			if updates != nil {
				sink = func(update ToolUpdate) {
					structured := update.StructuredResult
					structured.Data, structured.Attachments = nil, nil
					updates(tools.CodeToolReply{Input: json.RawMessage(update.Input), Result: &structured})
				}
			}
			execution, err := e.ExecuteTool(ctx, ToolRequest{Name: name, Input: input, ToolCallID: callID, Script: true}, sink)
			if err != nil {
				// The call may have begun, but its result was not received.
				if ctx.Err() != nil {
					return fail("cancelled", "unknown", err.Error())
				}
				return fail("transport", "unknown", err.Error())
			}
			reply := scriptReply(execution)
			if execution.FailureKind == "" && execution.StructuredResult.Success {
				return reply, nil
			}
			failure := &tools.CodeToolError{
				Kind: execution.FailureKind, Tool: name, CallID: callID, Outcome: execution.FailureOutcome,
				Message: execution.StructuredResult.Error, Result: &reply,
			}
			if failure.Kind == "" {
				failure.Kind = "tool_error"
			}
			if failure.Outcome == "" {
				failure.Outcome = "completed"
			}
			return reply, failure
		},
	}, nil
}

// scriptReply builds the uniform reply that scripts receive for every tool.
func scriptReply(execution ToolExecution) tools.CodeToolReply {
	structured := execution.StructuredResult
	reply := tools.CodeToolReply{
		Data:        structured.Data,
		Attachments: append([]tooltypes.ToolAttachment{}, structured.Attachments...),
		Input:       json.RawMessage(execution.Input),
		Result:      &structured,
	}
	if execution.Modified {
		// Result hooks may redact display output without knowing machine data, or
		// remove arguments from metadata. Restore neither.
		reply.Data, reply.Input = nil, nil
	}
	for i := range reply.Attachments {
		// A failed upload must not expose a runner-local path as a usable artifact.
		reply.Attachments[i].Path = ""
	}
	var bash tooltypes.BashMetadata
	var file tooltypes.FileReadMetadata
	var extension tooltypes.ExtensionToolMetadata
	var web tooltypes.WebFetchMetadata
	var grep tooltypes.GrepMetadata
	var glob tooltypes.GlobMetadata
	switch {
	case tooltypes.ExtractMetadata(structured.Metadata, &bash):
		reply.Text = bash.Output
		reply.Truncated = bash.Truncation != nil && bash.Truncation.Truncated
	case tooltypes.ExtractMetadata(structured.Metadata, &file):
		// The canonical lines already carry file content. Retain effective text
		// only when machine data is unavailable, including hook redaction.
		if reply.Data == nil {
			reply.Text = strings.Join(file.Lines, "\n")
		}
		reply.Truncated = file.Truncated
	case tooltypes.ExtractMetadata(structured.Metadata, &extension):
		reply.Text = extension.Output
		reply.Truncated = extension.Truncated
	case tooltypes.ExtractMetadata(structured.Metadata, &web):
		reply.Text = web.Content
	default:
		if execution.Modified || structured.Metadata != nil {
			reply.Text = renderers.NewRendererRegistry().Render(structured)
		} else if execution.Result != nil {
			reply.Text = execution.Result.GetResult()
		}
		if tooltypes.ExtractMetadata(structured.Metadata, &grep) {
			reply.Truncated = grep.Truncated
		} else if tooltypes.ExtractMetadata(structured.Metadata, &glob) {
			reply.Truncated = glob.Truncated
		}
	}
	return reply
}

// finishScript rebuilds the model's view from the result that hooks accepted,
// and lets central services load any images the script selected.
func (e *ControlPlaneEnvironment) finishScript(ctx context.Context, execution ToolExecution) ToolExecution {
	structured := execution.StructuredResult
	var metadata tooltypes.CodeExecutionMetadata
	if !tooltypes.ExtractMetadata(structured.Metadata, &metadata) {
		return execution // Blocked, or replaced by a hook.
	}
	code := tools.CodeExecuteResult{Metadata: metadata, Error: structured.Error, Attachments: structured.Attachments}
	result := runnerpayload.ToolExecuteResult{Result: runnerpayload.ToolResult{
		AssistantFacing: code.AssistantFacing(),
		DisplayOutput:   code.GetResult(),
		Error:           structured.Error,
		Structured:      structured,
		ContentParts:    code.ContentParts(),
	}}
	if e.options.FinishResult != nil {
		result = e.options.FinishResult(ctx, result)
	}
	execution.Result = newRemoteToolResult(result.Result)
	execution.StructuredResult = result.Result.Structured
	execution.Modified = false
	return execution
}
