package base

import (
	"context"
	"sync"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/telemetry"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// ToolExecution holds the normalized result of one tool execution cycle.
type ToolExecution struct {
	// Err is a transport or environment failure that makes the tool outcome unusable.
	Err error
	// Input is the final tool input after tool.call extension handlers.
	Input string
	// Result is the final tool result after extension mutation.
	Result tooltypes.ToolResult
	// StructuredResult is the final structured payload after tool.result extension handlers.
	StructuredResult tooltypes.StructuredToolResult
	// RenderedOutput is the CLI-rendered output form of StructuredResult.
	RenderedOutput string
}

// All provider threads embed Thread. A sleep watches steering without consuming
// messages or cancelling other calls; the provider drains the queue next turn.
type clockSleepWatcher interface {
	watchClockSleep(context.Context) (context.Context, func())
}

func (t *Thread) watchClockSleep(ctx context.Context) (context.Context, func()) {
	if t.Steering == nil {
		return ctx, func() {}
	}
	wake, stop, err := t.Steering.WatchPending(ctx, t.ConversationID)
	if err != nil {
		logger.G(ctx).WithError(err).Warn("failed to watch for steering during clock sleep")
		return ctx, func() {}
	}
	return tooltypes.ContextWithClockWake(ctx, wake), stop
}

// ExecuteEnvironmentTool runs one complete tool lifecycle through the thread's pinned agent environment.
func ExecuteEnvironmentTool(
	ctx context.Context,
	thread llmtypes.Thread,
	rendererRegistry *renderers.RendererRegistry,
	toolName string,
	toolInput string,
	toolCallID string,
) ToolExecution {
	return executeEnvironmentTool(ctx, thread, rendererRegistry, toolName, toolInput, toolCallID, nil)
}

// ExecuteEnvironmentToolWithHandler runs a tool through the pinned environment and forwards transient updates.
func ExecuteEnvironmentToolWithHandler(
	ctx context.Context,
	thread llmtypes.Thread,
	rendererRegistry *renderers.RendererRegistry,
	toolName string,
	toolInput string,
	toolCallID string,
	handler llmtypes.MessageHandler,
) ToolExecution {
	return executeEnvironmentTool(ctx, thread, rendererRegistry, toolName, toolInput, toolCallID, handler)
}

func executeEnvironmentTool(
	ctx context.Context,
	thread llmtypes.Thread,
	rendererRegistry *renderers.RendererRegistry,
	toolName string,
	toolInput string,
	toolCallID string,
	handler llmtypes.MessageHandler,
) (out ToolExecution) {
	if toolName == tools.ClockSleepToolName {
		if watcher, ok := thread.(clockSleepWatcher); ok {
			var stop func()
			ctx, stop = watcher.watchClockSleep(ctx)
			defer stop()
		}
	}
	environment := EnvironmentForThread(thread)
	if environment == nil || !environment.IsOpen() {
		return executeTool(ctx, thread, threadState(thread), rendererRegistry, toolName, toolInput, toolCallID, handler)
	}
	ctx, span := startToolSpan(ctx, thread, toolName, toolCallID, toolInput)
	defer func() { finishToolSpan(ctx, span, out) }()

	if rendererRegistry == nil {
		panic("rendererRegistry must not be nil")
	}
	if denial := toolDenialForThread(thread, toolName); denial != "" {
		return blockedTurnTool(rendererRegistry, toolName, toolInput, denial)
	}
	manifest := environment.Manifest()

	if thread != nil {
		workingDir := manifest.WorkingDirectory
		toolContext := tools.ToolContextFromThreadState(thread.GetConfig(), thread.GetConversationID(), workingDir, thread)
		if toolContext.RecipeName == "" {
			if metadataRecipeName, ok := thread.GetMetadata()["recipe_name"].(string); ok {
				toolContext.RecipeName = metadataRecipeName
			}
		}
		ctx = tools.ContextWithToolContext(ctx, toolContext)
	}

	var updateMu sync.Mutex
	acceptUpdates := true
	var updateSink agentenv.ToolUpdateSink
	if updateHandler, ok := handler.(llmtypes.ToolUpdateMessageHandler); ok {
		updateSink = func(update agentenv.ToolUpdate) {
			if update.Result == nil {
				return
			}
			updateMu.Lock()
			defer updateMu.Unlock()
			if !acceptUpdates {
				return
			}
			result := update.Result
			if update.Modified {
				result = StructuredResultToolResult{Result: update.StructuredResult, RendererRegistry: rendererRegistry}
			}
			updateHandler.HandleToolUpdate(toolCallID, toolName, result)
		}
	}

	request := agentenv.ToolRequest{
		Name:       toolName,
		Input:      toolInput,
		ToolCallID: toolCallID,
	}
	if toolName == "code_execute" {
		callable := []string{}
		for _, definition := range codeCallableDefinitions(thread, manifest) {
			callable = append(callable, definition.Name)
		}
		request.CallableTools = &callable
	}
	execution, err := environment.ExecuteTool(ctx, request, updateSink)
	if updateSink != nil {
		updateMu.Lock()
		acceptUpdates = false
		updateMu.Unlock()
	}
	if err != nil {
		return ToolExecution{Err: err, Input: toolInput}
	}

	result := execution.Result
	if result == nil {
		result = tooltypes.BaseToolResult{Error: "agent environment returned no tool result"}
	}
	if execution.Modified {
		result = StructuredResultToolResult{Result: execution.StructuredResult, RendererRegistry: rendererRegistry}
		var code tooltypes.CodeExecutionMetadata
		if execution.StructuredResult.ToolName == "code_execute" &&
			tooltypes.ExtractMetadata(execution.StructuredResult.Metadata, &code) {
			// Environments prune code selections against host-owned emissions
			// after hooks. Rebuild that effective snapshot so selected images
			// are not reduced to text, as the control plane does for runners.
			result = tools.CodeExecuteResult{
				Metadata:    code,
				Error:       execution.StructuredResult.Error,
				Attachments: execution.StructuredResult.Attachments,
			}
		}
	}

	return ToolExecution{
		Input:            execution.Input,
		Result:           result,
		StructuredResult: execution.StructuredResult,
		RenderedOutput:   rendererRegistry.Render(execution.StructuredResult),
	}
}

// ExecuteTool runs one complete tool lifecycle:
// extension tool.call -> tool execution -> extension tool.result -> rendering.
func ExecuteTool(
	ctx context.Context,
	thread llmtypes.Thread,
	state tooltypes.State,
	rendererRegistry *renderers.RendererRegistry,
	toolName string,
	toolInput string,
	toolCallID string,
) ToolExecution {
	return executeTool(ctx, thread, state, rendererRegistry, toolName, toolInput, toolCallID, nil)
}

// ExecuteToolWithHandler runs one complete tool lifecycle and forwards
// transient tool snapshots to handlers that implement ToolUpdateMessageHandler.
func ExecuteToolWithHandler(
	ctx context.Context,
	thread llmtypes.Thread,
	state tooltypes.State,
	rendererRegistry *renderers.RendererRegistry,
	toolName string,
	toolInput string,
	toolCallID string,
	handler llmtypes.MessageHandler,
) ToolExecution {
	return executeTool(ctx, thread, state, rendererRegistry, toolName, toolInput, toolCallID, handler)
}

func executeTool(
	ctx context.Context,
	thread llmtypes.Thread,
	state tooltypes.State,
	rendererRegistry *renderers.RendererRegistry,
	toolName string,
	toolInput string,
	toolCallID string,
	handler llmtypes.MessageHandler,
) (out ToolExecution) {
	ctx, span := startToolSpan(ctx, thread, toolName, toolCallID, toolInput)
	defer func() { finishToolSpan(ctx, span, out) }()

	if denial := toolDenialForThread(thread, toolName); denial != "" {
		return blockedTurnTool(rendererRegistry, toolName, toolInput, denial)
	}
	effectiveInput := toolInput
	blocked := false
	reason := ""

	callContext := buildExtensionCallContext(thread, state)
	runtime := extensionRuntime(thread)
	if runtime != nil {
		decision := runtime.DispatchToolCall(ctx, callContext, toolName, toolInput, toolCallID)
		blocked = decision.Blocked
		reason = decision.Reason
		effectiveInput = decision.Input
	}

	var result tooltypes.ToolResult
	if blocked {
		result = tooltypes.NewBlockedToolResult(toolName, reason)
	} else {
		if thread != nil {
			workingDir := ""
			if state != nil {
				workingDir = state.WorkingDirectory()
			}
			toolContext := tools.ToolContextFromThreadState(thread.GetConfig(), thread.GetConversationID(), workingDir, thread)
			if toolContext.RecipeName == "" {
				if metadataRecipeName, ok := thread.GetMetadata()["recipe_name"].(string); ok {
					toolContext.RecipeName = metadataRecipeName
				}
			}
			ctx = tools.ContextWithToolContext(ctx, toolContext)
		}

		var updateMu sync.Mutex
		acceptUpdates := true
		var onUpdate tooltypes.ToolUpdateCallback
		if updateHandler, ok := handler.(llmtypes.ToolUpdateMessageHandler); ok && (runtime == nil || runtime.CanStreamToolUpdates()) {
			onUpdate = func(partialResult tooltypes.ToolResult) {
				if partialResult == nil {
					return
				}

				updateMu.Lock()
				defer updateMu.Unlock()
				if !acceptUpdates {
					return
				}

				if runtime != nil {
					structuredUpdate := partialResult.StructuredData()
					if structuredUpdate.ToolName == "" || structuredUpdate.ToolName == "unknown" {
						structuredUpdate.ToolName = toolName
					}
					var modified, accepted bool
					structuredUpdate, modified, accepted = runtime.DispatchToolUpdate(ctx, callContext, toolName, effectiveInput, toolCallID, structuredUpdate)
					if !accepted {
						return
					}
					if modified {
						partialResult = StructuredResultToolResult{Result: structuredUpdate, RendererRegistry: rendererRegistry}
					}
				}
				updateHandler.HandleToolUpdate(toolCallID, toolName, partialResult)
			}
		}

		result = tools.RunToolWithUpdates(ctx, state, toolName, effectiveInput, onUpdate)
		if onUpdate != nil {
			updateMu.Lock()
			acceptUpdates = false
			updateMu.Unlock()
		}
	}

	structuredResult := result.StructuredData()
	if structuredResult.ToolName == "" || structuredResult.ToolName == "unknown" {
		structuredResult.ToolName = toolName
	}
	if runtime != nil {
		var modified bool
		structuredResult, modified = runtime.DispatchToolResult(ctx, callContext, toolName, effectiveInput, toolCallID, structuredResult)
		if modified {
			result = StructuredResultToolResult{Result: structuredResult, RendererRegistry: rendererRegistry}
		}
	}

	if rendererRegistry == nil {
		panic("rendererRegistry must not be nil")
	}

	renderedOutput := rendererRegistry.Render(structuredResult)

	return ToolExecution{
		Input:            effectiveInput,
		Result:           result,
		StructuredResult: structuredResult,
		RenderedOutput:   renderedOutput,
	}
}

func blockedTurnTool(registry *renderers.RendererRegistry, name, input string, denial tooltypes.ToolOutcome) ToolExecution {
	blocked := agentenv.BlockedTurnTool(name, input, denial)
	return ToolExecution{
		Input:            input,
		Result:           blocked.Result,
		StructuredResult: blocked.StructuredResult,
		RenderedOutput:   registry.Render(blocked.StructuredResult),
	}
}

// The logical tool span includes extensions and remote execution. The runner's
// implementation span is a descendant through the RPC client/server spans.
func startToolSpan(ctx context.Context, thread llmtypes.Thread, name, callID, input string) (context.Context, trace.Span) {
	attrs := []attribute.KeyValue{
		attribute.String("gen_ai.operation.name", "execute_tool"),
		attribute.String("gen_ai.tool.name", name),
		attribute.String("gen_ai.tool.call.id", callID),
	}
	if thread != nil {
		attrs = append(attrs, attribute.String("gen_ai.conversation.id", thread.GetConversationID()))
	}
	if telemetry.ContentEnabled() {
		attrs = append(attrs, attribute.String("gen_ai.tool.call.arguments", input))
	}
	return telemetry.Tracer("kodelet.tools").Start(ctx, "execute_tool "+name, trace.WithAttributes(attrs...))
}

func finishToolSpan(ctx context.Context, span trace.Span, execution ToolExecution) {
	defer span.End()
	err := execution.Err
	if execution.Result != nil {
		if err == nil && execution.Result.IsError() {
			err = errors.New(execution.Result.GetError())
		}
		if telemetry.ContentEnabled() {
			span.SetAttributes(attribute.String("gen_ai.tool.call.result", execution.Result.AssistantFacing()))
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		telemetry.RecordSpanError(span, err)
	}
}

// StructuredResultToolResult adapts a structured result back to ToolResult so
// post-tool extension mutations affect both rendering and provider LLM input.
type StructuredResultToolResult struct {
	Result           tooltypes.StructuredToolResult
	RendererRegistry *renderers.RendererRegistry
}

func (r StructuredResultToolResult) AssistantFacing() string {
	return tooltypes.StringifyToolResult(r.GetResult(), r.GetError())
}

func (r StructuredResultToolResult) IsError() bool {
	return !r.Result.Success
}

func (r StructuredResultToolResult) GetError() string {
	return r.Result.Error
}

func (r StructuredResultToolResult) GetResult() string {
	registry := r.RendererRegistry
	if registry == nil {
		registry = renderers.NewRendererRegistry()
	}
	return registry.Render(r.Result)
}

func (r StructuredResultToolResult) StructuredData() tooltypes.StructuredToolResult {
	return r.Result
}

func (r StructuredResultToolResult) ContentParts() []tooltypes.ToolResultContentPart {
	return []tooltypes.ToolResultContentPart{{
		Type: tooltypes.ToolResultContentPartTypeText,
		Text: r.GetResult(),
	}}
}

func (r StructuredResultToolResult) String() string {
	return r.GetResult()
}

func buildExtensionCallContext(thread llmtypes.Thread, state tooltypes.State) extensions.ExtensionCallContext {
	if thread == nil {
		return extensions.ExtensionCallContext{InvokedBy: "main"}
	}

	config := thread.GetConfig()
	workingDir := config.WorkingDirectory
	if state != nil && state.WorkingDirectory() != "" {
		workingDir = state.WorkingDirectory()
	}

	recipeName := config.RecipeName
	if recipeName == "" {
		if metadataRecipeName, ok := thread.GetMetadata()["recipe_name"].(string); ok {
			recipeName = metadataRecipeName
		}
	}

	return extensions.ExtensionCallContext{
		ConversationID: thread.GetConversationID(),
		CWD:            workingDir,
		Provider:       config.Provider,
		Model:          config.Model,
		Profile:        config.Profile,
		RecipeName:     recipeName,
		InvokedBy:      invokedByForThread(thread),
	}
}

func extensionRuntime(thread llmtypes.Thread) *extensions.Runtime {
	if thread == nil {
		return nil
	}
	runtime, _ := thread.GetConfig().Extensions.(*extensions.Runtime)
	return runtime
}
