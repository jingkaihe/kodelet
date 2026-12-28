package agentenv

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"github.com/jingkaihe/kodelet/pkg/codemode"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/tools"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/jingkaihe/kodelet/pkg/vision"
	"github.com/pkg/errors"
)

const codeExecuteToolName = "code_execute"

type scriptChildKey struct{}

func isScriptChild(ctx context.Context) bool {
	child, _ := ctx.Value(scriptChildKey{}).(bool)
	return child
}

// executeScript runs code_execute here. The script's calls go through the same
// two paths as the model's own: control-plane tools here, others to the runner.
func (e *ControlPlaneEnvironment) executeScript(ctx context.Context, tool tooltypes.Tool, request ToolRequest, updates ToolUpdateSink) (ToolExecution, error) {
	authority, err := e.scriptAuthority(request)
	if err != nil {
		return ToolExecution{}, err
	}
	request.Strict = true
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
	callable := make(map[string]ToolDefinition, len(*request.CallableTools))
	var definitions []codemode.Definition
	for _, definition := range manifest.Tools {
		if definition.Name == codeExecuteToolName || definition.ModelOnly ||
			!slices.Contains(*request.CallableTools, definition.Name) || e.toolDenial(definition.Name) != "" {
			continue
		}
		callable[definition.Name] = definition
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
			if _, allowed := callable["view_image"]; !allowed {
				return errors.New("image emission requires view_image permission")
			}
			_, err := vision.NormalizeViewImageDetail(detail, e.modelName())
			return err
		},
		Call: func(ctx context.Context, name, input, callID string, updates func(tools.CodeToolReply)) (tools.CodeToolReply, error) {
			definition, allowed := callable[name]
			if !allowed {
				return scriptCallError(name, callID, "blocked", "not_started", "tool is not in the authorized catalog")
			}
			if _, _, err := e.activeRunSnapshot(); err != nil {
				return scriptCallError(name, callID, "cancelled", "not_started", err.Error())
			}
			ctx = context.WithValue(ctx, scriptChildKey{}, true)
			request := ToolRequest{Name: name, Input: input, ToolCallID: callID, Strict: true}
			if definition.Placement == ToolPlacementControlPlane {
				return e.callControlPlaneTool(ctx, definition.Tool, request, updates)
			}
			return e.callRunnerTool(ctx, request, updates)
		},
	}, nil
}

func scriptCallError(name, callID, kind, outcome, message string) (tools.CodeToolReply, error) {
	return tools.CodeToolReply{}, &tools.CodeToolError{Kind: kind, Tool: name, CallID: callID, Outcome: outcome, Message: message}
}

// interruptedCall reports a call that began but whose result was not received.
func interruptedCall(ctx context.Context, request ToolRequest, err error) (tools.CodeToolReply, error) {
	kind := "transport"
	if ctx.Err() != nil {
		kind = "cancelled"
	}
	return scriptCallError(request.Name, request.ToolCallID, kind, "unknown", err.Error())
}

func (e *ControlPlaneEnvironment) callControlPlaneTool(ctx context.Context, tool tooltypes.Tool, request ToolRequest, updates func(tools.CodeToolReply)) (tools.CodeToolReply, error) {
	var sink ToolUpdateSink
	if updates != nil {
		sink = func(update ToolUpdate) {
			updates(liveScriptReply(json.RawMessage(update.Input), update.StructuredResult))
		}
	}
	execution, err := e.executeControlPlaneTool(ctx, tool, request, sink)
	if err != nil {
		return interruptedCall(ctx, request, err)
	}
	reply := tools.NewCodeToolReply(execution.StructuredResult, execution.Modified, json.RawMessage(execution.Input), execution.Result.GetResult())
	return reply, tools.CodeToolFailure(request.Name, request.ToolCallID, execution.FailureKind, execution.FailureOutcome, reply)
}

func (e *ControlPlaneEnvironment) callRunnerTool(ctx context.Context, request ToolRequest, updates func(tools.CodeToolReply)) (tools.CodeToolReply, error) {
	runID, revision, err := e.activeRunSnapshot()
	if err != nil {
		return scriptCallError(request.Name, request.ToolCallID, "cancelled", "not_started", err.Error())
	}
	input, err := rawToolInput(request.Input)
	if err != nil {
		return scriptCallError(request.Name, request.ToolCallID, "invalid_input", "not_started", err.Error())
	}
	var onUpdate func(runnerpayload.ToolUpdateParams)
	if updates != nil {
		onUpdate = func(update runnerpayload.ToolUpdateParams) {
			updates(liveScriptReply(update.Input, update.Result.Structured))
		}
	}
	result, err := e.controller.ExecuteTool(ctx, runnerpayload.ToolExecuteParams{
		EnvironmentRevision: revision,
		RunID:               runID,
		ToolCallID:          request.ToolCallID,
		Name:                request.Name,
		Input:               input,
		Script:              true,
	}, onUpdate)
	if err != nil {
		var rpcErr *protocol.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Reason() == protocol.ErrorReasonResultTooLarge {
			return scriptCallError(request.Name, request.ToolCallID, "invalid_output", "completed", rpcErr.Message)
		}
		return interruptedCall(ctx, request, err)
	}
	if result.Script == nil {
		return interruptedCall(ctx, request, errors.New("the runner did not return a script reply"))
	}
	return runnerScriptReply(request, result)
}

func runnerScriptReply(request ToolRequest, result runnerpayload.ToolExecuteResult) (tools.CodeToolReply, error) {
	structured := result.Result.Structured
	reply := tools.CodeToolReply{
		Text:           result.Script.Text,
		Truncated:      result.Script.Truncated,
		Attachments:    append([]tooltypes.ToolAttachment{}, result.Script.Attachments...),
		Input:          presentJSON(result.Input),
		Result:         &structured,
		DetailsOmitted: result.Script.DetailsOmitted,
	}
	if result.Script.TextInDetails {
		var found bool
		if reply.Text, found = tools.CodeDetailText(structured); !found {
			return scriptCallError(request.Name, request.ToolCallID, "invalid_output", "completed", "the runner's reply has no text")
		}
	}
	// Keep the runner's bytes, because decoding would round large numbers.
	if data := presentJSON(result.Script.Data); data != nil {
		reply.Data = data
	}
	if result.Script.FailureKind == "" {
		return reply, nil
	}
	return reply, &tools.CodeToolError{
		Kind:    result.Script.FailureKind,
		Tool:    request.Name,
		CallID:  request.ToolCallID,
		Outcome: result.Script.FailureOutcome,
		Message: result.Script.FailureMessage,
		Result:  &reply,
	}
}

func presentJSON(value json.RawMessage) json.RawMessage {
	if trimmed := bytes.TrimSpace(value); len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return value
}

// liveScriptReply carries only display details, which scripts never see.
func liveScriptReply(input json.RawMessage, structured tooltypes.StructuredToolResult) tools.CodeToolReply {
	structured.Data, structured.Attachments = nil, nil
	return tools.CodeToolReply{Input: presentJSON(input), Result: &structured}
}

// finishScript rebuilds the model's view from the result that hooks accepted,
// and lets central services load any images the script selected.
func (e *ControlPlaneEnvironment) finishScript(ctx context.Context, execution ToolExecution) ToolExecution {
	original := execution.Result.StructuredData()
	structured := execution.StructuredResult
	if execution.Modified {
		structured = tools.PruneCodeExecutionAttachments(structured, original)
	}
	var metadata tooltypes.CodeExecutionMetadata
	if !tooltypes.ExtractMetadata(structured.Metadata, &metadata) {
		execution.StructuredResult = structured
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
	if e.finishResult != nil {
		result = e.finishResult(ctx, result)
	}
	execution.Result = newRemoteToolResult(result.Result)
	execution.StructuredResult = result.Result.Structured
	execution.Modified = false
	return execution
}
