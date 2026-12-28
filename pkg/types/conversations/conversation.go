// Package conversations defines types and interfaces for conversation
// data structures, query options, and conversation records used
// throughout kodelet's conversation management system.
package conversations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/jingkaihe/kodelet/pkg/types/tools"
)

// ErrConversationNotFound identifies a missing durable conversation record.
var ErrConversationNotFound = errors.New("conversation not found")

const (
	// UserMessageSourcesMetadataKey maps archive-spanning raw user ordinals to delegated source IDs.
	UserMessageSourcesMetadataKey = "delegated_user_sources"
	// ExtensionMessagesMetadataKey maps the same raw user ordinals to extension provenance.
	ExtensionMessagesMetadataKey = "extension_messages"
	// FollowUpRevisionsMetadataKey stores per-extension/key revision watermarks.
	// Decimal strings preserve the entire int64 range through JSON metadata loads.
	FollowUpRevisionsMetadataKey = "extension_follow_up_revisions"
	// ParentConversationIDMetadataKey stores the explicit hierarchy parent, independently of fork provenance.
	ParentConversationIDMetadataKey = "parent_conversation_id"
	// ConversationForkMetadataKey stores durable conversation fork lineage.
	ConversationForkMetadataKey = "conversation_fork"
	// ConversationForkMetadataVersion is the current fork metadata schema version.
	ConversationForkMetadataVersion = 1
	// RunnerIDMetadataKey identifies a conversation whose environment belongs to a remote runner.
	RunnerIDMetadataKey = "runner_id"
	// RunnerEnvironmentProfileMetadataKey stores the runner-local profile independently from model policy.
	RunnerEnvironmentProfileMetadataKey = "environment_profile"
	// CodexResponsesWindowGenerationMetadataKey stores the logical Codex Responses
	// context-window generation. Forks intentionally start a new generation lineage.
	CodexResponsesWindowGenerationMetadataKey = "codex_responses_window_generation"
)

// ExtensionMessageMetadata identifies the source and display policy of one
// exact history entry without changing its model-facing content.
type ExtensionMessageMetadata struct {
	ExtensionID string `json:"extensionId"`
	Visibility  string `json:"visibility"`
}

// ConversationForkMode identifies how the source state was obtained.
type ConversationForkMode string

const (
	// ConversationForkModeLiveSnapshot captures the active in-memory thread state.
	ConversationForkModeLiveSnapshot ConversationForkMode = "live_snapshot"
	// ConversationForkModeStoredCopy duplicates an already persisted conversation record.
	ConversationForkModeStoredCopy ConversationForkMode = "stored_copy"
	// ConversationForkInitiatorTypeExtensionTool identifies an extension tool request.
	ConversationForkInitiatorTypeExtensionTool = "extension_tool"
)

// ConversationForkInitiator identifies the host operation that requested a fork.
type ConversationForkInitiator struct {
	Type        string `json:"type"`
	ExtensionID string `json:"extension_id,omitempty"`
	ToolName    string `json:"tool_name,omitempty"`
}

// ConversationForkMetadata describes the durable lineage of a forked conversation.
type ConversationForkMetadata struct {
	Version              int                        `json:"version"`
	SourceConversationID string                     `json:"source_conversation_id"`
	RootConversationID   string                     `json:"root_conversation_id"`
	Depth                int                        `json:"depth"`
	Mode                 ConversationForkMode       `json:"mode"`
	Initiator            *ConversationForkInitiator `json:"initiator,omitempty"`
}

// ConversationForkOptions configures metadata attached to a forked conversation.
type ConversationForkOptions struct {
	Mode      ConversationForkMode
	Initiator *ConversationForkInitiator
	AsChild   bool
}

type conversationForkAsChildContextKey struct{}

// ParentConversationIDFromMetadata returns the explicitly declared parent, never a fork source.
func ParentConversationIDFromMetadata(metadata map[string]any) string {
	parentID, _ := metadata[ParentConversationIDMetadataKey].(string)
	return strings.TrimSpace(parentID)
}

// ContextWithConversationForkAsChild declares whether a fork also establishes hierarchy.
func ContextWithConversationForkAsChild(ctx context.Context, asChild bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, conversationForkAsChildContextKey{}, asChild)
}

// ConversationForkAsChildFromContext reports whether the requested fork is a child.
func ConversationForkAsChildFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	asChild, _ := ctx.Value(conversationForkAsChildContextKey{}).(bool)
	return asChild
}

type conversationForkInitiatorContextKey struct{}

// ContextWithConversationForkInitiator attaches the operation requesting a live fork.
func ContextWithConversationForkInitiator(ctx context.Context, initiator ConversationForkInitiator) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	initiator.Type = strings.TrimSpace(initiator.Type)
	initiator.ExtensionID = strings.TrimSpace(initiator.ExtensionID)
	initiator.ToolName = strings.TrimSpace(initiator.ToolName)
	if initiator.Type == "" {
		return ctx
	}
	return context.WithValue(ctx, conversationForkInitiatorContextKey{}, initiator)
}

// ConversationForkInitiatorFromContext returns the operation requesting a live fork.
func ConversationForkInitiatorFromContext(ctx context.Context) (ConversationForkInitiator, bool) {
	if ctx == nil {
		return ConversationForkInitiator{}, false
	}
	initiator, ok := ctx.Value(conversationForkInitiatorContextKey{}).(ConversationForkInitiator)
	return initiator, ok && initiator.Type != ""
}

// ConversationForkInitiatorFromMetadata returns the operation that created a persisted fork.
func ConversationForkInitiatorFromMetadata(metadata map[string]any) (ConversationForkInitiator, bool) {
	forkMetadata, ok := conversationForkMetadataFromMetadata(metadata)
	if !ok || forkMetadata.Initiator == nil {
		return ConversationForkInitiator{}, false
	}
	initiator := *forkMetadata.Initiator
	initiator.Type = strings.TrimSpace(initiator.Type)
	initiator.ExtensionID = strings.TrimSpace(initiator.ExtensionID)
	initiator.ToolName = strings.TrimSpace(initiator.ToolName)
	return initiator, initiator.Type != ""
}

// QueryOptions provides filtering and sorting options for conversation queries
type QueryOptions struct {
	StartDate *time.Time
	EndDate   *time.Time
	// SearchTerm covers titles, IDs, CWDs, messages, tool inputs, and compaction
	// summaries. Bare words match prefixes; quoted text is exact. All terms
	// must match one entry.
	SearchTerm    string
	SearchMatches int // Highlighted matches to return per conversation when searching
	Provider      string
	CWD           string // Filter by canonical working directory
	RunnerID      string // Filter by durable runner affinity
	ProjectID     string // Filter by project; projects.Unassigned selects conversations in none
	Limit         int
	Offset        int
	SortBy        string // Field to sort by; "relevance" requires a search term
	SortOrder     string // "asc" or "desc"
}

// ConversationRecord represents a persisted conversation with its messages and metadata
type ConversationRecord struct {
	ID                string                                `json:"id"`
	CWD               string                                `json:"cwd,omitempty"`
	RawMessages       json.RawMessage                       `json:"rawMessages"` // Raw LLM provider messages
	CompactionHistory *CompactionHistory                    `json:"compactionHistory,omitempty"`
	Provider          string                                `json:"provider"` // e.g., "anthropic"
	Usage             llmtypes.Usage                        `json:"usage"`
	Summary           string                                `json:"summary,omitempty"`
	CreatedAt         time.Time                             `json:"createdAt"`
	UpdatedAt         time.Time                             `json:"updatedAt"`
	Metadata          map[string]any                        `json:"metadata,omitempty"`
	ToolResults       map[string]tools.StructuredToolResult `json:"toolResults,omitempty"` // Maps tool_call_id to structured result
	// ChangedToolResults limits a save to these and unstored results; nil saves all.
	ChangedToolResults map[string]struct{} `json:"-"`
}

// ConversationSummary provides a brief overview of a conversation
type ConversationSummary struct {
	ID                   string                    `json:"id"`
	ParentConversationID string                    `json:"parentConversationId,omitempty"`
	ProjectID            string                    `json:"projectId,omitempty"`
	CWD                  string                    `json:"cwd,omitempty"`
	MessageCount         int                       `json:"messageCount"`
	FirstMessage         string                    `json:"firstMessage"`
	Summary              string                    `json:"summary,omitempty"`
	Provider             string                    `json:"provider"`
	Metadata             map[string]any            `json:"metadata,omitempty"`
	Usage                llmtypes.Usage            `json:"usage"`
	CreatedAt            time.Time                 `json:"createdAt"`
	UpdatedAt            time.Time                 `json:"updatedAt"`
	IsRunning            bool                      `json:"isRunning,omitempty"`
	Search               *ConversationSearchResult `json:"search,omitempty"`
}

// QueryResult represents the result of a query operation
type QueryResult struct {
	ConversationSummaries []ConversationSummary `json:"conversationSummaries"`
	Total                 int                   `json:"total"`          // Represents the total number of the entries that match the query without pagination
	CWDs                  []string              `json:"cwds,omitempty"` // All distinct persisted working directories, independent of pagination
	QueryOptions
}

// NewConversationRecord creates a new conversation record with a unique ID
func NewConversationRecord(id string) ConversationRecord {
	now := time.Now()

	// If no ID is provided, generate one
	if id == "" {
		id = GenerateID()
	}

	return ConversationRecord{
		ID:          id,
		RawMessages: json.RawMessage("[]"),
		CreatedAt:   now,
		UpdatedAt:   now,
		Metadata:    make(map[string]any),
		ToolResults: make(map[string]tools.StructuredToolResult),
	}
}

// ForkConversationRecord creates an isolated copy of a conversation while
// resetting cumulative usage and preserving context-window accounting.
func ForkConversationRecord(source ConversationRecord) ConversationRecord {
	return ForkConversationRecordWithOptions(source, ConversationForkOptions{
		Mode: ConversationForkModeStoredCopy,
	})
}

// ForkConversationRecordWithOptions creates an isolated conversation copy and
// records its durable lineage.
func ForkConversationRecordWithOptions(source ConversationRecord, options ConversationForkOptions) ConversationRecord {
	forked := NewConversationRecord("")
	forked.RawMessages = append(json.RawMessage(nil), source.RawMessages...)
	forked.CompactionHistory = source.CompactionHistory.Clone()
	forked.CWD = source.CWD
	forked.Provider = source.Provider
	forked.Summary = source.Summary
	forked.Usage.CurrentContextWindow = source.Usage.CurrentContextWindow
	forked.Usage.MaxContextWindow = source.Usage.MaxContextWindow
	forked.Usage.ContextThinkingByResponse = maps.Clone(source.Usage.ContextThinkingByResponse)
	if source.Usage.ContextBreakdown != nil {
		breakdown := *source.Usage.ContextBreakdown
		if breakdown.ThinkingTokens != nil {
			thinking := *breakdown.ThinkingTokens
			breakdown.ThinkingTokens = &thinking
		}
		breakdown.Tools = slices.Clone(breakdown.Tools)
		forked.Usage.ContextBreakdown = &breakdown
	}
	if source.Metadata != nil {
		forked.Metadata = maps.Clone(source.Metadata)
		delete(forked.Metadata, ParentConversationIDMetadataKey)
		delete(forked.Metadata, CodexResponsesWindowGenerationMetadataKey)
		// Runner affinity is authoritative for a specific conversation ID and
		// must be explicitly re-established for the forked ID by the caller.
		delete(forked.Metadata, RunnerIDMetadataKey)
		delete(forked.Metadata, RunnerEnvironmentProfileMetadataKey)
	}
	if source.ToolResults != nil {
		forked.ToolResults = maps.Clone(source.ToolResults)
	}
	if options.AsChild {
		forked.Metadata[ParentConversationIDMetadataKey] = source.ID
	}

	mode := options.Mode
	if mode == "" {
		mode = ConversationForkModeStoredCopy
	}
	rootConversationID := source.ID
	depth := 1
	if parentFork, ok := conversationForkMetadataFromMetadata(source.Metadata); ok {
		rootConversationID = parentFork.RootConversationID
		depth = parentFork.Depth + 1
	}
	forkMetadata := ConversationForkMetadata{
		Version:              ConversationForkMetadataVersion,
		SourceConversationID: source.ID,
		RootConversationID:   rootConversationID,
		Depth:                depth,
		Mode:                 mode,
		Initiator:            options.Initiator,
	}
	forked.Metadata[ConversationForkMetadataKey] = conversationForkMetadataValue(forkMetadata)
	return forked
}

func conversationForkMetadataFromMetadata(metadata map[string]any) (ConversationForkMetadata, bool) {
	if metadata == nil {
		return ConversationForkMetadata{}, false
	}
	value, ok := metadata[ConversationForkMetadataKey]
	if !ok || value == nil {
		return ConversationForkMetadata{}, false
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ConversationForkMetadata{}, false
	}
	var forkMetadata ConversationForkMetadata
	if err := json.Unmarshal(raw, &forkMetadata); err != nil {
		return ConversationForkMetadata{}, false
	}
	if forkMetadata.RootConversationID == "" || forkMetadata.Depth < 1 {
		return ConversationForkMetadata{}, false
	}
	return forkMetadata, true
}

func conversationForkMetadataValue(metadata ConversationForkMetadata) map[string]any {
	value := map[string]any{
		"version":                metadata.Version,
		"source_conversation_id": metadata.SourceConversationID,
		"root_conversation_id":   metadata.RootConversationID,
		"depth":                  metadata.Depth,
		"mode":                   string(metadata.Mode),
	}
	if metadata.Initiator != nil {
		initiator := map[string]any{
			"type": metadata.Initiator.Type,
		}
		if metadata.Initiator.ExtensionID != "" {
			initiator["extension_id"] = metadata.Initiator.ExtensionID
		}
		if metadata.Initiator.ToolName != "" {
			initiator["tool_name"] = metadata.Initiator.ToolName
		}
		value["initiator"] = initiator
	}
	return value
}

// ToSummary converts a ConversationRecord to a ConversationSummary
func (cr *ConversationRecord) ToSummary() ConversationSummary {
	firstMessages := cr.RawMessages
	if history := cr.CompactionHistory; history != nil && len(history.Segments) > 0 {
		firstMessages = history.Segments[0].RawMessages
	}
	firstMessage := ""
	if len(firstMessages) > 0 {
		if text, ok := firstUserMessage(firstMessages); ok {
			firstMessage = applyConversationDisplay(text, parseConversationDisplayMetadata(cr.Metadata))
			if len(firstMessage) > 100 {
				firstMessage = firstMessage[:97] + "..."
			}
		}
	}

	// Estimate message count from the raw JSON (this is just an approximation)
	role := []byte(`"role"`)
	messageCount := bytes.Count(cr.RawMessages, role)
	if history := cr.CompactionHistory; history != nil {
		visible := 0
		err := history.eachVisibleItem(cr.RawMessages, func(item json.RawMessage) {
			visible += bytes.Count(item, role)
		})
		if err == nil {
			messageCount = visible
			for _, segment := range history.Segments {
				messageCount += bytes.Count(segment.RawMessages, role)
			}
		}
	}

	return ConversationSummary{
		ID:                   cr.ID,
		ParentConversationID: ParentConversationIDFromMetadata(cr.Metadata),
		CWD:                  cr.CWD,
		MessageCount:         messageCount,
		FirstMessage:         firstMessage,
		Summary:              cr.Summary,
		Provider:             cr.Provider,
		Metadata:             summaryMetadata(cr.Metadata),
		Usage:                cr.Usage.ForDisplay(),
		CreatedAt:            cr.CreatedAt,
		UpdatedAt:            cr.UpdatedAt,
	}
}

// firstUserMessage decodes items only up to the first user text. Like decoding
// the whole array, it finds nothing if any item is not an object.
func firstUserMessage(raw json.RawMessage) (string, bool) {
	var text string
	found := false
	err := EachJSONArrayItem(raw, func(_ int, item json.RawMessage) error {
		if kind := item.Kind(); kind != '{' && kind != 'n' {
			return errNotAnObject
		}
		if found {
			return nil
		}
		var msg map[string]any
		if err := json.Unmarshal(item, &msg); err != nil {
			return err
		}
		text, found = userMessageText(msg)
		return nil
	})
	return text, err == nil && found
}

var errNotAnObject = errors.New("message is not an object")

// userMessageText returns the text of a user message, if it has any.
func userMessageText(msg map[string]any) (string, bool) {
	if role, ok := msg["role"].(string); !ok || role != "user" {
		return "", false
	}
	if text, ok := msg["content"].(string); ok && text != "" {
		return text, true
	}
	if content, ok := msg["content"].([]any); ok && len(content) > 0 {
		if block, ok := content[0].(map[string]any); ok {
			if text, ok := block["text"].(string); ok {
				return text, true
			}
		}
	}
	return "", false
}

func parseConversationDisplayMetadata(metadata map[string]any) map[string]string {
	if len(metadata) == 0 {
		return nil
	}

	rawRoot, ok := metadata["message_display"]
	if !ok {
		rawRoot, ok = metadata["message_display_overrides"]
	}
	if !ok {
		return nil
	}

	root, ok := rawRoot.(map[string]any)
	if !ok {
		return nil
	}

	rawVersion, ok := root["v1"]
	if !ok {
		return nil
	}

	versionMap, ok := rawVersion.(map[string]any)
	if !ok {
		return nil
	}

	displays := make(map[string]string, len(versionMap))
	for key, rawDisplay := range versionMap {
		display := conversationDisplayValue(rawDisplay)
		if strings.TrimSpace(key) == "" || strings.TrimSpace(display) == "" {
			continue
		}
		displays[key] = display
	}
	return displays
}

func conversationDisplayValue(raw any) string {
	switch value := raw.(type) {
	case map[string]any:
		if display, ok := value["text"]; ok && display != nil {
			return fmt.Sprint(display)
		}
		if display, ok := value["display"]; ok && display != nil {
			return fmt.Sprint(display)
		}
		return ""
	case map[string]string:
		if value["text"] != "" {
			return value["text"]
		}
		return value["display"]
	default:
		return ""
	}
}

func applyConversationDisplay(text string, displays map[string]string) string {
	if len(displays) == 0 || strings.TrimSpace(text) == "" {
		return text
	}

	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	key := fmt.Sprintf("sha256:%x", sum[:])
	if display, ok := displays[key]; ok && strings.TrimSpace(display) != "" {
		return display
	}
	return text
}

// GetID returns the conversation ID for usage.ConversationSummary compatibility
func (cs ConversationSummary) GetID() string {
	return cs.ID
}

// GetCreatedAt returns the creation timestamp of the conversation
func (cs ConversationSummary) GetCreatedAt() time.Time {
	return cs.CreatedAt
}

// GetUpdatedAt returns the last update timestamp of the conversation
func (cs ConversationSummary) GetUpdatedAt() time.Time {
	return cs.UpdatedAt
}

// GetMessageCount returns the number of messages in the conversation
func (cs ConversationSummary) GetMessageCount() int {
	return cs.MessageCount
}

// GetUsage returns the LLM usage statistics for the conversation
func (cs ConversationSummary) GetUsage() llmtypes.Usage {
	return cs.Usage
}

// GetProvider returns the LLM provider name used for the conversation
func (cs ConversationSummary) GetProvider() string {
	return cs.Provider
}
