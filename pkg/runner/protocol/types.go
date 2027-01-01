// Package protocol defines the versioned JSON-RPC protocol shared by Kodelet
// control planes and workspace-bound runners.
package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/messagehistory"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
)

const (
	// Version is the initial runner application protocol version.
	Version = 1
	// JSONRPCVersion is the JSON-RPC wire version used by the runner protocol.
	JSONRPCVersion = "2.0"
	// Subprotocol is required during the WebSocket upgrade.
	Subprotocol = "kodelet.runner.v1.jsonrpc"
	// Endpoint is the control-plane WebSocket endpoint used by runners.
	Endpoint = "/api/runner/v1/connect"
	// BrowserRelayEndpoint carries one authenticated, generation-bound CDP stream.
	BrowserRelayEndpoint = "/api/browser/relay"
	// SessionExtensionsEndpoint carries authenticated session callback channels.
	SessionExtensionsEndpoint    = "/api/session/extensions"
	SessionExtensionsSubprotocol = "kodelet.session.extensions.v1.jsonrpc"
)

const (
	MethodRunnerRegister             = "runner.register"
	MethodRunnerHeartbeat            = "runner.heartbeat"
	MethodRunnerManifestChanged      = "runner.manifestChanged"
	MethodRunnerGoodbye              = "runner.goodbye"
	MethodRunOpen                    = "run.open"
	MethodRunReload                  = "run.reload"
	MethodRunCheckpoint              = "run.checkpoint"
	MethodRunClose                   = "run.close"
	MethodRunCancel                  = "run.cancel"
	MethodRunEnvironmentError        = "run.environmentError"
	MethodCommandExecute             = "command.execute"
	MethodShortcutExecute            = "shortcut.execute"
	MethodLifecycleDispatch          = "lifecycle.dispatch"
	MethodToolExecute                = "tool.execute"
	MethodToolWakeClock              = "tool.wakeClock"
	MethodToolUpdate                 = "tool.update"
	MethodConversationFork           = "conversation.fork"
	MethodWorkspaceGitDiff           = "workspace.git.diff"
	MethodWorkspaceGitPrepare        = "workspace.git.prepareCommit"
	MethodWorkspaceGitCommit         = "workspace.git.commit"
	MethodWorkspaceDiscover          = "workspace.discover"
	MethodWorkspaceInspect           = "workspace.inspect"
	MethodWorkspaceMessageHistory    = "workspace.messageHistory"
	MethodWorkspaceCWDHints          = "workspace.cwdHints"
	MethodWorkspaceInventory         = "workspace.inventory"
	MethodWorkspacePanelTemplates    = "workspace.panelTemplates"
	MethodWorkspaceExtensionCall     = "workspace.extension.call"
	MethodWorkspaceTerminalOpen      = "workspace.terminal.open"
	MethodWorkspaceTerminalClose     = "workspace.terminal.close"
	MethodWorkspaceTerminalRead      = "workspace.terminal.read"
	MethodWorkspaceTerminalInput     = "workspace.terminal.input"
	MethodWorkspaceTerminalResize    = "workspace.terminal.resize"
	MethodWorkspaceSessionsDiscard   = "workspace.sessions.discard"
	MethodWorkspaceSessionsHeartbeat = "workspace.sessions.heartbeat"
	MethodWorkspaceBrowserOpen       = "workspace.browser.open"
	MethodWorkspaceBrowserConnect    = "workspace.browser.connect"
	MethodWorkspaceBrowserStop       = "workspace.browser.stop"
	MethodWorkspaceBrowserAsset      = "workspace.browser.asset"
	MethodUIInput                    = "ui.input"
	MethodUIConfirm                  = "ui.confirm"
	MethodUISelect                   = "ui.select"
	MethodUINotify                   = "ui.notify"
	MethodUIWidgetSet                = "ui.widget.set"
	MethodUIWidgetFrame              = "ui.widget.frame"
	MethodUIWidgetRemove             = "ui.widget.remove"
	MethodUITranscriptAppend         = "ui.transcript.append"
	MethodUISurfaceOpen              = "ui.surface.open"
	MethodUISurfaceFrame             = "ui.surface.frame"
	MethodUISurfaceClose             = "ui.surface.close"
	MethodUISurfaceInput             = "ui.surface.input"
	MethodUISurfaceResize            = "ui.surface.resize"
	MethodUISurfaceInvalidate        = "ui.surface.invalidate"
	MethodUIExtensionCleanup         = "ui.extension.cleanup"
	MethodOperationCancel            = "operation.cancel"
	MethodSessionExtensionsAttach    = "session.extensions.attach"
	MethodSessionExtensionFrame      = "session.extension.frame"
)

const (
	ErrorCodeParseError     = -32700
	ErrorCodeInvalidRequest = -32600
	ErrorCodeMethodNotFound = -32601
	ErrorCodeInvalidParams  = -32602
	ErrorCodeInternal       = -32603
	ErrorCodeUnavailable    = -32000
	ErrorCodeConflict       = -32001
	ErrorCodeStale          = -32002
	ErrorCodeBusy           = -32003
)

const (
	ErrorReasonRunnerNotFound            = "runner_not_found"
	ErrorReasonRunNotActive              = "run_not_active"
	ErrorReasonResultTooLarge            = "result_too_large"
	ErrorReasonWorkspaceSessionDiscarded = "workspace_session_discarded"
	ErrorReasonWorkspaceSessionClosed    = "workspace_session_closed"
)

// RPCErrorData carries stable machine-readable error details.
type RPCErrorData struct {
	Reason string `json:"reason,omitempty"`
}

// Message is the small JSON-native envelope used for requests, responses, and notifications.
// Runner request identifiers are strings with an origin-specific prefix.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *string         `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
	// TraceContext carries optional W3C traceparent/tracestate on requests.
	// Older peers ignore it; missing or invalid context starts an independent trace.
	TraceContext map[string]string `json:"traceContext,omitempty"`
}

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("runner rpc error %d: %s", e.Code, e.Message)
}

// Reason returns the stable machine-readable reason from an RPC error.
func (e *RPCError) Reason() string {
	if e == nil {
		return ""
	}
	switch data := e.Data.(type) {
	case RPCErrorData:
		return strings.TrimSpace(data.Reason)
	case *RPCErrorData:
		if data != nil {
			return strings.TrimSpace(data.Reason)
		}
	case map[string]any:
		reason, _ := data["reason"].(string)
		return strings.TrimSpace(reason)
	case json.RawMessage:
		var decoded RPCErrorData
		if json.Unmarshal(data, &decoded) == nil {
			return strings.TrimSpace(decoded.Reason)
		}
	}
	return ""
}

// DecodeMessage decodes and validates one complete WebSocket text frame.
func DecodeMessage(payload []byte) (Message, error) {
	var message Message
	if err := json.Unmarshal(payload, &message); err != nil {
		return Message{}, errors.Wrap(err, "failed to decode runner rpc message")
	}
	if err := message.Validate(); err != nil {
		return Message{}, err
	}
	return message, nil
}

// Validate checks the JSON-RPC envelope shape used by this first-party protocol.
func (m Message) Validate() error {
	if m.JSONRPC != JSONRPCVersion {
		return errors.Errorf("unsupported jsonrpc version %q", m.JSONRPC)
	}
	if m.ID != nil && strings.TrimSpace(*m.ID) == "" {
		return errors.New("rpc id must not be empty")
	}
	if strings.TrimSpace(m.Method) != "" {
		if len(m.Result) > 0 || m.Error != nil {
			return errors.New("rpc request cannot contain result or error")
		}
		return nil
	}
	if m.ID == nil {
		return errors.New("rpc response id is required")
	}
	if len(m.Result) > 0 && m.Error != nil {
		return errors.New("rpc response cannot contain both result and error")
	}
	if len(m.Result) == 0 && m.Error == nil {
		return errors.New("rpc response must contain result or error")
	}
	return nil
}

// Host describes one stable runner installation and its mutable display metadata.
type Host struct {
	InstanceID string `json:"instanceId"`
	Hostname   string `json:"hostname"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	PID        int    `json:"pid,omitempty"`
}

// Workspace describes the one canonical workspace bound to a runner process.
type Workspace struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// RunnerCapabilities declares optional behavior supported by this runner process.
type RunnerCapabilities struct {
	Reload                  bool `json:"reload,omitempty"`
	SessionExtensions       bool `json:"sessionExtensions,omitempty"`
	RunCheckpoint           bool `json:"runCheckpoint,omitempty"`
	WorkspaceGitDiff        bool `json:"workspaceGitDiff,omitempty"`
	WorkspaceGitCommit      bool `json:"workspaceGitCommit,omitempty"`
	WorkspaceTerminal       bool `json:"workspaceTerminal,omitempty"`
	WorkspaceSessionCleanup bool `json:"workspaceSessionCleanup,omitempty"`
	WorkspaceBrowser        bool `json:"workspaceBrowser,omitempty"`
	WorkspaceDiscovery      bool `json:"workspaceDiscovery,omitempty"`
	WorkspaceInspection     bool `json:"workspaceInspection,omitempty"`
	WorkspaceMessageHistory bool `json:"workspaceMessageHistory,omitempty"`
	WorkspaceCWD            bool `json:"workspaceCwd,omitempty"`
	WorkspaceInventory      bool `json:"workspaceInventory,omitempty"`
	WorkspaceRPC            bool `json:"workspaceRpc,omitempty"`
	WorkspaceRPCWorkers     bool `json:"workspaceRpcWorkers,omitempty"`
	Projects                bool `json:"projects,omitempty"`
}

// RegisterParams is the first request sent by a runner connection.
type RegisterParams struct {
	ProtocolVersions []int              `json:"protocolVersions"`
	RunnerID         string             `json:"runnerId,omitempty"`
	DisplayName      string             `json:"displayName,omitempty"`
	Host             Host               `json:"host"`
	Workspace        Workspace          `json:"workspace"`
	Capabilities     RunnerCapabilities `json:"capabilities,omitempty"`
	KodeletVersion   string             `json:"kodeletVersion"`
	ManifestDigest   string             `json:"manifestDigest,omitempty"`
}

// Validate checks registration identity and version negotiation fields.
func (p RegisterParams) Validate() error {
	if !SupportsVersion(p.ProtocolVersions, Version) {
		return errors.Errorf("runner does not support protocol version %d", Version)
	}
	if strings.TrimSpace(p.Host.InstanceID) == "" {
		return errors.New("host.instanceId is required")
	}
	if strings.TrimSpace(p.Workspace.Path) == "" {
		return errors.New("workspace.path is required")
	}
	if strings.TrimSpace(p.Workspace.Name) == "" {
		return errors.New("workspace.name is required")
	}
	return nil
}

// SupportsVersion reports whether a peer advertised a protocol version.
func SupportsVersion(versions []int, version int) bool {
	for _, candidate := range versions {
		if candidate == version {
			return true
		}
	}
	return false
}

// RegisterResult establishes the stable runner ID and live connection generation.
type RegisterResult struct {
	RunnerID              string `json:"runnerId"`
	ProtocolVersion       int    `json:"protocolVersion"`
	ConnectionID          string `json:"connectionId"`
	Generation            int64  `json:"generation"`
	HeartbeatIntervalMS   int64  `json:"heartbeatIntervalMs"`
	RemoteProfiles        bool   `json:"remoteProfiles,omitempty"`
	ConversationHierarchy bool   `json:"conversationHierarchy,omitempty"`
	CodeExecution         bool   `json:"codeExecution,omitempty"` // For older runners; see RunOpenParams.
	ScriptToolCalls       bool   `json:"scriptToolCalls,omitempty"`
}

// RunnerState is the application-level availability reported by heartbeats.
type RunnerState string

const (
	RunnerStateIdle     RunnerState = "idle"
	RunnerStateRunning  RunnerState = "running"
	RunnerStateStopping RunnerState = "stopping"
	RunnerStateError    RunnerState = "error"
)

// RunStatus is the durable-shape state machine shared by remote environments and the control plane.
type RunStatus string

const (
	RunStatusOpening   RunStatus = "opening"
	RunStatusRunning   RunStatus = "running"
	RunStatusSucceeded RunStatus = RunStatus(llmtypes.AgentRunStatusSucceeded)
	RunStatusFailed    RunStatus = RunStatus(llmtypes.AgentRunStatusFailed)
	RunStatusCanceled  RunStatus = RunStatus(llmtypes.AgentRunStatusCanceled)
	RunStatusLost      RunStatus = "lost"
)

// HeartbeatParams reports application health separately from WebSocket liveness.
type HeartbeatParams struct {
	RunnerID       string      `json:"runnerId"`
	Generation     int64       `json:"generation"`
	State          RunnerState `json:"state"`
	ActiveRunID    string      `json:"activeRunId,omitempty"`
	ActiveRunIDs   []string    `json:"activeRunIds,omitempty"`
	ManifestDigest string      `json:"manifestDigest,omitempty"`
}

// Validate checks heartbeat identity and application state fields.
func (p HeartbeatParams) Validate() error {
	if strings.TrimSpace(p.RunnerID) == "" {
		return errors.New("runnerId is required")
	}
	if p.Generation <= 0 {
		return errors.New("generation must be positive")
	}
	switch p.State {
	case RunnerStateIdle, RunnerStateRunning, RunnerStateStopping, RunnerStateError:
	default:
		return errors.Errorf("unsupported runner state %q", p.State)
	}
	_, err := p.NormalizedActiveRunIDs()
	return err
}

// NormalizedActiveRunIDs returns the deterministic active-run set advertised by a heartbeat.
// ActiveRunID remains accepted for compatibility with singular-run runner clients.
func (p HeartbeatParams) NormalizedActiveRunIDs() ([]string, error) {
	seen := make(map[string]struct{}, len(p.ActiveRunIDs)+1)
	result := make([]string, 0, len(p.ActiveRunIDs)+1)
	for _, raw := range p.ActiveRunIDs {
		runID := strings.TrimSpace(raw)
		if runID == "" {
			return nil, errors.New("activeRunIds must not contain empty values")
		}
		if _, exists := seen[runID]; exists {
			return nil, errors.Errorf("activeRunIds contains duplicate run %s", runID)
		}
		seen[runID] = struct{}{}
		result = append(result, runID)
	}
	if runID := strings.TrimSpace(p.ActiveRunID); runID != "" {
		if _, exists := seen[runID]; !exists {
			if len(result) > 0 {
				return nil, errors.New("activeRunId does not match activeRunIds")
			}
			result = append(result, runID)
		}
	}
	sort.Strings(result)
	return result, nil
}

// ManifestChangedParams reports an idle-manifest digest transition.
type ManifestChangedParams struct {
	RunnerID       string `json:"runnerId"`
	Generation     int64  `json:"generation"`
	ManifestDigest string `json:"manifestDigest"`
}

// GoodbyeParams reports an intentional runner disconnect.
type GoodbyeParams struct {
	RunnerID   string `json:"runnerId"`
	Generation int64  `json:"generation"`
	Reason     string `json:"reason,omitempty"`
}

// AgentDescriptor carries only provider-sensitive identifiers needed by runner resources.
type AgentDescriptor struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Profile is the active model profile identity exposed to extensions, not a runner configuration selector.
	Profile            string `json:"profile,omitempty"`
	EnvironmentProfile string `json:"environmentProfile,omitempty"`
	RecipeName         string `json:"recipeName,omitempty"`
	InvokedBy          string `json:"invokedBy,omitempty"`
}

// ClientCapabilities describes the interactive client attached to a run.
type ClientCapabilities struct {
	InteractiveUI      bool `json:"interactiveUI"`
	PersistentWidgets  bool `json:"persistentWidgets"`
	PersistentSurfaces bool `json:"persistentSurfaces"`
}

// RunOpenParams asks a runner to pin one environment snapshot.
type RunOpenParams struct {
	// Reload requires a fresh environment and rejects retained extension resources.
	Reload bool `json:"reload,omitempty"`
	// EnvironmentReload opts into revision-fenced, same-run environment replacement.
	EnvironmentReload bool `json:"environmentReload,omitempty"`
	// CodeExecution lets older runners, which ran scripts themselves, open a run
	// with code_mode only. The daemon then offers their tools directly.
	CodeExecution bool `json:"codeExecution,omitempty"`
	// ScriptToolCalls advertises that the daemon runs scripts and calls the
	// runner's tools for them. Without it, code mode is off.
	ScriptToolCalls bool `json:"scriptToolCalls,omitempty"`
	// BrowserEnabled is a server-authorized grant, never a workspace setting.
	BrowserEnabled bool `json:"browserEnabled,omitempty"`
	// Project offers the project tools. The daemon sends it only for a
	// conversation in a project, to a runner with the projects capability.
	Project           *ProjectGrant      `json:"project,omitempty"`
	SessionExtensions *SessionExtensions `json:"sessionExtensions,omitempty"`
	RequireCheckpoint bool               `json:"requireCheckpoint,omitempty"`
	RunID             string             `json:"runId"`
	ConversationID    string             `json:"conversationId"`
	CWD               string             `json:"cwd,omitempty"`
	ExpectedCWD       string             `json:"expectedCwd,omitempty"`
	// ConfigProfile overrides the embedded runner's configured-profile lookup.
	// Nil selects Agent.Profile; an explicit empty string selects shared settings.
	ConfigProfile *string `json:"configProfile,omitempty"`
	// ToolMode selects an explicitly declared extension profile's file tools; permission ceilings still apply.
	ToolMode           *llmtypes.ToolMode         `json:"toolMode,omitempty"`
	Agent              AgentDescriptor            `json:"agent"`
	ClientCapabilities ClientCapabilities         `json:"clientCapabilities"`
	ReservedToolNames  []string                   `json:"reservedToolNames"`
	Options            *llmtypes.ExecutionOptions `json:"options,omitempty"`
}

func (p RunOpenParams) Validate() error {
	if p.SessionExtensions != nil {
		if err := p.SessionExtensions.Validate(); err != nil {
			return err
		}
	}
	if strings.TrimSpace(p.RunID) == "" {
		return errors.New("runId is required")
	}
	if strings.TrimSpace(p.ConversationID) == "" {
		return errors.New("conversationId is required")
	}
	if p.ToolMode != nil && *p.ToolMode != llmtypes.ToolModeFull && *p.ToolMode != llmtypes.ToolModePatch {
		return errors.New("run.open toolMode must be full or patch")
	}
	if p.Options.HasModelOptions() || (p.Options != nil && (p.Options.MaxTurns != nil || p.Options.UseWeakModel != nil)) {
		return errors.New("run.open options may contain only environment restrictions")
	}
	return p.Options.Validate()
}

// ProjectGrant names the project whose panels a run's tools can read and publish.
// The daemon keeps its own copy for the run and never trusts the runner's.
type ProjectGrant struct {
	ID string `json:"id"`
}

// SessionExtensions identifies a live session attachment, never executable paths.
type SessionExtensions struct {
	ID           string   `json:"id"`
	ExtensionIDs []string `json:"extensionIds"`
}

// Validate rejects ambiguous attachment identities and duplicate channels.
func (s SessionExtensions) Validate() error {
	if strings.TrimSpace(s.ID) == "" || s.ID != strings.TrimSpace(s.ID) || strings.ContainsAny(s.ID, "\x00\r\n\t") {
		return errors.New("session extensions id is required and must not contain surrounding whitespace")
	}
	if len(s.ExtensionIDs) == 0 {
		return errors.New("session extensions extensionIds must not be empty")
	}
	seen := make(map[string]bool, len(s.ExtensionIDs))
	for _, id := range s.ExtensionIDs {
		if id == "" || strings.ContainsAny(id, "/\\:\x00\r\n\t ") {
			return errors.New("session extension id must be a nonempty logical name")
		}
		if seen[id] {
			return errors.Errorf("duplicate session extension id %q", id)
		}
		seen[id] = true
	}
	return nil
}

// ExtensionFrame relays one opaque inner JSON-RPC message or closes one channel.
type ExtensionFrame struct {
	AttachmentID string          `json:"attachmentId"`
	RunID        string          `json:"runId"`
	ExtensionID  string          `json:"extensionId"`
	Message      json.RawMessage `json:"message,omitempty"`
	Close        bool            `json:"close,omitempty"`
}

// Validate checks only the relay envelope. Inner RPC ids, parentId and payload
// fields remain opaque and are never decoded into lossy generic numbers.
func (f ExtensionFrame) Validate() error {
	if err := (SessionExtensions{ID: f.AttachmentID, ExtensionIDs: []string{f.ExtensionID}}).Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(f.RunID) == "" || f.RunID != strings.TrimSpace(f.RunID) || strings.ContainsAny(f.RunID, "\x00\r\n\t") {
		return errors.New("session extension frame runId is required and must be a valid identity")
	}
	if f.Close {
		if len(f.Message) != 0 {
			return errors.New("session extension frame cannot contain both message and close")
		}
		return nil
	}
	message := bytes.TrimSpace(f.Message)
	if len(message) == 0 || message[0] != '{' || !json.Valid(message) {
		return errors.New("session extension frame message must be a JSON-RPC object")
	}
	return nil
}

// RunCheckpointParams acknowledges validated CWD/policy before extension startup.
// The control plane supplies the user input and model policy; neither comes from the runner.
type RunCheckpointParams struct {
	RunID string `json:"runId"`
	CWD   string `json:"cwd"`
}

// RunReloadParams replaces an idle environment without ending its run.
type RunReloadParams struct {
	RunID                       string `json:"runId"`
	ExpectedEnvironmentRevision int64  `json:"expectedEnvironmentRevision"`
}

// RunCloseParams releases a pinned run environment.
type RunCloseParams struct {
	RunID   string                    `json:"runId"`
	Outcome *llmtypes.AgentRunOutcome `json:"outcome,omitempty"`
}

// RunCancelParams cancels active runner operations for one run.
type RunCancelParams struct {
	RunID  string `json:"runId"`
	Reason string `json:"reason,omitempty"`
}

// EnvironmentErrorParams reports a runner-side asynchronous run failure.
type EnvironmentErrorParams struct {
	RunID   string `json:"runId"`
	Message string `json:"message"`
}

// OperationCancelParams cancels one in-flight JSON-RPC request by its wire ID.
type OperationCancelParams struct {
	RequestID string `json:"requestId"`
}

// ToolWakeClockParams wakes clock_sleep within one tool.execute request without cancelling it.
type ToolWakeClockParams struct {
	RequestID string `json:"requestId"`
}

// WorkspaceDiscoverParams selects runner-owned resources without opening a model turn.
type WorkspaceDiscoverParams struct {
	// Profile selects an embedded runner's trusted daemon environment projection.
	// Standalone runners ignore it and retain their own environment policy.
	Profile            string                     `json:"profile,omitempty"`
	CWD                string                     `json:"cwd,omitempty"`
	EnvironmentProfile string                     `json:"environmentProfile,omitempty"`
	Options            *llmtypes.ExecutionOptions `json:"options,omitempty"`
}

// Validate rejects model choices before a discovery probe can start resources.
func (p WorkspaceDiscoverParams) Validate() error {
	if err := p.Options.Validate(); err != nil {
		return err
	}
	if p.Options.HasModelOptions() || (p.Options != nil && (p.Options.MaxTurns != nil || p.Options.UseWeakModel != nil)) {
		return errors.New("discovery options may contain only environment restrictions")
	}
	return nil
}

// UnmarshalJSON keeps explicit null restrictions distinct from omission.
func (p *WorkspaceDiscoverParams) UnmarshalJSON(data []byte) error {
	type plain WorkspaceDiscoverParams
	var value plain
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if raw, ok := fields["options"]; ok && string(raw) == "null" {
		return errors.New("discovery options must not be null; omit options to inherit")
	}
	*p = WorkspaceDiscoverParams(value)
	return p.Validate()
}

// WorkspaceDiscoverResult identifies the exact runner environment used for discovery.
type WorkspaceDiscoverResult struct {
	RunID              string                  `json:"runId,omitempty"`
	Shortcuts          []ShortcutDescriptor    `json:"shortcuts,omitempty"`
	CWD                string                  `json:"cwd"`
	EnvironmentProfile string                  `json:"environmentProfile,omitempty"`
	Digest             string                  `json:"digest"`
	Commands           []slashcommands.Command `json:"commands"`
	ExtensionCount     *int                    `json:"extensionCount,omitempty"` // Advisory; nil means unknown.
}

// ShortcutDescriptor identifies one effective runner-owned registration.
type ShortcutDescriptor struct {
	Key         string `json:"key"`
	Description string `json:"description,omitempty"`
	ExtensionID string `json:"extensionId"`
	Generation  uint64 `json:"generation"`
}

// WorkspaceCWDHintsParams resolves path suggestions on the runner host.
type WorkspaceCWDHintsParams struct {
	Profile            string `json:"profile,omitempty"`
	CWD                string `json:"cwd,omitempty"`
	EnvironmentProfile string `json:"environmentProfile,omitempty"`
	Query              string `json:"query,omitempty"`
}

// DirectoryHint is one accessible runner directory.
type DirectoryHint struct {
	Path string `json:"path"`
}

// WorkspaceCWDHintsResult contains runner-host paths, never daemon-home abbreviations.
type WorkspaceCWDHintsResult struct {
	BaseDir string          `json:"baseDir"`
	Query   string          `json:"query,omitempty"`
	Hints   []DirectoryHint `json:"hints"`
}

// WorkspaceMessageHistoryParams lists composer history when Entry is nil, or
// appends one raw message otherwise. The runner resolves CWD and replaces the
// entry's scope and source with its own workspace scope and "tui".
type WorkspaceMessageHistoryParams struct {
	CWD   string                `json:"cwd,omitempty"`
	Entry *messagehistory.Entry `json:"entry,omitempty"`
}

// WorkspaceMessageHistoryResult returns runner-resolved paths. List responses
// contain a bounded selection of newest complete messages in chronological order;
// append responses omit Messages.
type WorkspaceMessageHistoryResult struct {
	CWD      string   `json:"cwd"`
	ScopeCWD string   `json:"scopeCwd"`
	Messages []string `json:"messages,omitempty"`
}

// WorkspaceExtensionCallParams carries one approved web plugin call. The daemon
// supplies the binding and identity; the runner supplies its own ID. Exactly one
// of ConversationID and DraftID identifies the workspace.
type WorkspaceExtensionCallParams struct {
	// Only the daemon assigns a worker. Direct and sequential calls use zero.
	Worker             int             `json:"worker,omitempty"`
	Plugin             string          `json:"plugin"`
	Digest             string          `json:"digest"`
	Extension          string          `json:"extension"`
	Method             string          `json:"method"`
	Version            int             `json:"version"`
	Input              json.RawMessage `json:"input"`
	UserID             string          `json:"userId"`
	Roles              []string        `json:"roles"`
	ConversationID     string          `json:"conversationId,omitempty"`
	DraftID            string          `json:"draftId,omitempty"`
	CWD                string          `json:"cwd"`
	Profile            string          `json:"profile,omitempty"`
	EnvironmentProfile string          `json:"environmentProfile,omitempty"`
}

// WorkspaceExtensionCallResult contains either a JSON value (including null)
// or a stable public error code, never extension diagnostics.
type WorkspaceExtensionCallResult struct {
	// Omit only a nil RawMessage. JSON v2's omitempty would also drop
	// successful null, "", [] and {} values from the HTTP response.
	Result json.RawMessage `json:"result,omitzero"`
	Error  string          `json:"error,omitempty"`
}

// WorkspaceGitDiffParams asks a runner to inspect the selected directory.
type WorkspaceGitDiffParams struct {
	CWD string `json:"cwd,omitempty"`
}

// WorkspaceGitDiffResult is a bounded git diff snapshot from a runner workspace.
type WorkspaceGitDiffResult struct {
	CWD       string `json:"cwd"`
	Diff      string `json:"diff"`
	HasDiff   bool   `json:"hasDiff"`
	GitRoot   string `json:"gitRoot,omitempty"`
	ExitCode  int    `json:"exitCode"`
	Truncated bool   `json:"truncated,omitempty"`
}

// WorkspaceBrowserParams identifies a conversation's browser session in one runner directory.
type WorkspaceBrowserParams struct {
	ConversationID string `json:"conversationId"`
	CWD            string `json:"cwd,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
	Draft          bool   `json:"draft,omitempty"`
}

// WorkspaceBrowserConnectParams authorizes one outbound streaming attachment.
type WorkspaceBrowserConnectParams struct {
	ConversationID string `json:"conversationId"`
	CWD            string `json:"cwd,omitempty"`
	SessionID      string `json:"sessionId"`
	RelayToken     string `json:"relayToken"`
}

// WorkspaceBrowserAssetParams reads a bounded chunk of operator-installed DevTools assets.
type WorkspaceBrowserAssetParams struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
}

// WorkspaceSessionsDiscardParams discards all workspace sessions for one abandoned draft.
type WorkspaceSessionsDiscardParams struct {
	ConversationID string `json:"conversationId"`
}

// WorkspaceSessionsHeartbeatParams renews an existing draft workspace lease.
type WorkspaceSessionsHeartbeatParams struct {
	ConversationID string `json:"conversationId"`
}

// WorkspaceTerminalOpenParams opens or reattaches to a conversation's terminal in one runner directory.
type WorkspaceTerminalOpenParams struct {
	ConversationID string `json:"conversationId"`
	CWD            string `json:"cwd,omitempty"`
	TerminalID     string `json:"terminalId,omitempty"`
	Rows           int    `json:"rows,omitempty"`
	Cols           int    `json:"cols,omitempty"`
	Draft          bool   `json:"draft,omitempty"`
}

// WorkspaceTerminalCloseParams closes one terminal tab without creating a session.
// With SessionID, CWD is the canonical directory returned by open, not a path to resolve.
type WorkspaceTerminalCloseParams struct {
	ConversationID string `json:"conversationId"`
	CWD            string `json:"cwd,omitempty"`
	TerminalID     string `json:"terminalId,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
}

// ValidateWorkspaceTerminalID bounds tab identities; empty selects the legacy default terminal.
func ValidateWorkspaceTerminalID(id string) error {
	if len(id) > 128 {
		return errors.New("invalid terminal ID: must be at most 128 ASCII letters, digits, dashes or underscores")
	}
	for _, char := range id {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '-' || char == '_' {
			continue
		}
		return errors.New("invalid terminal ID: must contain only ASCII letters, digits, dashes or underscores")
	}
	return nil
}

// WorkspaceTerminalOpenResult describes one persistent runner terminal session.
type WorkspaceTerminalOpenResult struct {
	SessionID    string `json:"sessionId"`
	CWD          string `json:"cwd"`
	Name         string `json:"name"`
	Git          bool   `json:"git"`
	PID          int    `json:"pid,omitempty"`
	ReplayCursor uint64 `json:"replayCursor"`
	WriteCursor  uint64 `json:"writeCursor"`
}

// WorkspaceTerminalReadParams long-polls terminal output from one absolute cursor.
type WorkspaceTerminalReadParams struct {
	SessionID string `json:"sessionId"`
	Cursor    uint64 `json:"cursor"`
	MaxBytes  int    `json:"maxBytes,omitempty"`
	WaitMS    int    `json:"waitMs,omitempty"`
}

// WorkspaceTerminalStatus observes a terminal without changing its session scope.
type WorkspaceTerminalStatus struct {
	CWD               string `json:"cwd"`
	HomeDir           string `json:"homeDir,omitempty"`
	ForegroundCommand string `json:"foregroundCommand"`
}

// WorkspaceTerminalReadResult returns the next bounded terminal output chunk.
type WorkspaceTerminalReadResult struct {
	Data       []byte                   `json:"data,omitempty"`
	NextCursor uint64                   `json:"nextCursor"`
	Truncated  bool                     `json:"truncated,omitempty"`
	Exited     bool                     `json:"exited,omitempty"`
	ExitCode   int                      `json:"exitCode,omitempty"`
	Status     *WorkspaceTerminalStatus `json:"status,omitempty"`
}

// WorkspaceTerminalInputParams writes bytes to a runner terminal session.
type WorkspaceTerminalInputParams struct {
	SessionID string `json:"sessionId"`
	Data      []byte `json:"data"`
}

// WorkspaceTerminalResizeParams resizes a runner terminal session.
type WorkspaceTerminalResizeParams struct {
	SessionID string `json:"sessionId"`
	Rows      int    `json:"rows"`
	Cols      int    `json:"cols"`
}
