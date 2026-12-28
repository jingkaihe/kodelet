package agentenv

import (
	"context"
	stderrors "errors"
	"slices"
	"strings"
	"sync"
	"time"

	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/telemetry"
	"github.com/jingkaihe/kodelet/pkg/tools"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

// ControlPlaneEnvironment adds tools that run beside central conversation state
// to a runner's environment. The model and its scripts see one list of tools,
// and ExecuteTool sends each call to the side that owns the tool.
//
// Control-plane tools have no workspace, so their ValidateInput and Execute
// methods receive a nil State.
type ControlPlaneEnvironment struct {
	*RemoteEnvironment
	options ControlPlaneOptions

	pinnedMu sync.RWMutex
	pinned   Manifest
}

// ControlPlaneOptions connects an environment to central services.
type ControlPlaneOptions struct {
	// Tools are built-in tools for this conversation, such as its project's data.
	Tools []tooltypes.Tool
	// Extensions returns the current tools of the daemon's own extensions. They
	// only add tools, so a runner whose extension stays there keeps its own.
	Extensions func() []tooltypes.Tool
	// ReloadExtensions restarts the daemon's own extensions, or changes nothing if
	// it returns an error.
	ReloadExtensions func(context.Context) error
	// Services adds the central services that one control-plane call may use.
	Services func(ctx context.Context, toolName string) context.Context
	// FinishResult completes a script's result, such as by loading the images
	// it selected for the model.
	FinishResult func(context.Context, runnerpayload.ToolExecuteResult) runnerpayload.ToolExecuteResult
}

// NewControlPlaneEnvironment wraps an unopened runner environment.
func NewControlPlaneEnvironment(runner *RemoteEnvironment, options ControlPlaneOptions) *ControlPlaneEnvironment {
	return &ControlPlaneEnvironment{RemoteEnvironment: runner, options: options}
}

// Open opens the runner's environment and pins the combined manifest.
func (e *ControlPlaneEnvironment) Open(ctx context.Context, spec RunSpec) (Manifest, error) {
	var reloadErr error
	if spec.Reload && e.options.ReloadExtensions != nil {
		// Reload these first, so that a broken extension on the runner cannot stop it.
		reloadErr = e.options.ReloadExtensions(ctx)
	}
	manifest, err := e.RemoteEnvironment.Open(ctx, spec)
	if reloadErr != nil {
		err = stderrors.Join(err, errors.Wrap(reloadErr, "the server's extensions were not reloaded and keep running as before"))
	}
	if err != nil {
		return Manifest{}, err // The caller closes the runner's environment.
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

// ReloadPendingResources reloads both sides and pins the combined manifest again.
func (e *ControlPlaneEnvironment) ReloadPendingResources(ctx context.Context) (ReloadOutcome, error) {
	outcome, err := e.RemoteEnvironment.ReloadPendingResources(ctx)
	if err != nil || !outcome.Reloaded {
		return outcome, err
	}
	if e.options.ReloadExtensions != nil {
		if err := e.options.ReloadExtensions(ctx); err != nil {
			if ctx.Err() != nil {
				return ReloadOutcome{}, ctx.Err()
			}
			outcome.Message += "\nThe server's extensions were not reloaded and keep running as before:\n" + err.Error()
			outcome.Display = "Resources reloaded; some extensions failed to start"
		}
	}
	e.pin(e.RemoteEnvironment.Manifest())
	return outcome, nil
}

// pin adds the control-plane tools this run permits to the runner's. It only
// takes over code_execute, because code mode is a runner setting. Sorting keeps
// provider prompt caches stable.
func (e *ControlPlaneEnvironment) pin(manifest Manifest) Manifest {
	wire, config := e.runnerManifest()
	define := func(tool tooltypes.Tool) ToolDefinition {
		definition := newToolDefinition(tool, ToolPlacementControlPlane)
		if notes := tooltypes.CodeModeDescriptionForTool(tool); notes != "" && manifest.Config.CodeMode != "" {
			definition.Description += "\n\n" + notes
		}
		return definition
	}
	index := func(name string) int {
		return slices.IndexFunc(manifest.Tools, func(definition ToolDefinition) bool { return definition.Name == name })
	}
	put := func(tool tooltypes.Tool) {
		if !config.EnvironmentOptions().ToolAllowed(tool.Name()) || !wire.Config.Options.ToolAllowed(tool.Name()) {
			return
		}
		if i := index(tool.Name()); i >= 0 {
			manifest.Tools[i] = define(tool)
		} else {
			manifest.Tools = append(manifest.Tools, define(tool))
		}
	}
	if e.options.Extensions != nil {
		for _, tool := range e.options.Extensions() {
			if index(tool.Name()) < 0 {
				put(tool)
			}
		}
	}
	for _, tool := range e.options.Tools {
		put(tool)
	}
	if index(codeExecuteToolName) >= 0 {
		put(&tools.CodeExecuteTool{})
	}
	if wire.Capabilities.EnvironmentReload {
		put(newReloadResourcesTool())
	}
	slices.SortStableFunc(manifest.Tools, func(a, b ToolDefinition) int { return strings.Compare(a.Name, b.Name) })
	e.pinnedMu.Lock()
	defer e.pinnedMu.Unlock()
	e.pinned = manifest
	return manifest.Clone()
}

// ExecuteTool runs a control-plane tool here or proxies any other to the runner.
func (e *ControlPlaneEnvironment) ExecuteTool(ctx context.Context, request ToolRequest, updates ToolUpdateSink) (ToolExecution, error) {
	definition, offered := e.Manifest().ToolDefinition(request.Name)
	if !offered || definition.Placement != ToolPlacementControlPlane {
		return e.RemoteEnvironment.ExecuteTool(ctx, request, updates)
	}
	if _, _, err := e.activeRunSnapshot(); err != nil {
		return ToolExecution{}, err
	}
	if denial := e.toolDenial(request.Name); denial != "" {
		return BlockedTurnTool(request.Name, request.Input, denial), nil
	}
	if request.Name == codeExecuteToolName {
		return e.executeScript(ctx, definition.Tool, request, updates)
	}
	execution, err := e.executeControlPlaneTool(ctx, definition.Tool, request, updates)
	if !request.Script {
		// Only scripts read machine data. It must not enter history.
		execution.StructuredResult.Data = nil
	}
	return execution, err
}

// executeControlPlaneTool applies the runner's tool hooks around a local call,
// so moving a tool here never bypasses extension policy.
func (e *ControlPlaneEnvironment) executeControlPlaneTool(ctx context.Context, tool tooltypes.Tool, request ToolRequest, updates ToolUpdateSink) (execution ToolExecution, err error) {
	started := time.Now()
	defer func() {
		telemetry.RecordToolExecution(ctx, request.Name, request.Script, time.Since(started),
			ToolOutcome(ctx, err, execution.FailureKind, execution.StructuredResult.Success))
	}()
	if e.options.Services != nil {
		ctx = e.options.Services(ctx, request.Name)
	}
	input, err := rawToolInput(request.Input)
	if err != nil {
		return ToolExecution{}, err
	}
	request.Input = string(input)
	hooks := runnerpayload.ToolHooks{Subscribed: true} // Unknown: ask, and show no partial output.
	if wire, _ := e.runnerManifest(); wire.ToolHooks != nil {
		hooks = *wire.ToolHooks
	}
	decision := ToolCallDecision{Input: request.Input}
	if hooks.Subscribed {
		if decision, err = e.DispatchToolCall(ctx, request); err != nil {
			return ToolExecution{}, err
		}
	}
	request.Input = decision.Input

	execution = ToolExecution{Input: request.Input}
	if decision.Blocked {
		reason := decision.Reason
		if strings.TrimSpace(reason) == "" {
			reason = request.Name + " is not permitted"
		}
		execution.Result = tooltypes.NewBlockedToolResult(request.Name, reason)
		execution.FailureKind, execution.FailureOutcome = "blocked", "not_started"
	} else {
		execution.Result = tools.RunToolImplementationWithUpdates(ctx, nil, tool, request.Input, e.controlPlaneUpdates(ctx, request, hooks, updates))
		if failure, ok := execution.Result.(tooltypes.ToolFailureProvider); ok {
			execution.FailureKind, execution.FailureOutcome = failure.ToolFailure()
		}
	}

	execution.StructuredResult = namedStructuredResult(execution.Result, request.Name)
	if hooks.Subscribed {
		output, err := e.DispatchToolResult(ctx, toolOutputRequest(request, execution.StructuredResult))
		if err != nil {
			return ToolExecution{}, err
		}
		// Keep machine data only while it still matches what the hooks accepted.
		if output.Modified {
			execution.StructuredResult, execution.Modified = output.StructuredResult, true
			execution.StructuredResult.Data = nil
		}
	}
	if request.Name == ReloadResourcesToolName && !execution.Result.IsError() {
		return execution, e.queueReload(ctx)
	}
	return execution, nil
}

// controlPlaneUpdates applies tool.update hooks to partial output. It returns
// nil when showing partial output could bypass a policy on final results.
func (e *ControlPlaneEnvironment) controlPlaneUpdates(ctx context.Context, request ToolRequest, hooks runnerpayload.ToolHooks, updates ToolUpdateSink) tooltypes.ToolUpdateCallback {
	if updates == nil || (hooks.Subscribed && !hooks.Updates) {
		return nil
	}
	return func(result tooltypes.ToolResult) {
		update := ToolUpdate{Input: request.Input, Result: result, StructuredResult: namedStructuredResult(result, request.Name)}
		if hooks.Subscribed {
			output, err := e.DispatchToolUpdate(ctx, toolOutputRequest(request, update.StructuredResult))
			if err != nil || !output.Accepted {
				return
			}
			if output.Modified {
				update.Input, update.Modified, update.StructuredResult = "", true, output.StructuredResult
			}
		}
		updates(update)
	}
}

// toolOutputRequest never sends machine data to hooks, which only see display output.
func toolOutputRequest(request ToolRequest, structured tooltypes.StructuredToolResult) ToolOutputRequest {
	structured.Data = nil
	return ToolOutputRequest{
		Name:             request.Name,
		Input:            request.Input,
		ToolCallID:       request.ToolCallID,
		StructuredResult: structured,
		Script:           request.Script,
	}
}

func namedStructuredResult(result tooltypes.ToolResult, name string) tooltypes.StructuredToolResult {
	structured := result.StructuredData()
	if structured.ToolName == "" || structured.ToolName == "unknown" {
		structured.ToolName = name
	}
	return structured
}

// ToolOutcome classifies a finished call for metrics, wherever it ran.
func ToolOutcome(ctx context.Context, err error, failureKind string, success bool) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded), failureKind == "timeout":
		return "timeout"
	case errors.Is(err, context.Canceled), errors.Is(ctx.Err(), context.Canceled), failureKind == "cancelled":
		return "cancelled"
	case failureKind == "blocked":
		return "blocked"
	case err != nil, failureKind != "", !success:
		return "error"
	}
	return "success"
}
