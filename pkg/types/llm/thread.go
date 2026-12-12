package llm

import (
	"context"
	"errors"
	"strings"
	"time"

	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

const (
	InitiatorUser  = "user"
	InitiatorAgent = "agent"
)

// ErrConversationForkUnavailable indicates that the active thread cannot create
// a durable fork, typically because conversation persistence is disabled.
var ErrConversationForkUnavailable = errors.New("conversation persistence is not enabled")

// ErrPersistentDeadline distinguishes the turn budget from a network timeout.
var ErrPersistentDeadline = persistentDeadlineError{}

type persistentDeadlineError struct{}

func (persistentDeadlineError) Error() string {
	return "Persistent reasoning reached its 24-hour limit. Send another message to continue."
}

func (persistentDeadlineError) Unwrap() error { return context.DeadlineExceeded }

// Message represents a chat message
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type userMessageSourceKey struct{}

// WithUserMessageSource tags only the next explicit AddUserMessage call. Do not
// use this context for an entire run, which may insert unrelated host messages.
func WithUserMessageSource(ctx context.Context, sourceID string) context.Context {
	return context.WithValue(ctx, userMessageSourceKey{}, sourceID)
}

// UserMessageSource returns trusted host provenance, never model-supplied text.
func UserMessageSource(ctx context.Context) string {
	sourceID, _ := ctx.Value(userMessageSourceKey{}).(string)
	return sourceID
}

// AgentRunStatus is the terminal status of an agent run.
type AgentRunStatus string

const (
	AgentRunStatusSucceeded AgentRunStatus = "succeeded"
	AgentRunStatusFailed    AgentRunStatus = "failed"
	AgentRunStatusCanceled  AgentRunStatus = "canceled"
)

// AgentRunReason describes why an agent run finished.
type AgentRunReason string

const (
	AgentRunReasonCompleted        AgentRunReason = "completed"
	AgentRunReasonError            AgentRunReason = "error"
	AgentRunReasonCanceled         AgentRunReason = "canceled"
	AgentRunReasonDeadlineExceeded AgentRunReason = "deadline_exceeded"
	AgentRunReasonTurnLimit        AgentRunReason = "turn_limit"
)

// AgentRunOutcome describes a terminal run, independently of whether its environment stays alive.
type AgentRunOutcome struct {
	Status AgentRunStatus `json:"status"`
	Reason AgentRunReason `json:"reason,omitempty"`
	Error  string         `json:"error,omitempty"`
}

// NewAgentRunOutcome classifies a run exit. A success reason may distinguish a
// turn limit from normal completion; errors take precedence over that reason.
func NewAgentRunOutcome(runErr error, reason AgentRunReason) AgentRunOutcome {
	if runErr == nil {
		if reason == "" {
			reason = AgentRunReasonCompleted
		}
		return AgentRunOutcome{Status: AgentRunStatusSucceeded, Reason: reason}
	}
	outcome := AgentRunOutcome{Status: AgentRunStatusFailed, Reason: AgentRunReasonError, Error: runErr.Error()}
	switch {
	case errors.Is(runErr, context.DeadlineExceeded):
		outcome.Status, outcome.Reason = AgentRunStatusCanceled, AgentRunReasonDeadlineExceeded
	case errors.Is(runErr, context.Canceled):
		outcome.Status, outcome.Reason = AgentRunStatusCanceled, AgentRunReasonCanceled
	}
	return outcome
}

// CompactionMarker describes a completed context replacement for display, not inference.
type CompactionMarker struct {
	ID        string    `json:"id"`
	Method    string    `json:"method"` // "api" or "summary"
	Summary   string    `json:"summary,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// MessageOpt represents options for sending messages
type MessageOpt struct {
	// UserMessageSource is trusted host provenance for the incoming user item only.
	UserMessageSource string `json:"-"`
	// Initiator identifies whether a Copilot-backed request originated from the user or agent internals.
	// Empty means "user".
	Initiator string
	// PromptCache indicates if prompt caching should be used
	PromptCache bool
	// UseWeakModel allows temporarily overriding the model for this message
	UseWeakModel bool
	// NoToolUse indicates that no tool use should be performed
	NoToolUse bool
	// NoSaveConversation indicates that the following conversation should not be saved
	NoSaveConversation bool
	// Images contains image paths or URLs to include with the message
	Images []string
	// MaxTurns limits the number of turns within a single SendMessage call
	// A value of 0 means no limit, and negative values are treated as 0
	MaxTurns int
	// CompactRatio is the ratio of context window at which to trigger auto-compact (>0.0-1.0).
	// A zero value uses the thread/configured default; it does not disable auto-compaction.
	CompactRatio float64
	// DisableUsageLog disables LLM usage logging for this message
	DisableUsageLog bool
}

// ResolvedInitiator returns the normalized initiator, defaulting to user.
func (o MessageOpt) ResolvedInitiator() string {
	initiator := strings.ToLower(strings.TrimSpace(o.Initiator))
	if initiator == "" {
		return InitiatorUser
	}
	return initiator
}

// WithInitiator returns a copy with the provided initiator set.
func (o MessageOpt) WithInitiator(initiator string) MessageOpt {
	o.Initiator = initiator
	return o
}

// WithTurnInitiator returns a copy whose initiator is derived from whether the message
// is the first user-facing turn or an internal follow-up turn.
func (o MessageOpt) WithTurnInitiator(turnCount int) MessageOpt {
	if strings.TrimSpace(o.Initiator) != "" {
		return o
	}
	if turnCount > 0 {
		o.Initiator = InitiatorAgent
		return o
	}
	o.Initiator = InitiatorUser
	return o
}

// ConversationForker snapshots the current live context into a new persisted
// conversation without mutating the source thread.
type ConversationForker interface {
	ForkConversation(ctx context.Context) (string, error)
}

// PendingUserMessageSaver checkpoints admitted input without appending it to the
// live model context. Command/user-message transformations and pre-turn
// compaction still run before SendMessage appends the input exactly once.
type PendingUserMessageSaver interface {
	SavePendingUserMessage(context.Context, string, ...string) error
}

// Thread represents a conversation thread with an LLM
type Thread interface {
	// SetState sets the state for the thread
	SetState(s tooltypes.State)
	// GetState returns the current state of the thread
	GetState() tooltypes.State
	// AddUserMessage adds a user message with optional images to the thread
	AddUserMessage(ctx context.Context, message string, imagePaths ...string)
	// SendMessage sends a message to the LLM and processes the response
	SendMessage(ctx context.Context, message string, handler MessageHandler, opt MessageOpt) (finalOutput string, err error)
	// GetUsage returns the current token usage for the thread
	GetUsage() Usage
	// GetConversationID returns the current conversation ID
	GetConversationID() string
	// SetConversationID sets the conversation ID
	SetConversationID(id string)
	// SaveConversation saves the current thread to the conversation store.
	SaveConversation(ctx context.Context) error
	// IsPersisted returns whether this thread is being persisted
	IsPersisted() bool
	// EnablePersistence loads existing state and enables persistence, or returns an error with persistence disabled.
	// Disabling persistence cannot fail.
	EnablePersistence(ctx context.Context, enabled bool) error
	// Provider returns the provider of the thread
	Provider() string
	// GetMessages returns the messages from the thread
	GetMessages() ([]Message, error)
	// GetConfig returns the configuration of the thread
	GetConfig() Config
	// AggregateSubagentUsage aggregates usage from a subagent into this thread's usage
	// This aggregates token counts and costs but NOT context window (which should remain isolated)
	AggregateSubagentUsage(usage Usage)
	// SetMetadataValue stores provider-neutral conversation metadata for persistence.
	SetMetadataValue(key string, value any)
	// GetMetadata returns provider-neutral conversation metadata.
	GetMetadata() map[string]any
}
