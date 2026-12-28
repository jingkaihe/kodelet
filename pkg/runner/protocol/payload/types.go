// Package payload defines runner application payloads that depend on Kodelet's
// model, tool, slash-command, and extension types. The parent protocol package
// intentionally remains a transport and lease-protocol leaf.
package payload

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

// ContextFile is one pinned model-facing context input.
type ContextFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Digest  string `json:"digest"`
}

// ToolDefinition is one serializable model-facing runner tool.
type ToolDefinition struct {
	ExtensionID  string         `json:"extensionId,omitempty"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"inputSchema"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
	Group        string         `json:"group,omitempty"`
	// Short is an explicit one-line summary for the code-mode tool index.
	// Sent only when code mode is negotiated.
	Short string `json:"short,omitempty"`
	// ModelOnly tools are declared directly in every code mode and are never
	// callable from code-execution scripts. Sent only when code mode is negotiated.
	ModelOnly bool   `json:"modelOnly,omitempty"`
	Placement string `json:"placement"`
}

// SkillDefinition describes a skill owned and pinned by the runner.
type SkillDefinition struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Digest      string `json:"digest"`
}

// EnvironmentConfig is the sanitized runner-owned configuration projection.
type EnvironmentConfig struct {
	Options             *llmtypes.ExecutionOptions  `json:"options,omitempty"`
	ToolMode            llmtypes.ToolMode           `json:"toolMode,omitempty"`
	CodeMode            string                      `json:"codeMode,omitempty"`
	EnableFSSearchTools bool                        `json:"enableFSSearchTools,omitempty"`
	SystemPromptPath    string                      `json:"systemPromptPath,omitempty"`
	SystemPromptContent string                      `json:"systemPromptContent,omitempty"`
	SystemPromptArgs    map[string]string           `json:"systemPromptArgs,omitempty"`
	SystemInformation   *llmtypes.SystemInformation `json:"systemInformation,omitempty"`
}

// EnvironmentCapabilities advertises optional runner behavior.
type EnvironmentCapabilities struct {
	EnvironmentReload  bool `json:"environmentReload,omitempty"`
	CodeExecution      bool `json:"codeExecution,omitempty"`
	ScriptToolCalls    bool `json:"scriptToolCalls,omitempty"`
	ToolUpdates        bool `json:"toolUpdates"`
	InteractiveUI      bool `json:"interactiveUI"`
	PersistentWidgets  bool `json:"persistentWidgets"`
	PersistentSurfaces bool `json:"persistentSurfaces"`
	Commands           bool `json:"commands"`
}

// ToolHooks describes the extension policy that applies to tool calls, so the
// daemon can skip hook requests that would do nothing.
type ToolHooks struct {
	Subscribed bool `json:"subscribed"`
	// Updates reports that partial output cannot bypass a policy on final results.
	Updates bool `json:"updates"`
}

// Manifest is the immutable wire snapshot returned by run.open.
type Manifest struct {
	SessionExtensionIDs []string                      `json:"sessionExtensionIds,omitempty"`
	Shortcuts           []protocol.ShortcutDescriptor `json:"shortcuts,omitempty"`
	Profiles            []extensions.Profile          `json:"profiles,omitempty"`
	ProtocolVersion     int                           `json:"protocolVersion"`
	RunnerID            string                        `json:"runnerId"`
	RunID               string                        `json:"runId"`
	Generation          int64                         `json:"generation"`
	EnvironmentRevision int64                         `json:"environmentRevision,omitempty"`
	Digest              string                        `json:"digest"`
	WorkingDirectory    string                        `json:"workingDirectory"`
	ContextFiles        []ContextFile                 `json:"contextFiles"`
	Tools               []ToolDefinition              `json:"tools"`
	Skills              []SkillDefinition             `json:"skills"`
	Commands            []slashcommands.Command       `json:"commands"`
	Config              EnvironmentConfig             `json:"config"`
	ExtensionGeneration int64                         `json:"extensionGeneration"`
	ExtensionCount      *int                          `json:"extensionCount,omitempty"`    // Advisory; nil means unknown.
	TurnEndSubscribed   *bool                         `json:"turnEndSubscribed,omitempty"` // Advisory; nil means unknown.
	ToolHooks           *ToolHooks                    `json:"toolHooks,omitempty"`         // Advisory; nil means unknown.
	Capabilities        EnvironmentCapabilities       `json:"capabilities"`
}

// RunReloadResult returns a new snapshot or a non-destructive refusal.
type RunReloadResult struct {
	Manifest Manifest `json:"manifest"`
	Refusal  string   `json:"refusal,omitempty"`
	// Warning reports extensions that failed to start and are absent from Manifest.
	Warning string `json:"warning,omitempty"`
}

// WorkspaceDiscoverResult carries runner-owned profile definitions to the daemon.
// Public discovery responses expose only the embedded transport metadata.
type WorkspaceDiscoverResult struct {
	protocol.WorkspaceDiscoverResult
	Profiles []extensions.Profile `json:"profiles,omitempty"`
}

// ComputeManifestDigest returns a stable digest when callers provide deterministically ordered slices.
func ComputeManifestDigest(manifest Manifest) (string, error) {
	manifest.RunnerID = ""
	manifest.RunID = ""
	manifest.Generation = 0
	manifest.EnvironmentRevision = 0
	// Reload is negotiated per run, so it must not split the digest of
	// identical resources between idle probes and reload-capable runs.
	manifest.Capabilities.EnvironmentReload = false
	manifest.Capabilities.ScriptToolCalls = false
	manifest.Digest = ""
	manifest.ExtensionGeneration = 0
	// Display-only metadata must not change execution or discovery identity.
	manifest.ExtensionCount = nil
	// Subscriber hints only avoid no-op RPCs; omit them from protocol-v1 digests
	// so older hosts can still verify manifests after dropping unknown fields.
	manifest.TurnEndSubscribed = nil
	manifest.ToolHooks = nil
	manifest.Shortcuts = append([]protocol.ShortcutDescriptor(nil), manifest.Shortcuts...)
	for i := range manifest.Shortcuts {
		manifest.Shortcuts[i].Generation = 0
	}
	// System information is pinned in each run.open response but excluded from
	// the protocol-v1 resource digest for additive wire compatibility and to
	// avoid date-only manifest churn.
	manifest.Config.SystemInformation = nil
	payload, err := json.Marshal(manifest)
	if err != nil {
		return "", errors.Wrap(err, "failed to encode runner manifest")
	}
	digest := sha256.Sum256(payload)
	return fmt.Sprintf("sha256:%x", digest[:]), nil
}

// ComputeDiscoveryDigest fences workspace policy and command registrations, not
// tool schemas that may depend on model identity or execution-only capabilities.
// Actual tool and shortcut calls still use the pinned run's full manifest digest.
func ComputeDiscoveryDigest(manifest Manifest) (string, error) {
	manifest.Tools = nil
	return ComputeManifestDigest(manifest)
}

// ShortcutExecuteParams fences a shortcut to a pinned run and registration.
type ShortcutExecuteParams struct {
	EnvironmentRevision int64                       `json:"environmentRevision,omitempty"`
	RunID               string                      `json:"runId"`
	Digest              string                      `json:"digest"`
	Shortcut            protocol.ShortcutDescriptor `json:"shortcut"`
}

// ShortcutExecuteResult returns a host action, never starts a model turn.
type ShortcutExecuteResult struct {
	Matched bool                       `json:"matched"`
	Result  *extensions.ShortcutResult `json:"result,omitempty"`
}

// CommandExecuteParams routes a workspace or extension slash command.
type CommandExecuteParams struct {
	EnvironmentRevision int64  `json:"environmentRevision,omitempty"`
	RunID               string `json:"runId"`
	Message             string `json:"message"`
}

// CommandExecuteResult is the normalized command routing result.
type CommandExecuteResult struct {
	Matched         bool     `json:"matched"`
	Action          string   `json:"action,omitempty"`
	CommandName     string   `json:"commandName,omitempty"`
	Response        string   `json:"response,omitempty"`
	Prompt          string   `json:"prompt,omitempty"`
	Display         string   `json:"display,omitempty"`
	DisplayOverride bool     `json:"displayOverride,omitempty"`
	RecipeName      string   `json:"recipeName,omitempty"`
	AllowedTools    []string `json:"allowedTools,omitempty"`
}

// LifecycleEvent identifies one proxied extension lifecycle operation.
type LifecycleEvent string

const (
	LifecycleUserMessage LifecycleEvent = "user.message"
	LifecycleAgentStart  LifecycleEvent = "agent.start"
	LifecycleTurnStart   LifecycleEvent = "turn.start"
	LifecycleAgentInit   LifecycleEvent = "agent.init"
	LifecycleTurnEnd     LifecycleEvent = "turn.end"
	LifecycleAgentEnd    LifecycleEvent = "agent.end"
	LifecycleToolCall    LifecycleEvent = "tool.call"
	LifecycleToolUpdate  LifecycleEvent = "tool.update"
	LifecycleToolResult  LifecycleEvent = "tool.result"
)

// LifecycleDispatchParams carries the typed union required by proxied lifecycle events.
type LifecycleDispatchParams struct {
	EnvironmentRevision int64              `json:"environmentRevision,omitempty"`
	RunID               string             `json:"runId"`
	Event               LifecycleEvent     `json:"event"`
	Message             string             `json:"message,omitempty"`
	SystemPrompt        string             `json:"systemPrompt,omitempty"`
	AllowedTools        []string           `json:"allowedTools,omitempty"`
	TurnNumber          int                `json:"turnNumber,omitempty"`
	FinalOutput         string             `json:"finalOutput,omitempty"`
	TurnCount           int                `json:"turnCount,omitempty"`
	Messages            []llmtypes.Message `json:"messages,omitempty"`
	ToolName            string             `json:"toolName,omitempty"`
	ToolInput           json.RawMessage    `json:"toolInput,omitempty"`
	ToolCallID          string             `json:"toolCallId,omitempty"`
	// Strict makes a failed tool hook block the call or withhold its output.
	Strict           bool                            `json:"strict,omitempty"`
	StructuredResult *tooltypes.StructuredToolResult `json:"structuredResult,omitempty"`
}

// LifecycleDispatchResult is the aggregate effective extension decision.
type LifecycleDispatchResult struct {
	Message       string                       `json:"message,omitempty"`
	Blocked       bool                         `json:"blocked,omitempty"`
	Reason        string                       `json:"reason,omitempty"`
	SystemPrompt  string                       `json:"systemPrompt,omitempty"`
	AllowedTools  []string                     `json:"allowedTools,omitzero"`
	ToolsModified bool                         `json:"toolsModified,omitempty"`
	FollowUps     []extensions.FollowUpMessage `json:"followUps,omitempty"`
	// FollowUpMessages keeps version-1 hosts/runners compatible. New hosts
	// prefer FollowUps; new runners project only visible messages here.
	FollowUpMessages []string                        `json:"followUpMessages,omitempty"`
	ToolInput        json.RawMessage                 `json:"toolInput,omitempty"`
	StructuredResult *tooltypes.StructuredToolResult `json:"structuredResult,omitempty"`
	Modified         bool                            `json:"modified,omitempty"`
	Accepted         bool                            `json:"accepted,omitempty"`
}

// ToolExecuteParams asks the runner to perform the complete local tool lifecycle.
type ToolExecuteParams struct {
	EnvironmentRevision int64           `json:"environmentRevision,omitempty"`
	RunID               string          `json:"runId"`
	ToolCallID          string          `json:"toolCallId"`
	Name                string          `json:"name"`
	Input               json.RawMessage `json:"input"`
	WantUpdates         bool            `json:"wantUpdates,omitempty"`
	// CallableTools and ManifestDigest are host-owned, not model input.
	CallableTools  *[]string `json:"callableTools,omitempty"`
	ManifestDigest string    `json:"manifestDigest,omitempty"`
	// Script marks a call from a script in the daemon. The result has a Script reply.
	Script bool `json:"script,omitempty"`
}

// ToolChildParams establishes or releases a runner-local child invocation.
// It carries ownership and optional completion metrics, never tool arguments or result bodies.
type ToolChildParams struct {
	RunID            string                `json:"runId"`
	ParentToolCallID string                `json:"parentToolCallId"`
	ToolCallID       string                `json:"toolCallId"`
	Name             string                `json:"name,omitempty"`
	Metrics          *ToolExecutionMetrics `json:"metrics,omitempty"`
}

// ToolResult is the serializable authoritative or transient result sent over the runner link.
type ToolResult struct {
	AssistantFacing string                            `json:"assistantFacing"`
	DisplayOutput   string                            `json:"displayOutput,omitempty"`
	Error           string                            `json:"error,omitempty"`
	Structured      tooltypes.StructuredToolResult    `json:"structured"`
	ContentParts    []tooltypes.ToolResultContentPart `json:"contentParts,omitempty"`
}

// ToolExecutionMetrics reports runner-measured duration and outcome for the
// control plane to record. It contains no tool input, output, or error text.
type ToolExecutionMetrics struct {
	DurationNS int64  `json:"durationNs"`
	Outcome    string `json:"outcome"`
}

// ToolExecuteResult is the authoritative final runner tool result.
type ToolExecuteResult struct {
	Input    json.RawMessage       `json:"input"`
	Result   ToolResult            `json:"result"`
	Modified bool                  `json:"modified,omitempty"`
	Metrics  *ToolExecutionMetrics `json:"metrics,omitempty"`
	// Script answers a script's call. Result then has only what the UI shows.
	Script *ScriptReply `json:"script,omitempty"`
	// Runner-local failure provenance is host-owned, never inferred from hooks.
	FailureKind    string `json:"-"`
	FailureOutcome string `json:"-"`
}

// ScriptReply is what a script receives from a runner tool, after hooks. The
// failure fields are the runner's own record and never come from a hook.
type ScriptReply struct {
	Data json.RawMessage `json:"data,omitempty"`
	Text string          `json:"text,omitempty"`
	// TextInDetails means Text was left out because the display details have it.
	TextInDetails  bool                       `json:"textInDetails,omitempty"`
	Truncated      bool                       `json:"truncated,omitempty"`
	Attachments    []tooltypes.ToolAttachment `json:"attachments,omitempty"`
	FailureKind    string                     `json:"failureKind,omitempty"`
	FailureOutcome string                     `json:"failureOutcome,omitempty"`
	FailureMessage string                     `json:"failureMessage,omitempty"`
	// DetailsOmitted means the result was too large to send for display as well.
	DetailsOmitted bool `json:"detailsOmitted,omitempty"`
}

// ConversationForkParams identifies the active runner tool requesting a live fork.
type ConversationForkParams struct {
	RunID      string `json:"runId"`
	ToolCallID string `json:"toolCallId"`
	Name       string `json:"name,omitempty"`
	AsChild    bool   `json:"asChild,omitempty"`
}

// ConversationForkResult identifies the centrally persisted child conversation.
type ConversationForkResult struct {
	ConversationID string `json:"conversationId"`
}

// ToolUpdateParams is a replaceable transient tool snapshot linked to one request ID.
type ToolUpdateParams struct {
	RunID      string     `json:"runId"`
	RequestID  string     `json:"requestId"`
	ToolCallID string     `json:"toolCallId"`
	Sequence   uint64     `json:"sequence"`
	Result     ToolResult `json:"result"`
	Modified   bool       `json:"modified,omitempty"`
	// Input is the effective input of a script's call, omitted after a hook changed the output.
	Input json.RawMessage `json:"input,omitempty"`
}

// ExtensionOwner preserves extension process identity across the runner boundary.
type ExtensionOwner struct {
	ExtensionID string `json:"extensionId"`
	Generation  uint64 `json:"generation"`
}

type UIInputParams struct {
	RunID   string                    `json:"runId"`
	Owner   ExtensionOwner            `json:"owner"`
	Request extensions.UIInputRequest `json:"request"`
}

type UIConfirmParams struct {
	RunID   string                      `json:"runId"`
	Owner   ExtensionOwner              `json:"owner"`
	Request extensions.UIConfirmRequest `json:"request"`
}

type UISelectParams struct {
	RunID   string                     `json:"runId"`
	Owner   ExtensionOwner             `json:"owner"`
	Request extensions.UISelectRequest `json:"request"`
}

type UINotifyParams struct {
	RunID   string                     `json:"runId"`
	Owner   ExtensionOwner             `json:"owner"`
	Request extensions.UINotifyRequest `json:"request"`
}

type UIWidgetSetParams struct {
	RunID   string                        `json:"runId"`
	Owner   ExtensionOwner                `json:"owner"`
	Request extensions.UIWidgetSetRequest `json:"request"`
}

type UIWidgetFrameParams struct {
	RunID   string                          `json:"runId"`
	Owner   ExtensionOwner                  `json:"owner"`
	Request extensions.UIWidgetFrameRequest `json:"request"`
}

type UIWidgetRemoveParams struct {
	RunID   string                           `json:"runId"`
	Owner   ExtensionOwner                   `json:"owner"`
	Request extensions.UIWidgetRemoveRequest `json:"request"`
}

type UITranscriptAppendParams struct {
	RunID   string                               `json:"runId"`
	Owner   ExtensionOwner                       `json:"owner"`
	Request extensions.UITranscriptAppendRequest `json:"request"`
}

type UISurfaceOpenParams struct {
	RunID     string                          `json:"runId"`
	Owner     ExtensionOwner                  `json:"owner"`
	Request   extensions.UISurfaceOpenRequest `json:"request"`
	Lifecycle uint64                          `json:"lifecycle"`
}

type UISurfaceFrameParams struct {
	RunID   string                           `json:"runId"`
	Owner   ExtensionOwner                   `json:"owner"`
	Request extensions.UISurfaceFrameRequest `json:"request"`
}

type UISurfaceCloseParams struct {
	RunID   string                           `json:"runId"`
	Owner   ExtensionOwner                   `json:"owner"`
	Request extensions.UISurfaceCloseRequest `json:"request"`
}

type UISurfaceInputParams struct {
	RunID     string                                `json:"runId"`
	Owner     ExtensionOwner                        `json:"owner"`
	Lifecycle uint64                                `json:"lifecycle"`
	Request   extensions.UISurfaceInputNotification `json:"request"`
}

type UISurfaceResizeParams struct {
	RunID     string                                 `json:"runId"`
	Owner     ExtensionOwner                         `json:"owner"`
	Lifecycle uint64                                 `json:"lifecycle"`
	Request   extensions.UISurfaceResizeNotification `json:"request"`
}

// UISurfaceInvalidateParams revokes one native surface without ending its worker.
type UISurfaceInvalidateParams struct {
	RunID     string         `json:"runId"`
	Owner     ExtensionOwner `json:"owner"`
	ScopeID   string         `json:"scopeId"`
	ID        string         `json:"id"`
	Lifecycle uint64         `json:"lifecycle"`
}

// UIExtensionCleanupParams revokes UI owned by one failed/closed process.
type UIExtensionCleanupParams struct {
	Owner ExtensionOwner `json:"owner"`
}
