package agentenv

import (
	"context"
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
// Scripts run here too when the runner can answer their calls, and otherwise on
// the runner. Control-plane tools execute without workspace state, so their
// ValidateInput and Execute methods receive a nil State.
type ControlPlaneEnvironment struct {
	*RemoteEnvironment
	tools        []tooltypes.Tool
	replacements []tooltypes.Tool
	extensions   []tooltypes.Tool
	finishResult ToolResultFinisher
	services     ToolServices

	pinnedMu sync.RWMutex
	pinned   Manifest
}

// ToolResultFinisher completes a script's result with central services, such as
// loading selected images for the model.
type ToolResultFinisher func(context.Context, runnerpayload.ToolExecuteResult) runnerpayload.ToolExecuteResult

// ToolServices adds the central services that one control-plane call may use.
type ToolServices func(ctx context.Context, toolName string) context.Context

// ControlPlaneOption configures a control-plane environment.
type ControlPlaneOption func(*ControlPlaneEnvironment)

// WithControlPlaneTools adds tools. Their names are reserved, so a runner tool
// with the same name fails visibly.
func WithControlPlaneTools(tools ...tooltypes.Tool) ControlPlaneOption {
	return func(environment *ControlPlaneEnvironment) {
		environment.tools = append(environment.tools, tools...)
	}
}

// WithControlPlaneReplacements runs tools here that the runner also offers. A
// runner that cannot answer scripts keeps its own, so scripts never lose them.
func WithControlPlaneReplacements(tools ...tooltypes.Tool) ControlPlaneOption {
	return func(environment *ControlPlaneEnvironment) {
		environment.replacements = append(environment.replacements, tools...)
	}
}

// WithDaemonExtensionTools adds tools of the daemon's own extensions. They take
// over the same tool of a runner extension, but never a built-in tool.
func WithDaemonExtensionTools(tools ...tooltypes.Tool) ControlPlaneOption {
	return func(environment *ControlPlaneEnvironment) {
		environment.extensions = append(environment.extensions, tools...)
	}
}

// WithToolResultFinisher completes script results before they reach the model.
func WithToolResultFinisher(finish ToolResultFinisher) ControlPlaneOption {
	return func(environment *ControlPlaneEnvironment) {
		environment.finishResult = finish
	}
}

// WithControlPlaneServices provides services to each control-plane tool call.
func WithControlPlaneServices(services ToolServices) ControlPlaneOption {
	return func(environment *ControlPlaneEnvironment) {
		environment.services = services
	}
}

// NewControlPlaneEnvironment wraps an unopened runner environment.
func NewControlPlaneEnvironment(runner *RemoteEnvironment, options ...ControlPlaneOption) *ControlPlaneEnvironment {
	environment := &ControlPlaneEnvironment{
		RemoteEnvironment: runner,
		tools:             []tooltypes.Tool{newReloadResourcesTool(runner)},
		replacements:      []tooltypes.Tool{&tools.CodeExecuteTool{}},
	}
	for _, option := range options {
		option(environment)
	}
	runner.scriptToolCalls = true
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
	definition, offered := e.Manifest().ToolDefinition(request.Name)
	central := offered && definition.Placement == ToolPlacementControlPlane
	registered := slices.ContainsFunc(e.tools, func(tool tooltypes.Tool) bool { return tool.Name() == request.Name })
	if !central && !registered {
		return e.RemoteEnvironment.ExecuteTool(ctx, request, updates)
	}
	if _, _, err := e.activeRunSnapshot(); err != nil {
		return ToolExecution{}, err
	}
	if denial := e.toolDenial(request.Name); denial != "" {
		return BlockedTurnTool(request.Name, request.Input, denial), nil
	}
	if !central {
		return BlockedTurnTool(request.Name, request.Input, tooltypes.OutcomeBlocked), nil
	}
	if request.Name == codeExecuteToolName {
		return e.executeScript(ctx, definition.Tool, request, updates)
	}
	execution, err := e.executeControlPlaneTool(ctx, definition.Tool, request, updates)
	// Only scripts read machine data. It must not enter history.
	execution.StructuredResult.Data = nil
	return execution, err
}

// executeControlPlaneTool applies the runner's tool hooks around a local call,
// so moving a tool here never bypasses extension policy.
func (e *ControlPlaneEnvironment) executeControlPlaneTool(ctx context.Context, tool tooltypes.Tool, request ToolRequest, updates ToolUpdateSink) (execution ToolExecution, err error) {
	started := time.Now()
	defer func() {
		telemetry.RecordToolExecution(ctx, request.Name, isScriptChild(ctx), time.Since(started), toolOutcome(ctx, execution, err))
	}()
	if e.services != nil {
		ctx = e.services(ctx, request.Name)
	}
	input, err := rawToolInput(request.Input)
	if err != nil {
		return ToolExecution{}, err
	}
	request.Input = string(input)
	hooks := e.toolHooks()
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
	if committer, ok := tool.(committingTool); ok && !execution.Result.IsError() {
		if err := committer.Commit(ctx); err != nil {
			return ToolExecution{}, err
		}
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
		Strict:           request.Strict,
	}
}

func namedStructuredResult(result tooltypes.ToolResult, name string) tooltypes.StructuredToolResult {
	structured := result.StructuredData()
	if structured.ToolName == "" || structured.ToolName == "unknown" {
		structured.ToolName = name
	}
	return structured
}

func toolOutcome(ctx context.Context, execution ToolExecution, err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded), execution.FailureKind == "timeout":
		return "timeout"
	case errors.Is(err, context.Canceled), errors.Is(ctx.Err(), context.Canceled), execution.FailureKind == "cancelled":
		return "cancelled"
	case execution.FailureKind == "blocked":
		return "blocked"
	case err != nil, execution.FailureKind != "", !execution.StructuredResult.Success:
		return "error"
	}
	return "success"
}

// pin adds the control-plane tools this run permits, and takes over those the
// runner offered for the daemon to run. Sorting keeps the list
// stable for provider prompt caches.
func (e *ControlPlaneEnvironment) pin(manifest Manifest) Manifest {
	if e.answersScripts() {
		for i, definition := range manifest.Tools {
			for _, tool := range e.replacements {
				if tool.Name() == definition.Name {
					manifest.Tools[i] = replacementDefinition(tool, manifest.Config)
				}
			}
		}
	}
	for _, tool := range e.tools {
		if conditional, ok := tool.(conditionalTool); ok && !conditional.Available() {
			continue
		}
		if e.offersTool(tool.Name()) {
			manifest.Tools = append(manifest.Tools, newToolDefinition(tool, ToolPlacementControlPlane))
		}
	}
	for _, tool := range e.extensions {
		index := slices.IndexFunc(manifest.Tools, func(definition ToolDefinition) bool { return definition.Name == tool.Name() })
		switch {
		case !e.offersTool(tool.Name()):
		case index < 0:
			manifest.Tools = append(manifest.Tools, replacementDefinition(tool, manifest.Config))
		case e.takesOver(tool.Name()):
			manifest.Tools[index] = replacementDefinition(tool, manifest.Config)
		}
	}
	slices.SortStableFunc(manifest.Tools, func(a, b ToolDefinition) int { return strings.Compare(a.Name, b.Name) })
	e.pinnedMu.Lock()
	defer e.pinnedMu.Unlock()
	e.pinned = manifest
	return manifest.Clone()
}

// replacementDefinition describes a tool as the runner would have.
func replacementDefinition(tool tooltypes.Tool, config *EnvironmentConfig) ToolDefinition {
	definition := newToolDefinition(tool, ToolPlacementControlPlane)
	if config != nil && config.CodeMode != "" {
		if notes := tooltypes.CodeModeDescriptionForTool(tool); notes != "" {
			definition.Description += "\n\n" + notes
		}
	}
	return definition
}
