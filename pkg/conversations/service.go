// Package conversations provides conversation management functionality for kodelet.
// It offers high-level services for storing, retrieving, querying, and managing
// conversation records with support for filtering, pagination, and statistics.
package conversations

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/jingkaihe/kodelet/pkg/usage"
)

// toUsageSummaries converts conversations.ConversationSummary slice to usage.ConversationSummary interface slice
func toUsageSummaries(summaries []conversations.ConversationSummary) []usage.ConversationSummary {
	result := make([]usage.ConversationSummary, len(summaries))
	for i, s := range summaries {
		result[i] = s
	}
	return result
}

// ConversationServiceInterface defines the interface for conversation operations
type ConversationServiceInterface interface {
	ListConversations(ctx context.Context, req *ListConversationsRequest) (*ListConversationsResponse, error)
	GetConversation(ctx context.Context, id string) (*GetConversationResponse, error)
	GetToolResult(ctx context.Context, conversationID, toolCallID string) (*GetToolResultResponse, error)
	ForkConversation(ctx context.Context, id string) (*GetConversationResponse, error)
	DeleteConversation(ctx context.Context, id string) error
	Close() error
}

type SearchIndex interface {
	// Refresh indexes recently changed conversations within a short budget and
	// returns how many conversations still await indexing.
	Refresh(ctx context.Context) (int, error)
}

// ConversationService provides high-level conversation operations
type ConversationService struct {
	store       ConversationStore
	searchIndex SearchIndex
}

// NewConversationService creates a new conversation service
func NewConversationService(store ConversationStore) *ConversationService {
	return &ConversationService{
		store: store,
	}
}

// SetSearchIndex refreshes the given index before each conversation search.
func (s *ConversationService) SetSearchIndex(index SearchIndex) {
	s.searchIndex = index
}

// ListConversationsRequest represents a request to list conversations
type ListConversationsRequest struct {
	StartDate     *time.Time `json:"startDate,omitempty"`
	EndDate       *time.Time `json:"endDate,omitempty"`
	SearchTerm    string     `json:"searchTerm,omitempty"`
	SearchMatches int        `json:"searchMatches,omitempty"`
	Provider      string     `json:"provider,omitempty"`
	CWD           string     `json:"cwd,omitempty"`
	RunnerID      string     `json:"runnerId,omitempty"`
	ProjectID     string     `json:"projectId,omitempty"`
	Limit         int        `json:"limit,omitempty"`
	Offset        int        `json:"offset,omitempty"`
	SortBy        string     `json:"sortBy,omitempty"`
	SortOrder     string     `json:"sortOrder,omitempty"`
}

// ListConversationsResponse represents the response from listing conversations
type ListConversationsResponse struct {
	Conversations []conversations.ConversationSummary `json:"conversations"`
	Total         int                                 `json:"total"`
	CWDs          []string                            `json:"cwds,omitempty"`
	Limit         int                                 `json:"limit"`
	Offset        int                                 `json:"offset"`
	HasMore       bool                                `json:"hasMore"`
	Stats         *ConversationStatistics             `json:"stats,omitempty"`
	// SearchPending counts conversations not yet indexed for search; results
	// may be incomplete while it is nonzero.
	SearchPending int `json:"searchPending,omitempty"`
}

// GetConversationResponse represents the response from getting a conversation
type GetConversationResponse struct {
	ID                   string                                `json:"id"`
	ParentConversationID string                                `json:"parentConversationId,omitempty"`
	CWD                  string                                `json:"cwd,omitempty"`
	CreatedAt            time.Time                             `json:"createdAt"`
	UpdatedAt            time.Time                             `json:"updatedAt"`
	Provider             string                                `json:"provider"`
	Summary              string                                `json:"summary,omitempty"`
	Usage                llmtypes.Usage                        `json:"usage"`
	RawMessages          json.RawMessage                       `json:"rawMessages"`
	CompactionHistory    *conversations.CompactionHistory      `json:"compactionHistory,omitempty"`
	Metadata             map[string]any                        `json:"metadata,omitempty"`
	ToolResults          map[string]tools.StructuredToolResult `json:"toolResults,omitempty"`
	MessageCount         int                                   `json:"messageCount"`
}

// GetToolResultResponse represents the response from getting a tool result
type GetToolResultResponse struct {
	ToolCallID string                     `json:"toolCallId"`
	Result     tools.StructuredToolResult `json:"result"`
}

// ListConversations retrieves conversations with filtering and pagination
func (s *ConversationService) ListConversations(ctx context.Context, req *ListConversationsRequest) (*ListConversationsResponse, error) {
	logger.G(ctx).WithField("request", req).Debug("Listing conversations")

	// Set defaults
	if req.SortBy == "" {
		req.SortBy = "updated"
	}
	if req.SortOrder == "" {
		req.SortOrder = "desc"
	}

	// Convert request to query options
	options := conversations.QueryOptions{
		StartDate:     req.StartDate,
		EndDate:       req.EndDate,
		SearchTerm:    req.SearchTerm,
		SearchMatches: req.SearchMatches,
		Provider:      req.Provider,
		CWD:           req.CWD,
		RunnerID:      req.RunnerID,
		ProjectID:     req.ProjectID,
		Limit:         req.Limit,
		Offset:        req.Offset,
		SortBy:        req.SortBy,
		SortOrder:     req.SortOrder,
	}

	searchPending := 0
	if strings.TrimSpace(req.SearchTerm) != "" && s.searchIndex != nil {
		pending, err := s.searchIndex.Refresh(ctx)
		if err != nil {
			logger.G(ctx).WithError(err).Warn("failed to refresh the conversation search index; results may be stale")
		}
		searchPending = pending
	}

	// Query conversations with pagination
	result, err := s.store.Query(ctx, options)
	if err != nil {
		return nil, errors.Wrap(err, "failed to query conversations")
	}

	summaries := result.ConversationSummaries
	total := result.Total

	// Calculate pagination info from the unpaginated total. A full final page
	// does not imply that another page exists.
	hasMore := req.Limit > 0 && req.Offset+len(summaries) < total

	// Calculate statistics for the returned conversations
	var stats *ConversationStatistics
	if len(summaries) > 0 {
		// Calculate usage statistics directly from summaries
		usageStats := usage.CalculateConversationUsageStats(toUsageSummaries(summaries))

		// Convert to ConversationStatistics
		stats = &ConversationStatistics{
			TotalConversations: usageStats.TotalConversations,
			TotalMessages:      usageStats.TotalMessages,
			TotalTokens:        usageStats.TotalTokens,
			TotalCost:          usageStats.TotalCost,
			InputTokens:        usageStats.InputTokens,
			OutputTokens:       usageStats.OutputTokens,
			CacheReadTokens:    usageStats.CacheReadTokens,
			CacheWriteTokens:   usageStats.CacheWriteTokens,
			InputCost:          usageStats.InputCost,
			OutputCost:         usageStats.OutputCost,
			CacheReadCost:      usageStats.CacheReadCost,
			CacheWriteCost:     usageStats.CacheWriteCost,
		}
	} else {
		summaries = []conversations.ConversationSummary{}
	}

	response := &ListConversationsResponse{
		Conversations: summaries,
		Total:         total,
		CWDs:          result.CWDs,
		Limit:         req.Limit,
		Offset:        req.Offset,
		HasMore:       hasMore,
		Stats:         stats,
		SearchPending: searchPending,
	}

	logger.G(ctx).WithField("count", len(summaries)).Debug("Listed conversations")
	return response, nil
}

// ResolveConversationSession verifies a creation retry against full metadata,
// never the redacted list projection. Omission inherits the saved restrictions.
func ResolveConversationSession(ctx context.Context, service ConversationServiceInterface, id string, requested *conversations.Session) (*conversations.Session, error) {
	if err := requested.Validate(); err != nil {
		return nil, err
	}
	if service == nil {
		return nil, errors.New("conversation service is unavailable")
	}
	metadata, err := getConversationMetadata(ctx, service, id)
	if errors.Is(err, conversations.ErrConversationNotFound) {
		return requested, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to load conversation session")
	}
	return requested.Resume(metadata)
}

// ValidateParentConversation validates creation-time hierarchy or an idempotent retry.
// Omitted parents leave existing metadata untouched; existing conversations cannot be reparented.
func ValidateParentConversation(ctx context.Context, service ConversationServiceInterface, conversationID, parentID string) error {
	if parentID == "" {
		return nil
	}
	if parentID != strings.TrimSpace(parentID) || parentID == "." || parentID == ".." || len(parentID) > 128 || strings.ContainsAny(parentID, "/\\") || strings.IndexFunc(parentID, func(r rune) bool { return r <= ' ' || r == 127 }) >= 0 {
		return errors.New("invalid parentConversationId")
	}
	if parentID == conversationID {
		return errors.New("conversation cannot be its own parent")
	}
	if conversationID != "" {
		existing, err := getConversationMetadata(ctx, service, conversationID)
		if err == nil {
			if conversations.ParentConversationIDFromMetadata(existing) != parentID {
				return errors.New("parentConversationId cannot be assigned or changed on an existing conversation")
			}
			// A retry or continuation retains its parent even after that parent is deleted.
			return nil
		}
		if !errors.Is(err, conversations.ErrConversationNotFound) {
			return errors.Wrap(err, "failed to validate child conversation")
		}
	}
	if _, err := getConversationMetadata(ctx, service, parentID); err != nil {
		return errors.Wrap(err, "parent conversation is unavailable")
	}
	return nil
}

func getConversationMetadata(ctx context.Context, service ConversationServiceInterface, id string) (map[string]any, error) {
	if reader, ok := service.(interface {
		GetConversationMetadata(context.Context, string) (map[string]any, error)
	}); ok {
		return reader.GetConversationMetadata(ctx, id)
	}
	record, err := service.GetConversation(ctx, id)
	if err != nil {
		return nil, err
	}
	return record.Metadata, nil
}

// GetConversationSummary returns a conversation's summary, avoiding message
// history when the store supports it.
func (s *ConversationService) GetConversationSummary(ctx context.Context, id string) (conversations.ConversationSummary, error) {
	if store, ok := s.store.(ConversationSummaryStore); ok {
		return store.LoadSummary(ctx, id)
	}
	record, err := s.store.Load(ctx, id)
	if err != nil {
		return conversations.ConversationSummary{}, err
	}
	return record.ToSummary(), nil
}

// GetConversationMetadata avoids loading message history when supported by the store.
func (s *ConversationService) GetConversationMetadata(ctx context.Context, id string) (map[string]any, error) {
	if store, ok := s.store.(ConversationMetadataStore); ok {
		return store.LoadMetadata(ctx, id)
	}
	record, err := s.store.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	return record.Metadata, nil
}

// GetConversation retrieves a specific conversation with all its data
func (s *ConversationService) GetConversation(ctx context.Context, id string) (*GetConversationResponse, error) {
	logger.G(ctx).WithField("id", id).Debug("Getting conversation")

	// Load the conversation record
	record, err := s.store.Load(ctx, id)
	if err != nil {
		return nil, errors.Wrap(err, "failed to load conversation")
	}

	// Calculate message count by parsing the raw messages
	messageCount := 0
	if len(record.RawMessages) > 0 {
		var messages []any
		if err := json.Unmarshal(record.RawMessages, &messages); err == nil {
			messageCount = len(messages)
		}
	}
	if history := record.CompactionHistory; history != nil {
		visible, err := history.VisibleMessages(record.RawMessages)
		if err != nil {
			return nil, err
		}
		var messages []json.RawMessage
		if err := json.Unmarshal(visible, &messages); err != nil {
			return nil, err
		}
		messageCount = len(messages)
		for _, segment := range history.Segments {
			if err := json.Unmarshal(segment.RawMessages, &messages); err != nil {
				return nil, errors.Wrap(err, "failed to decode archived messages")
			}
			messageCount += len(messages)
		}
	}

	response := &GetConversationResponse{
		ID:                   record.ID,
		ParentConversationID: conversations.ParentConversationIDFromMetadata(record.Metadata),
		CWD:                  record.CWD,
		CreatedAt:            record.CreatedAt,
		UpdatedAt:            record.UpdatedAt,
		Provider:             record.Provider,
		Summary:              record.Summary,
		Usage:                record.Usage,
		RawMessages:          record.RawMessages,
		CompactionHistory:    record.CompactionHistory,
		Metadata:             record.Metadata,
		ToolResults:          record.ToolResults,
		MessageCount:         messageCount,
	}

	logger.G(ctx).WithField("id", id).WithField("messageCount", messageCount).Debug("Retrieved conversation")
	return response, nil
}

// GetToolResult retrieves a specific tool result from a conversation
func (s *ConversationService) GetToolResult(ctx context.Context, conversationID, toolCallID string) (*GetToolResultResponse, error) {
	logger.G(ctx).WithField("conversationID", conversationID).WithField("toolCallID", toolCallID).Debug("Getting tool result")

	var result tools.StructuredToolResult
	var exists bool
	if store, ok := s.store.(ToolResultStore); ok {
		var err error
		result, exists, err = store.LoadToolResult(ctx, conversationID, toolCallID)
		if err != nil {
			return nil, errors.Wrap(err, "failed to load tool result")
		}
	} else {
		record, err := s.store.Load(ctx, conversationID)
		if err != nil {
			return nil, errors.Wrap(err, "failed to load conversation")
		}
		result, exists = record.ToolResults[toolCallID]
	}
	if !exists {
		return nil, errors.Errorf("tool result not found: %s", toolCallID)
	}

	response := &GetToolResultResponse{
		ToolCallID: toolCallID,
		Result:     result,
	}

	logger.G(ctx).WithField("toolName", result.ToolName).Debug("Retrieved tool result")
	return response, nil
}

// ForkConversation duplicates a conversation into a new conversation record while
// resetting token and cost usage counters and preserving context window data.
func (s *ConversationService) ForkConversation(ctx context.Context, id string) (*GetConversationResponse, error) {
	logger.G(ctx).WithField("id", id).Debug("Forking conversation")

	sourceRecord, err := s.store.Load(ctx, id)
	if err != nil {
		return nil, errors.Wrap(err, "failed to load conversation")
	}

	forkedRecord, err := PersistConversationFork(ctx, s.store, sourceRecord, conversations.ConversationForkOptions{
		Mode: conversations.ConversationForkModeStoredCopy,
	})
	if err != nil {
		return nil, err
	}

	logger.G(ctx).WithFields(map[string]any{
		"sourceID": id,
		"forkedID": forkedRecord.ID,
	}).Info("Forked conversation")

	return s.GetConversation(ctx, forkedRecord.ID)
}

// DeleteConversation deletes a conversation
func (s *ConversationService) DeleteConversation(ctx context.Context, id string) error {
	logger.G(ctx).WithField("id", id).Debug("Deleting conversation")

	err := s.store.Delete(ctx, id)
	if err != nil {
		return errors.Wrap(err, "failed to delete conversation")
	}

	logger.G(ctx).WithField("id", id).Info("Deleted conversation")
	return nil
}

// RenameConversation sets an explicit user-facing name for a persisted conversation.
func (s *ConversationService) RenameConversation(ctx context.Context, id, name string) error {
	name = NormalizeConversationName(name)
	if name == "" {
		return errors.New("conversation name must not be empty")
	}

	record, err := s.store.Load(ctx, id)
	if err != nil {
		return errors.Wrap(err, "failed to load conversation")
	}
	record.Metadata = SetConversationName(record.Metadata, name)
	record.Summary = name
	if err := s.store.Save(ctx, record); err != nil {
		return errors.Wrap(err, "failed to save renamed conversation")
	}

	logger.G(ctx).WithField("id", id).WithField("name", name).Info("Renamed conversation")
	return nil
}

// ConversationStatistics represents conversation statistics
type ConversationStatistics struct {
	TotalConversations int     `json:"totalConversations"`
	TotalMessages      int     `json:"totalMessages"`
	TotalTokens        int     `json:"totalTokens"`
	TotalCost          float64 `json:"totalCost"`
	InputTokens        int     `json:"inputTokens"`
	OutputTokens       int     `json:"outputTokens"`
	CacheReadTokens    int     `json:"cacheReadTokens"`
	CacheWriteTokens   int     `json:"cacheWriteTokens"`
	InputCost          float64 `json:"inputCost"`
	OutputCost         float64 `json:"outputCost"`
	CacheReadCost      float64 `json:"cacheReadCost"`
	CacheWriteCost     float64 `json:"cacheWriteCost"`
}

// Close closes the underlying store
func (s *ConversationService) Close() error {
	return s.store.Close()
}
