package agentenv

import (
	"context"
	"slices"
	"strings"
	"sync"

	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

// conditionalTool is offered only to runs that can support it.
type conditionalTool interface {
	Available() bool
}

// committingTool defers its effect until the call and its hooks have succeeded.
type committingTool interface {
	Commit(ctx context.Context) error
}

// ControlPlaneEnvironment adds tools that run beside central conversation state
// to a runner's environment. The model sees one list of tools, and ExecuteTool
// sends each call to the side that owns the tool.
//
// Control-plane tools execute without workspace state, so their ValidateInput
// and Execute methods receive a nil State.
type ControlPlaneEnvironment struct {
	*RemoteEnvironment
	tools []tooltypes.Tool

	pinnedMu sync.RWMutex
	pinned   Manifest
}

// NewControlPlaneEnvironment wraps an unopened runner environment. Every tool
// name is reserved, so a runner tool with the same name fails visibly.
func NewControlPlaneEnvironment(runner *RemoteEnvironment, tools ...tooltypes.Tool) *ControlPlaneEnvironment {
	environment := &ControlPlaneEnvironment{
		RemoteEnvironment: runner,
		tools:             append([]tooltypes.Tool{newReloadResourcesTool(runner)}, tools...),
	}
	runner.reservedToolNames = make([]string, 0, len(environment.tools))
	for _, tool := range environment.tools {
		runner.reservedToolNames = append(runner.reservedToolNames, tool.Name())
	}
	return environment
}

// Open opens the runner's environment and pins the combined manifest.
func (e *ControlPlaneEnvironment) Open(ctx context.Context, spec RunSpec) (Manifest, error) {
	manifest, err := e.RemoteEnvironment.Open(ctx, spec)
	if err != nil {
		return Manifest{}, err
	}
	return e.pin(manifest), nil
}

// Manifest returns the pinned combined manifest.
func (e *ControlPlaneEnvironment) Manifest() Manifest {
	if !e.IsOpen() {
		return Manifest{}
	}
	e.pinnedMu.RLock()
	defer e.pinnedMu.RUnlock()
	return e.pinned.Clone()
}

// ExecuteCommand opens the combined environment if needed, then proxies the command.
func (e *ControlPlaneEnvironment) ExecuteCommand(ctx context.Context, request CommandRequest) (CommandResult, error) {
	if !e.IsOpen() {
		if _, err := e.Open(ctx, request.RunSpec); err != nil {
			return CommandResult{}, err
		}
	}
	return e.RemoteEnvironment.ExecuteCommand(ctx, request)
}

// ReloadPendingResources reloads the runner and pins the combined manifest again.
func (e *ControlPlaneEnvironment) ReloadPendingResources(ctx context.Context) (ReloadOutcome, error) {
	outcome, err := e.RemoteEnvironment.ReloadPendingResources(ctx)
	if err == nil && outcome.Reloaded {
		e.pin(e.RemoteEnvironment.Manifest())
	}
	return outcome, err
}

// ExecuteTool runs a control-plane tool here or proxies any other to the runner.
func (e *ControlPlaneEnvironment) ExecuteTool(ctx context.Context, request ToolRequest, updates ToolUpdateSink) (ToolExecution, error) {
	registered := slices.ContainsFunc(e.tools, func(tool tooltypes.Tool) bool { return tool.Name() == request.Name })
	if !registered {
		return e.RemoteEnvironment.ExecuteTool(ctx, request, updates)
	}
	if _, _, err := e.activeRunSnapshot(); err != nil {
		return ToolExecution{}, err
	}
	if denial := e.toolDenial(request.Name); denial != "" {
		return BlockedTurnTool(request.Name, request.Input, denial), nil
	}
	definition, offered := e.Manifest().ToolDefinition(request.Name)
	if !offered || definition.Placement != ToolPlacementControlPlane {
		return BlockedTurnTool(request.Name, request.Input, tooltypes.OutcomeBlocked), nil
	}
	return e.executeControlPlaneTool(ctx, definition.Tool, request)
}

// executeControlPlaneTool applies the runner's tool.call and tool.result hooks
// around a local call, so moving a tool here never bypasses extension policy.
func (e *ControlPlaneEnvironment) executeControlPlaneTool(ctx context.Context, tool tooltypes.Tool, request ToolRequest) (ToolExecution, error) {
	input, err := rawToolInput(request.Input)
	if err != nil {
		return ToolExecution{}, err
	}
	request.Input = string(input)
	decision, err := e.DispatchToolCall(ctx, request)
	if err != nil {
		return ToolExecution{}, err
	}
	request.Input = decision.Input

	execution := ToolExecution{Input: request.Input}
	if decision.Blocked {
		reason := decision.Reason
		if strings.TrimSpace(reason) == "" {
			reason = request.Name + " is not permitted"
		}
		execution.Result = tooltypes.NewBlockedToolResult(request.Name, reason)
		execution.FailureKind, execution.FailureOutcome = "blocked", "not_started"
	} else {
		execution.Result = runControlPlaneTool(ctx, tool, request.Input)
		if failure, ok := execution.Result.(tooltypes.ToolFailureProvider); ok {
			execution.FailureKind, execution.FailureOutcome = failure.ToolFailure()
		}
	}

	structured := execution.Result.StructuredData()
	if structured.ToolName == "" || structured.ToolName == "unknown" {
		structured.ToolName = request.Name
	}
	output, err := e.DispatchToolResult(ctx, ToolOutputRequest{
		Name:             request.Name,
		Input:            request.Input,
		ToolCallID:       request.ToolCallID,
		StructuredResult: structured,
	})
	if err != nil {
		return ToolExecution{}, err
	}
	if committer, ok := tool.(committingTool); ok && !execution.Result.IsError() {
		if err := committer.Commit(ctx); err != nil {
			return ToolExecution{}, err
		}
	}
	execution.StructuredResult = output.StructuredResult
	execution.Modified = output.Modified
	return execution, nil
}

func runControlPlaneTool(ctx context.Context, tool tooltypes.Tool, input string) tooltypes.ToolResult {
	if err := tool.ValidateInput(nil, input); err != nil {
		return tooltypes.BaseToolResult{
			Error:          err.Error(),
			FailureKind:    "invalid_input",
			FailureOutcome: "not_started",
		}
	}
	if result := tool.Execute(ctx, nil, input); result != nil {
		return result
	}
	return tooltypes.BaseToolResult{Error: tool.Name() + " returned no result"}
}

// pin adds the control-plane tools this run permits. Sorting keeps the list
// stable for provider prompt caches.
func (e *ControlPlaneEnvironment) pin(manifest Manifest) Manifest {
	for _, tool := range e.tools {
		if conditional, ok := tool.(conditionalTool); ok && !conditional.Available() {
			continue
		}
		if e.offersTool(tool.Name()) {
			manifest.Tools = append(manifest.Tools, newToolDefinition(tool, ToolPlacementControlPlane))
		}
	}
	slices.SortStableFunc(manifest.Tools, func(a, b ToolDefinition) int { return strings.Compare(a.Name, b.Name) })
	e.pinnedMu.Lock()
	defer e.pinnedMu.Unlock()
	e.pinned = manifest
	return manifest.Clone()
}
