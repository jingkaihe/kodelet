// Package acptypes defines types for the Agent Client Protocol (ACP).
// ACP is a protocol for communication between AI coding agents and client
// applications (IDEs, text editors, or other UIs).
package acptypes

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/pkg/errors"
)

// ProtocolVersion is the ACP protocol version (major only)
const ProtocolVersion = 1

// Request represents a JSON-RPC 2.0 request
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response represents a JSON-RPC 2.0 response
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Notification represents a JSON-RPC 2.0 notification (no ID)
type Notification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCError represents a JSON-RPC 2.0 error
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Standard JSON-RPC error codes
const (
	ErrCodeParseError     = -32700
	ErrCodeInvalidRequest = -32600
	ErrCodeMethodNotFound = -32601
	ErrCodeInvalidParams  = -32602
	ErrCodeInternalError  = -32603
	// ErrCodeResourceNotFound is ACP's error for a missing resource, such as
	// an unknown conversation.
	ErrCodeResourceNotFound = -32002
)

// SessionID uniquely identifies an ACP session
type SessionID string

// Implementation provides info about a client or agent
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

// AgentCapabilities advertised during initialization
type AgentCapabilities struct {
	LoadSession         bool                 `json:"loadSession,omitempty"`
	PromptCapabilities  *PromptCapabilities  `json:"promptCapabilities,omitempty"`
	SessionCapabilities *SessionCapabilities `json:"sessionCapabilities,omitempty"`
	Meta                map[string]any       `json:"_meta,omitempty"`
}

// PromptCapabilities describes what content types the agent supports
type PromptCapabilities struct {
	Image           bool `json:"image,omitempty"`
	Audio           bool `json:"audio,omitempty"`
	EmbeddedContext bool `json:"embeddedContext,omitempty"`
}

// SessionCapabilities describes session features
type SessionCapabilities struct {
	SetMode bool `json:"setMode,omitempty"`
}

// ClientCapabilities received during initialization
type ClientCapabilities struct {
	FS       *FSCapabilities `json:"fs,omitempty"`
	Terminal bool            `json:"terminal,omitempty"`
	Meta     map[string]any  `json:"_meta,omitempty"`
}

// FSCapabilities describes file system support
type FSCapabilities struct {
	ReadTextFile  bool `json:"readTextFile,omitempty"`
	WriteTextFile bool `json:"writeTextFile,omitempty"`
}

// InitializeRequest is sent by client to initialize the agent
type InitializeRequest struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         *Implementation    `json:"clientInfo,omitempty"`
}

// InitializeResponse is sent by agent in response to initialize
type InitializeResponse struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         *Implementation   `json:"agentInfo,omitempty"`
	AuthMethods       []AuthMethod      `json:"authMethods"`
	Meta              map[string]any    `json:"_meta,omitempty"`
}

// AuthMethod describes an authentication method
type AuthMethod struct {
	Type string `json:"type"`
}

// NewSessionRequest creates a new session
type NewSessionRequest struct {
	CWD  string         `json:"cwd"`
	Meta map[string]any `json:"_meta,omitempty"`
}

// ConversationHierarchyParent reads the versioned creation-only ACP hierarchy extension.
func ConversationHierarchyParent(meta map[string]any) (string, error) {
	value, present := meta["conversationHierarchy"]
	if !present {
		return "", nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", errors.Wrap(err, "invalid conversationHierarchy metadata")
	}
	var hierarchy struct {
		Version              int    `json:"version"`
		ParentConversationID string `json:"parentConversationId"`
	}
	if err := json.Unmarshal(data, &hierarchy); err != nil {
		return "", errors.Wrap(err, "invalid conversationHierarchy metadata")
	}
	if hierarchy.Version != 1 || strings.TrimSpace(hierarchy.ParentConversationID) == "" {
		return "", errors.New("conversationHierarchy requires version 1 and a nonempty parentConversationId")
	}
	return hierarchy.ParentConversationID, nil
}

// NewSessionResponse returns the new session ID
type NewSessionResponse struct {
	SessionID SessionID         `json:"sessionId"`
	Modes     *SessionModeState `json:"modes,omitempty"`
	Meta      map[string]any    `json:"_meta,omitempty"`
}

// SessionModeState describes available session modes
type SessionModeState struct {
	Mode    string   `json:"mode,omitempty"`
	Options []string `json:"options,omitempty"`
}

// LoadSessionRequest loads an existing session
type LoadSessionRequest struct {
	SessionID SessionID      `json:"sessionId"`
	CWD       string         `json:"cwd"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// LoadSessionResponse returns the loaded session info
type LoadSessionResponse struct {
	Modes *SessionModeState `json:"modes,omitempty"`
	Meta  map[string]any    `json:"_meta,omitempty"`
}

// ContentBlock represents different content types in prompts and responses
type ContentBlock struct {
	Type        string            `json:"type"`
	Text        string            `json:"text,omitempty"`
	Data        string            `json:"data,omitempty"`
	MimeType    string            `json:"mimeType,omitempty"`
	URI         string            `json:"uri,omitempty"`
	Name        string            `json:"name,omitempty"`
	Resource    *EmbeddedResource `json:"resource,omitempty"`
	Annotations *Annotations      `json:"annotations,omitempty"`
	Meta        map[string]any    `json:"_meta,omitempty"`
}

// ContentBlockType constants
const (
	ContentTypeText         = "text"
	ContentTypeImage        = "image"
	ContentTypeAudio        = "audio"
	ContentTypeResource     = "resource"
	ContentTypeResourceLink = "resource_link"
)

// EmbeddedResource represents an embedded resource in content
type EmbeddedResource struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// Annotations provides metadata for content
type Annotations struct {
	Audience []string `json:"audience,omitempty"`
	Priority float64  `json:"priority,omitempty"`
}

// PromptRequest sends a prompt to the agent
type PromptRequest struct {
	SessionID SessionID      `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// PromptResponse indicates prompt completion
type PromptResponse struct {
	StopReason StopReason     `json:"stopReason"`
	Meta       map[string]any `json:"_meta,omitempty"`
}

// Conversation extension methods search, read, and stop server conversations
// without opening a session. Agents advertise them with _meta.conversations.version.
const (
	ConversationStatusMethod = "_conversation/status"
	ConversationStopMethod   = "_conversation/stop"
	ConversationSearchMethod = "_conversation/search"
	ConversationGetMethod    = "_conversation/get"
	// ConversationQueryMethod is advertised by _meta.conversations.query.
	ConversationQueryMethod = "_conversation/query"
)

// ConversationQueryRequest runs one read-only SQL statement (SELECT, WITH, or
// VALUES) against the daemon's conversation event log.
type ConversationQueryRequest struct {
	SQL string `json:"sql"`
	// MaxRows is 1-1000; 0 uses 100.
	MaxRows int `json:"maxRows,omitempty"`
	// MaxCellChars caps each text value, 1-100000; 0 uses 4000.
	MaxCellChars int `json:"maxCellChars,omitempty"`
}

// ConversationQueryResponse holds a query's columns and rows. Values are JSON
// numbers, strings, or null; truncated text ends with "… [+N chars]".
type ConversationQueryResponse struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
	// Truncated reports that the query produced more rows than were returned.
	Truncated bool `json:"truncated"`
	// TruncatedCells counts text values cut at MaxCellChars.
	TruncatedCells int `json:"truncatedCells"`
	// IndexPending counts conversations not yet in the event log; results
	// may be incomplete while it is nonzero.
	IndexPending int   `json:"indexPending"`
	ElapsedMs    int64 `json:"elapsedMs"`
}

// ConversationSearchRequest searches saved conversations by full text, most
// relevant first. Bare words match as prefixes and "quoted text" as an exact
// phrase; all terms must appear in the same message.
type ConversationSearchRequest struct {
	Query string `json:"query"`
	// CWD keeps only conversations saved with this exact absolute directory.
	CWD string `json:"cwd,omitempty"`
	// RunnerID keeps only conversations on this runner.
	RunnerID string `json:"runnerId,omitempty"`
	// Limit is 1-100 conversations; 0 uses 10.
	Limit  int `json:"limit,omitempty"`
	Offset int `json:"offset,omitempty"`
	// Matches is 1-10 highlighted excerpts per conversation; 0 uses 3.
	Matches int `json:"matches,omitempty"`
}

// ConversationSearchResponse lists one page of matching conversations.
type ConversationSearchResponse struct {
	Conversations []ConversationSearchResult `json:"conversations"`
	// Total counts every matching conversation, not only this page.
	Total int `json:"total"`
	// SearchPending counts conversations not yet indexed; results may be
	// incomplete while it is nonzero.
	SearchPending int `json:"searchPending"`
}

// ConversationSearchResult is one matching conversation.
type ConversationSearchResult struct {
	ID           string                    `json:"id"`
	Title        string                    `json:"title"`
	CWD          string                    `json:"cwd,omitempty"`
	RunnerID     string                    `json:"runnerId,omitempty"`
	CreatedAt    time.Time                 `json:"createdAt"`
	UpdatedAt    time.Time                 `json:"updatedAt"`
	MessageCount int                       `json:"messageCount"`
	MatchCount   int                       `json:"matchCount"`
	Matches      []ConversationSearchMatch `json:"matches"`
}

// ConversationSearchMatch is a highlighted excerpt; matched terms are wrapped in "**".
type ConversationSearchMatch struct {
	// EntryIndex is the entry's position in the transcript; the title uses -1.
	EntryIndex int    `json:"entryIndex"`
	Role       string `json:"role,omitempty"`
	// Kind is title, text, tool-use, or compaction.
	Kind    string `json:"kind"`
	Snippet string `json:"snippet"`
}

// Conversation transcript formats returned by _conversation/get.
const (
	// ConversationFormatMarkdown renders the transcript, including tool calls
	// and results, after a metadata header, like `kodelet conversation show
	// --format markdown`.
	ConversationFormatMarkdown = "markdown"
	// ConversationFormatMessages lists display messages as role and content.
	ConversationFormatMessages = "messages"
)

// ConversationGetRequest reads one saved conversation's transcript.
type ConversationGetRequest struct {
	ConversationID string `json:"conversationId"`
	// Format is markdown (the default) or messages.
	Format string `json:"format,omitempty"`
	// TruncateToolResults shortens verbose tool results in markdown.
	TruncateToolResults bool `json:"truncateToolResults,omitempty"`
}

// ConversationGetResponse is a saved conversation's metadata and transcript in
// the requested format: Markdown for markdown, Messages for messages.
type ConversationGetResponse struct {
	ID        string                `json:"id"`
	Title     string                `json:"title"`
	CWD       string                `json:"cwd,omitempty"`
	RunnerID  string                `json:"runnerId,omitempty"`
	CreatedAt time.Time             `json:"createdAt"`
	UpdatedAt time.Time             `json:"updatedAt"`
	Markdown  string                `json:"markdown,omitempty"`
	Messages  []ConversationMessage `json:"messages,omitzero"`
}

// ConversationMessage is one display message of a saved conversation.
type ConversationMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ConversationStatusRequest asks for one conversation's status.
type ConversationStatusRequest struct {
	ConversationID string `json:"conversationId"`
}

// ConversationStopRequest stops a conversation's running turn. With TurnID,
// only that turn is stopped, including one that has not started yet.
type ConversationStopRequest struct {
	ConversationID string `json:"conversationId"`
	TurnID         string `json:"turnId,omitempty"`
}

// SessionSteeringMethod is the established ACP extension method for steering a session.
const SessionSteeringMethod = "_session/steering"

// SteeringIdleBehaviorPromptRequired asks the agent to leave idle steering content host-owned.
const SteeringIdleBehaviorPromptRequired = "promptRequired"

// SessionSteeringOptions configures steering behavior for an idle session.
type SessionSteeringOptions struct {
	IdleBehavior string `json:"idleBehavior,omitempty"`
}

// SessionSteeringMeta contains extension-specific steering options.
type SessionSteeringMeta struct {
	Steering *SessionSteeringOptions `json:"steering,omitempty"`
}

// SessionSteeringRequest injects prompt content into a running session turn.
type SessionSteeringRequest struct {
	SessionID SessionID            `json:"sessionId"`
	Prompt    []ContentBlock       `json:"prompt"`
	Meta      *SessionSteeringMeta `json:"_meta,omitempty"`
}

// SessionSteeringOutcome describes how a steering request was handled.
type SessionSteeringOutcome string

// Session steering outcomes.
const (
	SessionSteeringOutcomeInjected       SessionSteeringOutcome = "injected"
	SessionSteeringOutcomeStartedNewTurn SessionSteeringOutcome = "startedNewTurn"
	SessionSteeringOutcomePromptRequired SessionSteeringOutcome = "promptRequired"
	SessionSteeringOutcomeFailed         SessionSteeringOutcome = "failed"
)

// SessionSteeringResponse reports how the steering prompt was handled.
type SessionSteeringResponse struct {
	Outcome SessionSteeringOutcome `json:"outcome"`
	Reason  string                 `json:"reason,omitempty"`
}

// StopReason indicates why the agent stopped
type StopReason string

// StopReason values
const (
	StopReasonEndTurn         StopReason = "end_turn"
	StopReasonMaxTokens       StopReason = "max_tokens"
	StopReasonMaxTurnRequests StopReason = "max_turn_requests"
	StopReasonRefusal         StopReason = "refusal"
	StopReasonCancelled       StopReason = "cancelled"
)

// CancelRequest cancels an in-progress prompt
type CancelRequest struct {
	SessionID SessionID `json:"sessionId"`
}

// SessionUpdateType constants for session/update notifications
const (
	UpdateAgentMessageChunk = "agent_message_chunk"
	UpdateUserMessageChunk  = "user_message_chunk"
	UpdateThoughtChunk      = "agent_thought_chunk"
	UpdateToolCall          = "tool_call"
	UpdateToolCallUpdate    = "tool_call_update"
	UpdateAvailableCommands = "available_commands_update"
	UpdateModeChange        = "mode_change"
)

// ToolCallStatus indicates the status of a tool call
type ToolCallStatus string

// ToolCallStatus values
const (
	ToolStatusPending    ToolCallStatus = "pending"
	ToolStatusInProgress ToolCallStatus = "in_progress"
	ToolStatusCompleted  ToolCallStatus = "completed"
	ToolStatusFailed     ToolCallStatus = "failed"
)

// ToolKind categorizes tools by their purpose
type ToolKind string

// ToolKind values
const (
	ToolKindRead    ToolKind = "read"
	ToolKindEdit    ToolKind = "edit"
	ToolKindExecute ToolKind = "execute"
	ToolKindSearch  ToolKind = "search"
	ToolKindFetch   ToolKind = "fetch"
	ToolKindThink   ToolKind = "think"
	ToolKindOther   ToolKind = "other"
)

// ToolCallUpdate represents a tool_call session update
type ToolCallUpdate struct {
	SessionUpdate string            `json:"sessionUpdate"`
	ToolCallID    string            `json:"toolCallId"`
	ToolName      string            `json:"toolName,omitempty"`
	Title         string            `json:"title,omitempty"`
	Kind          ToolKind          `json:"kind,omitempty"`
	Status        ToolCallStatus    `json:"status"`
	RawInput      json.RawMessage   `json:"rawInput,omitempty"`
	Content       []ToolCallContent `json:"content,omitempty"`
}

// ToolCallContent represents content in a tool call result
type ToolCallContent struct {
	Type    string       `json:"type"`
	Content ContentBlock `json:"content,omitempty"`
	Path    string       `json:"path,omitempty"`
	OldText string       `json:"oldText,omitempty"`
	NewText string       `json:"newText,omitempty"`
}

// AgentMessageChunk represents an agent_message_chunk session update
type AgentMessageChunk struct {
	SessionUpdate string       `json:"sessionUpdate"`
	Content       ContentBlock `json:"content"`
}

// ThoughtChunk represents an agent_thought_chunk session update
type ThoughtChunk struct {
	SessionUpdate string       `json:"sessionUpdate"`
	Content       ContentBlock `json:"content"`
}

// AvailableCommandInput represents input specification for a command
type AvailableCommandInput struct {
	Hint string `json:"hint,omitempty"`
}

// AvailableCommand represents a slash command advertised to the client
type AvailableCommand struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Input       *AvailableCommandInput `json:"input,omitempty"`
}

// AvailableCommandsUpdate represents an available_commands_update session update
type AvailableCommandsUpdate struct {
	SessionUpdate     string             `json:"sessionUpdate"`
	AvailableCommands []AvailableCommand `json:"availableCommands"`
}
