package agentenv

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/invopop/jsonschema"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
)

// RemoteController is the control-plane runner API used by RemoteEnvironment.
// ReloadRun belongs to this interface so controller decorators preserve it;
// runner support is negotiated separately through the manifest capability.
type RemoteController interface {
	OpenRun(ctx context.Context, runnerID string, params protocol.RunOpenParams) (runnerpayload.Manifest, error)
	ReloadRun(ctx context.Context, params protocol.RunReloadParams) (runnerpayload.RunReloadResult, error)
	CallRun(ctx context.Context, runID, method string, params any, result any) error
	ExecuteTool(ctx context.Context, params runnerpayload.ToolExecuteParams, updates func(runnerpayload.ToolUpdateParams)) (runnerpayload.ToolExecuteResult, error)
	CancelRun(ctx context.Context, runID, reason string) error
	CloseRun(ctx context.Context, runID string, status protocol.RunStatus, runErr error) error
	CloseRunWithOutcome(ctx context.Context, runID string, outcome llmtypes.AgentRunOutcome) error
}

// RemoteEnvironmentOption configures a remote runner environment.
type RemoteEnvironmentOption func(*RemoteEnvironment)

// WithRemoteClientCapabilities advertises the client UI attached to remote runs.
func WithRemoteClientCapabilities(capabilities protocol.ClientCapabilities) RemoteEnvironmentOption {
	return func(environment *RemoteEnvironment) {
		environment.clientCapabilities = capabilities
	}
}

// WithRemoteProject offers the tools of the conversation's project.
func WithRemoteProject(project *protocol.ProjectGrant) RemoteEnvironmentOption {
	return func(environment *RemoteEnvironment) {
		environment.project = project
	}
}

// WithRemoteSessionExtensions attaches client callbacks to this environment only.
func WithRemoteSessionExtensions(attachment *protocol.SessionExtensions) RemoteEnvironmentOption {
	return func(environment *RemoteEnvironment) {
		if attachment != nil {
			environment.sessionExtensions = &protocol.SessionExtensions{
				ID: attachment.ID, ExtensionIDs: append([]string(nil), attachment.ExtensionIDs...),
			}
		}
	}
}

// WithRemoteModelProfile overrides only the runner's environment selector. The
// trusted server uses this for embedded snapshot fallback without changing the
// resolved model configuration or its immutable saved profile identity.
func WithRemoteModelProfile(profile string) RemoteEnvironmentOption {
	profile = strings.TrimSpace(profile)
	return func(environment *RemoteEnvironment) {
		environment.modelProfile = &profile
	}
}

// WithRemoteRunIDGenerator overrides opaque run ID generation, primarily for tests.
func WithRemoteRunIDGenerator(generate func() (string, error)) RemoteEnvironmentOption {
	return func(environment *RemoteEnvironment) {
		if generate != nil {
			environment.newRunID = generate
		}
	}
}

// RemoteEnvironment proxies a run-scoped agent environment to one registered runner.
type RemoteEnvironment struct {
	mu                 sync.RWMutex
	controller         RemoteController
	runnerID           string
	modelProfile       *string
	clientCapabilities protocol.ClientCapabilities
	sessionExtensions  *protocol.SessionExtensions
	project            *protocol.ProjectGrant
	reservedToolNames  []string // Names the control plane keeps for its own tools.
	scriptToolCalls    bool     // The control plane can run scripts itself.
	newRunID           func() (string, error)
	runID              string
	manifest           Manifest
	wireManifest       runnerpayload.Manifest
	turnTools          TurnTools
	opened             bool
	opening            bool
	closing            bool
	reloading          bool
	reloadPending      bool
	reloadFailed       bool
	hostConfig         llmtypes.Config
}

// NewRemoteEnvironment creates an unopened environment bound to one stable runner ID.
func NewRemoteEnvironment(controller RemoteController, runnerID string, options ...RemoteEnvironmentOption) *RemoteEnvironment {
	environment := &RemoteEnvironment{
		controller: controller,
		runnerID:   strings.TrimSpace(runnerID),
		newRunID:   newRemoteRunID,
	}
	for _, option := range options {
		if option != nil {
			option(environment)
		}
	}
	return environment
}

// Open reserves runner capacity and pins the returned environment manifest.
func (e *RemoteEnvironment) Open(ctx context.Context, spec RunSpec) (Manifest, error) {
	spec = spec.Clone()
	if e == nil || e.controller == nil {
		return Manifest{}, errors.New("remote environment controller is required")
	}
	if e.runnerID == "" {
		return Manifest{}, errors.New("remote runner id is required")
	}
	if strings.TrimSpace(spec.ConversationID) == "" {
		return Manifest{}, errors.New("remote conversation id is required")
	}

	e.mu.Lock()
	if e.opened || e.opening || e.closing || e.reloading {
		e.mu.Unlock()
		return Manifest{}, errors.New("remote environment is already active")
	}
	e.opening = true
	e.mu.Unlock()

	runID, err := e.newRunID()
	if err != nil {
		e.finishOpenFailure()
		return Manifest{}, errors.Wrap(err, "failed to generate remote run id")
	}
	// Keep model identity separate from the embedded runner's configuration
	// lookup, which can select shared settings for extension or removed profiles.
	params := protocol.RunOpenParams{
		Reload:        spec.Reload,
		CodeExecution: true,
		// Bare runner environments have nowhere to run a script in the daemon.
		ScriptToolCalls: e.scriptToolCalls,
		RunID:           runID,
		ConversationID:  spec.ConversationID,
		CWD:             strings.TrimSpace(spec.Config.WorkingDirectory),
		ExpectedCWD:     strings.TrimSpace(spec.ExpectedWorkingDirectory),
		ConfigProfile:   e.modelProfile,
		ToolMode:        spec.Config.ExtensionToolMode,
		Agent: protocol.AgentDescriptor{
			Provider:           spec.Config.Provider,
			Model:              spec.Config.Model,
			Profile:            strings.TrimSpace(spec.Config.Profile),
			EnvironmentProfile: spec.EnvironmentProfile,
			RecipeName:         spec.Config.RecipeName,
			InvokedBy:          firstNonEmpty(spec.InvokedBy, "main"),
		},
		ClientCapabilities: e.clientCapabilities,
		SessionExtensions:  e.sessionExtensions,
		Project:            e.project,
		Options:            spec.Config.RunnerOptions(),
		EnvironmentReload:  true,
		ReservedToolNames:  slices.Clone(e.reservedToolNames),
	}
	wireManifest, err := e.controller.OpenRun(ctx, e.runnerID, params)
	if err != nil {
		e.finishOpenFailure()
		return Manifest{}, err
	}
	manifest, err := e.convertManifest(wireManifest, spec.Config)
	if err != nil {
		closeCtx := context.WithoutCancel(ctx)
		_ = e.controller.CloseRun(closeCtx, runID, protocol.RunStatusFailed, err)
		e.finishOpenFailure()
		return Manifest{}, err
	}

	e.mu.Lock()
	e.runID = runID
	e.manifest = manifest
	e.wireManifest = wireManifest
	e.hostConfig = spec.Config.Clone()
	e.reloadPending = false
	e.reloadFailed = false
	e.opened = true
	e.opening = false
	e.mu.Unlock()
	return manifest.Clone(), nil
}

func (e *RemoteEnvironment) finishOpenFailure() {
	e.mu.Lock()
	e.opening = false
	e.mu.Unlock()
}

// IsOpen reports whether a remote run lease is active.
func (e *RemoteEnvironment) IsOpen() bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.opened
}

// Manifest returns the manifest pinned by run.open.
func (e *RemoteEnvironment) Manifest() Manifest {
	if e == nil {
		return Manifest{}
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.manifest.Clone()
}

// RunID returns the active opaque control-plane run ID.
func (e *RemoteEnvironment) RunID() string {
	if e == nil {
		return ""
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.runID
}

// ExecuteCommand proxies workspace and extension slash commands to the active runner.
func (e *RemoteEnvironment) ExecuteCommand(ctx context.Context, request CommandRequest) (CommandResult, error) {
	if !e.IsOpen() {
		if _, err := e.Open(ctx, request.RunSpec); err != nil {
			return CommandResult{}, err
		}
	}
	runID, revision, err := e.activeRunSnapshot()
	if err != nil {
		return CommandResult{}, err
	}
	var result runnerpayload.CommandExecuteResult
	if err := e.controller.CallRun(ctx, runID, protocol.MethodCommandExecute, runnerpayload.CommandExecuteParams{
		EnvironmentRevision: revision,
		RunID:               runID,
		Message:             request.Message,
	}, &result); err != nil {
		return CommandResult{}, err
	}
	if result.Matched && result.Action == string(CommandActionRunAgent) {
		e.mu.Lock()
		e.hostConfig.RecipeName = result.RecipeName
		e.hostConfig.AllowedTools = slices.Clone(result.AllowedTools)
		e.hostConfig.RecipeToolRestriction = len(result.AllowedTools) > 0
		e.mu.Unlock()
	}
	return CommandResult{
		Matched:         result.Matched,
		Action:          CommandAction(result.Action),
		CommandName:     result.CommandName,
		Response:        result.Response,
		Prompt:          result.Prompt,
		Display:         result.Display,
		DisplayOverride: result.DisplayOverride,
		RecipeName:      result.RecipeName,
		AllowedTools:    slices.Clone(result.AllowedTools),
	}, nil
}

// ProcessUserMessage applies runner-owned user.message handlers.
func (e *RemoteEnvironment) ProcessUserMessage(ctx context.Context, message string) (string, error) {
	result, err := e.dispatchLifecycle(ctx, runnerpayload.LifecycleDispatchParams{Event: runnerpayload.LifecycleUserMessage, Message: message})
	if err != nil {
		return "", err
	}
	if result.Blocked {
		return "", errors.Errorf("message blocked by extension: %s", result.Reason)
	}
	return result.Message, nil
}

// DispatchAgentStart applies runner-owned agent.start handlers.
func (e *RemoteEnvironment) DispatchAgentStart(ctx context.Context) error {
	_, err := e.dispatchLifecycle(ctx, runnerpayload.LifecycleDispatchParams{Event: runnerpayload.LifecycleAgentStart})
	return err
}

// DispatchTurnStart applies runner-owned turn.start handlers.
func (e *RemoteEnvironment) DispatchTurnStart(ctx context.Context, turnNumber int) error {
	_, err := e.dispatchLifecycle(ctx, runnerpayload.LifecycleDispatchParams{Event: runnerpayload.LifecycleTurnStart, TurnNumber: turnNumber})
	return err
}

// ProcessAgentInit applies runner-owned system prompt and tool-list patches.
func (e *RemoteEnvironment) ProcessAgentInit(ctx context.Context, systemPrompt string, allowedTools []string) (AgentInitDecision, error) {
	result, err := e.dispatchLifecycle(ctx, runnerpayload.LifecycleDispatchParams{
		Event:        runnerpayload.LifecycleAgentInit,
		SystemPrompt: systemPrompt,
		AllowedTools: slices.Clone(allowedTools),
	})
	if err != nil {
		return AgentInitDecision{}, err
	}
	decision := AgentInitDecision{
		SystemPrompt:  result.SystemPrompt,
		AllowedTools:  append([]string{}, result.AllowedTools...),
		ToolsModified: result.ToolsModified,
	}
	e.mu.Lock()
	e.turnTools = decision.TurnTools()
	e.mu.Unlock()
	return decision, nil
}

// DispatchTurnEnd applies runner-owned turn.end handlers.
func (e *RemoteEnvironment) DispatchTurnEnd(ctx context.Context, finalOutput string, turnCount int) ([]extensions.FollowUpMessage, error) {
	e.mu.RLock()
	noSubscribers := e.opened && !e.closing && !e.reloading && !e.reloadFailed &&
		e.wireManifest.TurnEndSubscribed != nil && !*e.wireManifest.TurnEndSubscribed
	e.mu.RUnlock()
	if noSubscribers {
		return nil, ctx.Err()
	}
	result, err := e.dispatchLifecycle(ctx, runnerpayload.LifecycleDispatchParams{
		Event:       runnerpayload.LifecycleTurnEnd,
		FinalOutput: finalOutput,
		TurnCount:   turnCount,
	})
	if err != nil {
		return nil, err
	}
	return remoteFollowUps(ctx, result), nil
}

// DispatchAgentEnd applies runner-owned agent.end handlers.
func (e *RemoteEnvironment) DispatchAgentEnd(ctx context.Context, messages []llmtypes.Message) ([]extensions.FollowUpMessage, error) {
	result, err := e.dispatchLifecycle(ctx, runnerpayload.LifecycleDispatchParams{
		Event:    runnerpayload.LifecycleAgentEnd,
		Messages: slices.Clone(messages),
	})
	if err != nil {
		return nil, err
	}
	return remoteFollowUps(ctx, result), nil
}

func remoteFollowUps(ctx context.Context, result runnerpayload.LifecycleDispatchResult) []extensions.FollowUpMessage {
	if result.FollowUps != nil {
		return slices.Clone(result.FollowUps)
	}
	// Old runners did not transmit extension identity. Use an explicit host-owned
	// label rather than presenting these messages as human input or guessing an ID.
	var messages []extensions.FollowUpMessage
	for _, text := range result.FollowUpMessages {
		message := extensions.FollowUp{Text: text, Visibility: "visible"}
		if !message.Valid() {
			logger.G(ctx).WithField("extension", "legacy-runner").Warn("extension follow-up rejected: blank text")
			continue
		}
		messages = append(messages, extensions.FollowUpMessage{FollowUp: message, ExtensionID: "legacy-runner"})
	}
	return messages
}

// DispatchToolCall proxies tool.call extension policy without executing the tool.
func (e *RemoteEnvironment) DispatchToolCall(ctx context.Context, request ToolRequest) (ToolCallDecision, error) {
	input, err := rawToolInput(request.Input)
	if err != nil {
		return ToolCallDecision{}, err
	}
	result, err := e.dispatchLifecycle(ctx, runnerpayload.LifecycleDispatchParams{
		Event:      runnerpayload.LifecycleToolCall,
		ToolName:   request.Name,
		ToolInput:  input,
		ToolCallID: request.ToolCallID,
		Strict:     request.Strict,
	})
	if err != nil {
		return ToolCallDecision{}, err
	}
	effectiveInput := request.Input
	if len(result.ToolInput) > 0 {
		effectiveInput = string(result.ToolInput)
	}
	return ToolCallDecision{Blocked: result.Blocked, Reason: result.Reason, Input: effectiveInput}, nil
}

// DispatchToolUpdate proxies extension policy for a transient tool result.
func (e *RemoteEnvironment) DispatchToolUpdate(ctx context.Context, request ToolOutputRequest) (ToolOutputDecision, error) {
	return e.dispatchToolOutput(ctx, runnerpayload.LifecycleToolUpdate, request)
}

// DispatchToolResult proxies extension policy for an authoritative tool result.
func (e *RemoteEnvironment) DispatchToolResult(ctx context.Context, request ToolOutputRequest) (ToolOutputDecision, error) {
	return e.dispatchToolOutput(ctx, runnerpayload.LifecycleToolResult, request)
}

func (e *RemoteEnvironment) dispatchToolOutput(ctx context.Context, event runnerpayload.LifecycleEvent, request ToolOutputRequest) (ToolOutputDecision, error) {
	input, err := rawToolInput(request.Input)
	if err != nil {
		return ToolOutputDecision{}, err
	}
	structured := request.StructuredResult
	result, err := e.dispatchLifecycle(ctx, runnerpayload.LifecycleDispatchParams{
		Event:            event,
		ToolName:         request.Name,
		ToolInput:        input,
		ToolCallID:       request.ToolCallID,
		StructuredResult: &structured,
		Strict:           request.Strict,
	})
	if err != nil {
		return ToolOutputDecision{}, err
	}
	if result.StructuredResult == nil {
		return ToolOutputDecision{}, errors.New("runner lifecycle response omitted structured result")
	}
	return ToolOutputDecision{
		StructuredResult: *result.StructuredResult,
		Modified:         result.Modified,
		Accepted:         result.Accepted,
	}, nil
}

// CanStreamToolUpdates reports the capability pinned in the active manifest.
func (e *RemoteEnvironment) CanStreamToolUpdates() bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.opened && e.wireManifest.Capabilities.ToolUpdates
}

// ExecuteTool performs one complete runner-side tool lifecycle.
func (e *RemoteEnvironment) ExecuteTool(ctx context.Context, request ToolRequest, updates ToolUpdateSink) (ToolExecution, error) {
	runID, revision, err := e.activeRunSnapshot()
	if err != nil {
		return ToolExecution{}, err
	}
	e.mu.RLock()
	turnTools, config := e.turnTools, e.hostConfig
	capabilities, digest := e.wireManifest.Capabilities, e.wireManifest.Digest
	e.mu.RUnlock()
	if !turnTools.Allows(request.Name) {
		return BlockedTurnTool(request.Name, request.Input, turnTools.Denial(config, request.Name)), nil
	}
	input, err := rawToolInput(request.Input)
	if err != nil {
		return ToolExecution{}, err
	}
	params := runnerpayload.ToolExecuteParams{
		EnvironmentRevision: revision,
		RunID:               runID,
		ToolCallID:          request.ToolCallID,
		Name:                request.Name,
		Input:               input,
		CallableTools:       request.CallableTools,
	}
	if request.Name == "code_execute" {
		if !capabilities.CodeExecution || request.CallableTools == nil {
			return ToolExecution{}, errors.New("runner does not support authorized code execution")
		}
		if turnTools != nil {
			callable := slices.DeleteFunc(slices.Clone(*request.CallableTools), func(name string) bool {
				return !turnTools.Allows(name)
			})
			params.CallableTools = &callable
		}
		params.ManifestDigest = digest
	}
	var updateCallback func(runnerpayload.ToolUpdateParams)
	if updates != nil && capabilities.ToolUpdates {
		updateCallback = func(update runnerpayload.ToolUpdateParams) {
			updates(ToolUpdate{
				Result:           newRemoteToolResult(update.Result),
				StructuredResult: update.Result.Structured,
				Modified:         update.Modified,
			})
		}
	}
	result, err := e.controller.ExecuteTool(ctx, params, updateCallback)
	if err != nil {
		var rpcErr *protocol.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrorCodeUnavailable && rpcErr.Reason() == protocol.ErrorReasonResultTooLarge {
			toolResult := tooltypes.BaseToolResult{Error: rpcErr.Message}
			structured := toolResult.StructuredData()
			structured.ToolName = request.Name
			return ToolExecution{
				Input:            request.Input,
				Result:           toolResult,
				StructuredResult: structured,
			}, nil
		}
		return ToolExecution{}, err
	}
	effectiveInput := request.Input
	if len(result.Input) > 0 {
		effectiveInput = string(result.Input)
	}
	return ToolExecution{
		Input:            effectiveInput,
		Result:           newRemoteToolResult(result.Result),
		StructuredResult: result.Result.Structured,
		Modified:         result.Modified,
	}, nil
}

// Close records a successful remote run and releases its runner lease.
func (e *RemoteEnvironment) Close(ctx context.Context) error {
	return e.CloseWithError(ctx, nil)
}

// CloseWithError records the terminal run outcome and releases its runner lease.
func (e *RemoteEnvironment) CloseWithError(ctx context.Context, runErr error) error {
	return e.CloseWithOutcome(ctx, llmtypes.NewAgentRunOutcome(runErr, ""))
}

// CloseWithOutcome reports the termination outcome to runner-owned cleanup hooks.
func (e *RemoteEnvironment) CloseWithOutcome(ctx context.Context, outcome llmtypes.AgentRunOutcome) error {
	if e == nil || e.controller == nil {
		return nil
	}
	e.mu.Lock()
	if !e.opened || e.closing {
		e.mu.Unlock()
		return nil
	}
	e.closing = true
	runID := e.runID
	reloadFailed := e.reloadFailed
	e.mu.Unlock()

	// The runner bounds each termination notification handler independently; their budgets add up.
	// Do not impose a shared RPC deadline that could expire before all handlers finish.
	ctx = context.WithoutCancel(ctx)
	if reloadFailed && outcome.Status == llmtypes.AgentRunStatusSucceeded {
		outcome = llmtypes.NewAgentRunOutcome(errors.New("resource reload failed"), "")
	}
	var cancelErr error
	if outcome.Status == llmtypes.AgentRunStatusCanceled || reloadFailed {
		cancelErr = e.controller.CancelRun(ctx, runID, outcome.Error)
	}
	closeErr := e.controller.CloseRunWithOutcome(ctx, runID, outcome)

	e.mu.Lock()
	e.runID = ""
	e.manifest = Manifest{}
	e.wireManifest = runnerpayload.Manifest{}
	e.turnTools = nil
	e.opened = false
	e.closing = false
	e.reloadPending = false
	e.mu.Unlock()
	if closeErr != nil {
		return closeErr
	}
	return cancelErr
}

func (e *RemoteEnvironment) activeRunSnapshot() (string, int64, error) {
	if e == nil {
		return "", 0, errors.New("remote environment is required")
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !e.opened || e.closing || e.runID == "" {
		return "", 0, errors.New("remote environment is not open")
	}
	if e.reloading || e.reloadFailed {
		return "", 0, errors.New("remote environment is reloading or reload failed")
	}
	return e.runID, e.wireManifest.EnvironmentRevision, nil
}

// toolHooks reports whether tool hooks need a request to the runner, and
// whether partial output may be shown. Unknown means hooks but no partial output.
func (e *RemoteEnvironment) toolHooks() runnerpayload.ToolHooks {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.wireManifest.ToolHooks == nil {
		return runnerpayload.ToolHooks{Subscribed: true}
	}
	return *e.wireManifest.ToolHooks
}

func (e *RemoteEnvironment) modelName() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.hostConfig.Model
}

// takesOver reports whether a daemon extension's tool replaces the runner's. A
// runner that runs scripts itself keeps its own, which its scripts can reach.
func (e *RemoteEnvironment) takesOver(name string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	capabilities := e.wireManifest.Capabilities
	if capabilities.CodeExecution && !capabilities.ScriptToolCalls {
		return false
	}
	return slices.ContainsFunc(e.wireManifest.Tools, func(definition runnerpayload.ToolDefinition) bool {
		return definition.Name == name && definition.ExtensionID != ""
	})
}

// answersScripts reports whether this run's runner can serve scripts in the daemon.
func (e *RemoteEnvironment) answersScripts() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.wireManifest.Capabilities.ScriptToolCalls
}

// offersTool applies the request's and the runner's tool policy to a
// control-plane tool, as run.open does for the runner's own.
func (e *RemoteEnvironment) offersTool(name string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.hostConfig.EnvironmentOptions().ToolAllowed(name) && e.wireManifest.Config.Options.ToolAllowed(name)
}

// toolDenial reports why this turn may not call a control-plane tool.
func (e *RemoteEnvironment) toolDenial(name string) tooltypes.ToolOutcome {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.turnTools.Denial(e.hostConfig, name)
}

func (e *RemoteEnvironment) dispatchLifecycle(ctx context.Context, params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
	runID, revision, err := e.activeRunSnapshot()
	if err != nil {
		return runnerpayload.LifecycleDispatchResult{}, err
	}
	params.RunID = runID
	params.EnvironmentRevision = revision
	var result runnerpayload.LifecycleDispatchResult
	if err := e.controller.CallRun(ctx, runID, protocol.MethodLifecycleDispatch, params, &result); err != nil {
		return runnerpayload.LifecycleDispatchResult{}, err
	}
	return result, nil
}

func (e *RemoteEnvironment) convertManifest(wire runnerpayload.Manifest, config llmtypes.Config) (Manifest, error) {
	if wire.Config.CodeMode == "only" && !wire.Capabilities.CodeExecution &&
		!config.ExecutionOptions.ToolsDisabled() && !wire.Config.Options.ToolsDisabled() {
		return Manifest{}, errors.New("code_mode only requires a runner with code execution support; upgrade the runner or use code_mode on/off")
	}
	contexts := make(map[string]string, len(wire.ContextFiles))
	for _, contextFile := range wire.ContextFiles {
		path := strings.TrimSpace(contextFile.Path)
		if path == "" {
			return Manifest{}, errors.New("runner manifest contains a context file without a path")
		}
		if _, exists := contexts[path]; exists {
			return Manifest{}, errors.Errorf("runner manifest contains duplicate context path %s", path)
		}
		if contextFile.Digest != remoteContentDigest(contextFile.Content) {
			return Manifest{}, errors.Errorf("runner context digest does not match content for %s", path)
		}
		contexts[path] = contextFile.Content
	}

	policy := config.EnvironmentOptions()
	definitions := make([]ToolDefinition, 0, len(wire.Tools))
	for _, definition := range wire.Tools {
		if definition.Name == "code_execute" && !wire.Capabilities.CodeExecution {
			continue
		}
		if !policy.ToolAllowed(definition.Name) {
			continue
		}
		proxy := newRemoteToolProxy(definition)
		definitions = append(definitions, ToolDefinition{
			Name:         definition.Name,
			Description:  definition.Description,
			InputSchema:  cloneJSONMap(definition.InputSchema),
			OutputSchema: cloneJSONMap(definition.OutputSchema),
			Group:        definition.Group,
			Short:        definition.Short,
			ModelOnly:    definition.ModelOnly,
			Placement:    ToolPlacementEnvironment,
			Tool:         proxy,
		})
	}

	return Manifest{
		EnvironmentRevision: wire.EnvironmentRevision,
		WorkingDirectory:    wire.WorkingDirectory,
		Contexts:            contexts,
		Tools:               definitions,
		Commands:            slices.Clone(wire.Commands),
		Config: (&EnvironmentConfig{
			Options:             wire.Config.Options.Clone(),
			ToolMode:            wire.Config.ToolMode,
			CodeMode:            wire.Config.CodeMode,
			EnableFSSearchTools: wire.Config.EnableFSSearchTools,
			SystemPromptPath:    wire.Config.SystemPromptPath,
			SystemPromptContent: wire.Config.SystemPromptContent,
			SystemPromptArgs:    maps.Clone(wire.Config.SystemPromptArgs),
			SystemInformation:   wire.Config.SystemInformation.Clone(),
		}).Clone(),
	}, nil
}

func rawToolInput(input string) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		trimmed = "{}"
	}
	if !json.Valid([]byte(trimmed)) {
		return nil, errors.New("tool input is not valid JSON")
	}
	return json.RawMessage(trimmed), nil
}

func newRemoteRunID() (string, error) {
	value := make([]byte, 18)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return "run_" + base64.RawURLEncoding.EncodeToString(value), nil
}

func remoteContentDigest(content string) string {
	digest := sha256.Sum256([]byte(content))
	return fmt.Sprintf("sha256:%x", digest[:])
}

type remoteToolProxy struct {
	name         string
	description  string
	schema       map[string]any
	outputSchema map[string]any
	group        string
	short        string
	modelOnly    bool
}

func newRemoteToolProxy(definition runnerpayload.ToolDefinition) *remoteToolProxy {
	return &remoteToolProxy{
		name:         definition.Name,
		description:  definition.Description,
		schema:       cloneJSONMap(definition.InputSchema),
		outputSchema: cloneJSONMap(definition.OutputSchema),
		group:        definition.Group,
		short:        definition.Short,
		modelOnly:    definition.ModelOnly,
	}
}

func (t *remoteToolProxy) GenerateSchema() *jsonschema.Schema {
	payload, err := json.Marshal(t.schema)
	if err != nil {
		return &jsonschema.Schema{Type: "object"}
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(payload, &schema); err != nil {
		return &jsonschema.Schema{Type: "object"}
	}
	return &schema
}

func (t *remoteToolProxy) RawInputSchema() map[string]any  { return cloneJSONMap(t.schema) }
func (t *remoteToolProxy) RawOutputSchema() map[string]any { return cloneJSONMap(t.outputSchema) }
func (t *remoteToolProxy) ToolGroup() string               { return t.group }
func (t *remoteToolProxy) ModelOnly() bool                 { return t.modelOnly }
func (t *remoteToolProxy) Short() string                   { return t.short }
func (t *remoteToolProxy) Name() string                    { return t.name }
func (t *remoteToolProxy) Description() string             { return t.description }
func (t *remoteToolProxy) ValidateInput(_ tooltypes.State, parameters string) error {
	_, err := rawToolInput(parameters)
	return err
}

func (t *remoteToolProxy) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{Error: "remote tool proxies must execute through RemoteEnvironment"}
}
func (t *remoteToolProxy) TracingKVs(string) ([]attribute.KeyValue, error) { return nil, nil }

type remoteToolResult struct {
	result runnerpayload.ToolResult
}

func newRemoteToolResult(result runnerpayload.ToolResult) remoteToolResult {
	result.ContentParts = slices.Clone(result.ContentParts)
	return remoteToolResult{result: result}
}

func (r remoteToolResult) AssistantFacing() string { return r.result.AssistantFacing }
func (r remoteToolResult) IsError() bool {
	return r.result.Error != "" || !r.result.Structured.Success
}
func (r remoteToolResult) GetError() string { return r.result.Error }
func (r remoteToolResult) GetResult() string {
	if r.result.DisplayOutput != "" {
		return r.result.DisplayOutput
	}
	return r.result.AssistantFacing
}

func (r remoteToolResult) StructuredData() tooltypes.StructuredToolResult { return r.result.Structured }

func (r remoteToolResult) ContentParts() []tooltypes.ToolResultContentPart {
	return slices.Clone(r.result.ContentParts)
}
