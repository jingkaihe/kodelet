// Package agentenv defines the environment boundary used by Kodelet's central agent loop.
package agentenv

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

// ToolPlacement identifies where a host-executed tool runs.
type ToolPlacement string

const (
	// ToolPlacementControlPlane identifies tools that execute beside central conversation state.
	ToolPlacementControlPlane ToolPlacement = "control_plane"
	// ToolPlacementEnvironment identifies tools that execute in the workspace environment.
	ToolPlacementEnvironment ToolPlacement = "environment"
)

// ToolDefinition is one model-facing tool and its execution placement.
type ToolDefinition struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"inputSchema"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
	Group        string         `json:"group,omitempty"`
	// Short is the tool's explicit one-line summary for compact listings, if any.
	Short string `json:"short,omitempty"`
	// ModelOnly tools are declared to the model directly in every code mode
	// and are never callable from code-execution scripts.
	ModelOnly bool           `json:"modelOnly,omitempty"`
	Placement ToolPlacement  `json:"placement"`
	Tool      tooltypes.Tool `json:"-"`
}

// Manifest is an immutable snapshot of a run's current environment revision.
type Manifest struct {
	EnvironmentRevision int64                   `json:"environmentRevision,omitempty"`
	WorkingDirectory    string                  `json:"workingDirectory"`
	Contexts            map[string]string       `json:"contexts"`
	Tools               []ToolDefinition        `json:"tools"`
	Commands            []slashcommands.Command `json:"commands"`
	Config              *EnvironmentConfig      `json:"config,omitempty"`
}

// EnvironmentConfig is the runner-owned configuration projection pinned with a manifest.
type EnvironmentConfig struct {
	Options             *llmtypes.ExecutionOptions
	ToolMode            llmtypes.ToolMode
	CodeMode            string
	EnableFSSearchTools bool
	SystemPromptPath    string
	SystemPromptContent string
	SystemPromptArgs    map[string]string
	SystemInformation   *llmtypes.SystemInformation
}

// Clone returns a defensive copy of the configuration projection.
func (c *EnvironmentConfig) Clone() *EnvironmentConfig {
	if c == nil {
		return nil
	}
	cloned := *c
	cloned.Options = c.Options.Clone()
	cloned.SystemPromptArgs = maps.Clone(c.SystemPromptArgs)
	cloned.SystemInformation = c.SystemInformation.Clone()
	return &cloned
}

// Clone returns a defensive copy of the manifest collections.
func (m Manifest) Clone() Manifest {
	toolDefinitions := make([]ToolDefinition, len(m.Tools))
	for i, definition := range m.Tools {
		toolDefinitions[i] = definition
		toolDefinitions[i].InputSchema = cloneJSONMap(definition.InputSchema)
		toolDefinitions[i].OutputSchema = cloneJSONMap(definition.OutputSchema)
	}
	return Manifest{
		EnvironmentRevision: m.EnvironmentRevision,
		WorkingDirectory:    m.WorkingDirectory,
		Contexts:            maps.Clone(m.Contexts),
		Tools:               toolDefinitions,
		Commands:            slices.Clone(m.Commands),
		Config:              m.Config.Clone(),
	}
}

// ToolDefinition returns a pinned tool definition by name.
func (m Manifest) ToolDefinition(name string) (ToolDefinition, bool) {
	for _, definition := range m.Tools {
		if definition.Name == name {
			definition.InputSchema = cloneJSONMap(definition.InputSchema)
			definition.OutputSchema = cloneJSONMap(definition.OutputSchema)
			return definition, true
		}
	}
	return ToolDefinition{}, false
}

func cloneJSONMap(value map[string]any) map[string]any {
	if value == nil {
		return nil
	}
	cloned := make(map[string]any, len(value))
	for key, item := range value {
		cloned[key] = cloneJSONValue(item)
	}
	return cloned
}

func cloneJSONValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneJSONMap(typed)
	case []any:
		cloned := make([]any, len(typed))
		for i, item := range typed {
			cloned[i] = cloneJSONValue(item)
		}
		return cloned
	case []string:
		return slices.Clone(typed)
	case map[string]string:
		return maps.Clone(typed)
	default:
		return value
	}
}

// AvailableTools returns the pinned model-facing tool implementations.
func (m Manifest) AvailableTools() []tooltypes.Tool {
	result := make([]tooltypes.Tool, 0, len(m.Tools))
	for _, definition := range m.Tools {
		if definition.Tool != nil {
			result = append(result, definition.Tool)
		}
	}
	return result
}

// ToolNames returns the pinned model-facing tool names.
func (m Manifest) ToolNames() []string {
	result := make([]string, 0, len(m.Tools))
	for _, definition := range m.Tools {
		if definition.Name != "" {
			result = append(result, definition.Name)
		}
	}
	return result
}

// RunSpec describes the central run opening this environment.
type RunSpec struct {
	// Reload requires fresh runner resources rather than a retained extension runtime.
	Reload                   bool
	ConversationID           string
	EnvironmentProfile       string
	ExpectedWorkingDirectory string
	Config                   llmtypes.Config
	Metadata                 map[string]any
	InvokedBy                string
	// Tools are offered to this run in addition to the environment's own.
	Tools []tooltypes.Tool
}

// Clone returns a copy safe for retention by an environment implementation.
func (s RunSpec) Clone() RunSpec {
	s.Metadata = maps.Clone(s.Metadata)
	s.Config = s.Config.Clone()
	return s
}

// AgentInitDecision is the effective result of environment agent.init handlers.
type AgentInitDecision struct {
	SystemPrompt  string
	AllowedTools  []string
	ToolsModified bool
}

// TurnTools is a restriction on the run's tools, not the advertised catalog.
// Nil inherits the run policy; a non-nil empty list denies every tool.
type TurnTools []string

// TurnTools snapshots the patch. Older runners omit an empty list from JSON,
// so ToolsModified, not the presence of AllowedTools, determines inheritance.
func (d AgentInitDecision) TurnTools() TurnTools {
	if !d.ToolsModified {
		return nil
	}
	return append(TurnTools{}, d.AllowedTools...)
}

// Allows reports whether the turn permits an otherwise authorized tool.
func (allowed TurnTools) Allows(name string) bool {
	return allowed == nil || slices.Contains(allowed, name)
}

// ToolAllowed intersects the turn patch with host and request restrictions.
func (allowed TurnTools) ToolAllowed(config llmtypes.Config, name string) bool {
	return allowed.Allows(name) && environmentToolAllowed(config, name)
}

// Denial identifies the policy that denied a tool, or returns an empty outcome
// when permitted. Patches start with the already filtered host catalog, so an
// absent name alone is not evidence that an extension removed it.
func (allowed TurnTools) Denial(config llmtypes.Config, name string) tooltypes.ToolOutcome {
	if environmentToolAllowed(config, name) {
		if !allowed.Allows(name) {
			return tooltypes.OutcomeBlockedByExtension
		}
		return ""
	}
	if config.RecipeToolRestriction && len(config.AllowedTools) > 0 {
		config.AllowedTools = nil
		if environmentToolAllowed(config, name) {
			return tooltypes.OutcomeBlockedByRecipe
		}
	}
	return tooltypes.OutcomeBlocked
}

func environmentToolAllowed(config llmtypes.Config, name string) bool {
	// Explicit selections intersect the legacy ceiling. Only legacy discovery
	// adds filesystem search tools independently of the configured tool names.
	if len(config.AllowedTools) == 0 || (config.ExecutionOptions != nil && config.ExecutionOptions.AllowedTools != nil) {
		return config.EnvironmentOptions().ToolAllowed(name)
	}
	if len(config.AllowedTools) == 1 && config.AllowedTools[0] == tools.NoToolsMarker {
		return false
	}
	search := config.EnableFSSearchTools && (name == "grep_tool" || name == "glob_tool")
	if !search && !slices.ContainsFunc(config.AllowedTools, func(tool string) bool { return strings.TrimSpace(tool) == name }) {
		return false
	}
	config.AllowedTools = nil // Already checked the legacy list above.
	return config.EnvironmentOptions().ToolAllowed(name)
}

// ToolRequest describes one model-requested host tool execution.
type ToolRequest struct {
	Name       string
	Input      string
	ToolCallID string
	// CallableTools is host-owned code-mode authorization. Nil means missing;
	// an explicit empty slice means no child tool may be called.
	CallableTools *[]string
	// Strict blocks the call when a tool.call hook fails.
	Strict bool
}

// ToolUpdate is one transient post-policy tool result snapshot.
type ToolUpdate struct {
	// Input is the effective post-call-hook input, omitted after output redaction.
	Input            string
	Result           tooltypes.ToolResult
	StructuredResult tooltypes.StructuredToolResult
	Modified         bool
}

// ToolCallDecision is the effective pre-execution extension policy result.
type ToolCallDecision struct {
	Blocked bool
	Reason  string
	Input   string
}

// ToolOutputRequest describes a transient or final structured tool output.
type ToolOutputRequest struct {
	Name             string
	Input            string
	ToolCallID       string
	StructuredResult tooltypes.StructuredToolResult
	// Strict withholds the output when a tool.result hook fails.
	Strict bool
}

// ToolOutputDecision is the effective post-policy tool output.
type ToolOutputDecision struct {
	StructuredResult tooltypes.StructuredToolResult
	Modified         bool
	Accepted         bool
}

// ToolUpdateSink receives transient tool result snapshots.
type ToolUpdateSink func(ToolUpdate)

// ToolExecution is the environment's authoritative result for one host tool call.
type ToolExecution struct {
	Input            string
	Result           tooltypes.ToolResult
	StructuredResult tooltypes.StructuredToolResult
	Modified         bool
	// Host-only provenance; result hooks cannot turn an uncertain operation into
	// a definitely completed one or claim a rejected call executed.
	FailureKind    string
	FailureOutcome string
}

// BlockedTurnTool reports a policy denial before hooks or tool execution.
func BlockedTurnTool(name, input string, denial tooltypes.ToolOutcome) ToolExecution {
	result := tooltypes.BlockedToolResult{
		ToolName: name,
		Reason:   name + " is not allowed for this turn",
		Outcome:  denial,
	}
	return ToolExecution{
		Input:            input,
		Result:           result,
		StructuredResult: result.StructuredData(),
		FailureKind:      "blocked",
		FailureOutcome:   "not_started",
	}
}

// CommandAction describes how an environment handled a slash command.
type CommandAction string

const (
	// CommandActionRespond returns a direct response without invoking the model.
	CommandActionRespond CommandAction = "respond"
	// CommandActionRunAgent replaces the submitted command with an agent prompt.
	CommandActionRunAgent CommandAction = "run_agent"
)

// CommandRequest asks the environment to resolve a workspace or extension command.
type CommandRequest struct {
	Message string
	RunSpec RunSpec
}

// CommandResult is the normalized result of workspace command resolution.
type CommandResult struct {
	Matched         bool
	Action          CommandAction
	CommandName     string
	Response        string
	Prompt          string
	Display         string
	DisplayOverride bool
	RecipeName      string
	AllowedTools    []string
}

// ApplyToConfig applies only the recipe settings supplied by this command.
func (r CommandResult) ApplyToConfig(config *llmtypes.Config) {
	if strings.TrimSpace(r.RecipeName) != "" {
		config.RecipeName = r.RecipeName
	}
	if len(r.AllowedTools) > 0 {
		config.AllowedTools = slices.Clone(r.AllowedTools)
		config.RecipeToolRestriction = true
	}
}

// Environment is the run-scoped boundary between the central agent loop and its workspace resources.
type Environment interface {
	Open(ctx context.Context, spec RunSpec) (Manifest, error)
	IsOpen() bool
	Manifest() Manifest
	ExecuteCommand(ctx context.Context, request CommandRequest) (CommandResult, error)
	ProcessUserMessage(ctx context.Context, message string) (string, error)
	DispatchAgentStart(ctx context.Context) error
	DispatchTurnStart(ctx context.Context, turnNumber int) error
	ProcessAgentInit(ctx context.Context, systemPrompt string, allowedTools []string) (AgentInitDecision, error)
	DispatchTurnEnd(ctx context.Context, finalOutput string, turnCount int) ([]extensions.FollowUpMessage, error)
	DispatchAgentEnd(ctx context.Context, messages []llmtypes.Message) ([]extensions.FollowUpMessage, error)
	DispatchToolCall(ctx context.Context, request ToolRequest) (ToolCallDecision, error)
	DispatchToolUpdate(ctx context.Context, request ToolOutputRequest) (ToolOutputDecision, error)
	DispatchToolResult(ctx context.Context, request ToolOutputRequest) (ToolOutputDecision, error)
	CanStreamToolUpdates() bool
	ExecuteTool(ctx context.Context, request ToolRequest, updates ToolUpdateSink) (ToolExecution, error)
	Close(ctx context.Context) error
}

// StateProvider is implemented by local environments that expose their pinned tool state for compatibility.
// Provider loops must use Environment methods rather than depending on this optional interface.
type StateProvider interface {
	State() tooltypes.State
}

// ExtensionSetter is implemented by environments whose local extension runtime can be replaced between runs.
type ExtensionSetter interface {
	SetExtensions(runtime any)
}

// OutcomeCloser finishes a run before releasing its environment snapshot.
// Unlike Close, it is not used to replace an environment during resource reload.
type OutcomeCloser interface {
	CloseWithOutcome(ctx context.Context, outcome llmtypes.AgentRunOutcome) error
}
