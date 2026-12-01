package conversations

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockConversationStore implements ConversationStore for testing
type mockConversationStore struct {
	conversations    map[string]*conversations.ConversationRecord
	summaries        []conversations.ConversationSummary
	saveFunc         func(ctx context.Context, record conversations.ConversationRecord) error
	queryFunc        func(ctx context.Context, options conversations.QueryOptions) (conversations.QueryResult, error)
	loadFunc         func(ctx context.Context, id string) (*conversations.ConversationRecord, error)
	deleteFunc       func(ctx context.Context, id string) error
	listFunc         func(ctx context.Context) ([]conversations.ConversationSummary, error)
	affinityFunc     func(ctx context.Context, id string) (string, string, bool, error)
	bindAffinityFunc func(ctx context.Context, id, runnerID, environmentProfile string) error
	closeFunc        func() error
}

type atomicMockConversationStore struct {
	*mockConversationStore
	sourceConversationID string
}

type metadataOnlyConversationStore struct {
	*mockConversationStore
}

func (m metadataOnlyConversationStore) LoadMetadata(_ context.Context, id string) (map[string]any, error) {
	if id == "parent" {
		return map[string]any{}, nil
	}
	return nil, conversations.ErrConversationNotFound
}

func TestValidateParentUsesMetadataOnlyStore(t *testing.T) {
	store := metadataOnlyConversationStore{newMockConversationStore()}
	store.loadFunc = func(context.Context, string) (*conversations.ConversationRecord, error) {
		assert.Fail(t, "hierarchy validation must not load message or tool history")
		return nil, errors.New("unexpected full history load")
	}
	service := NewConversationService(store)
	require.NoError(t, ValidateParentConversation(t.Context(), service, "child", "parent"))
}

func (m *atomicMockConversationStore) SaveConversationFork(ctx context.Context, sourceConversationID string, forked conversations.ConversationRecord) error {
	m.sourceConversationID = sourceConversationID
	return m.Save(ctx, forked)
}

func TestValidateParentConversation(t *testing.T) {
	store := newMockConversationStore()
	store.loadFunc = func(_ context.Context, id string) (*conversations.ConversationRecord, error) {
		if record, ok := store.conversations[id]; ok {
			return record, nil
		}
		return nil, conversations.ErrConversationNotFound
	}
	parent := conversations.NewConversationRecord("parent")
	child := conversations.NewConversationRecord("child")
	child.Metadata[conversations.ParentConversationIDMetadataKey] = parent.ID
	require.NoError(t, store.Save(t.Context(), parent))
	require.NoError(t, store.Save(t.Context(), child))
	service := NewConversationService(store)
	for _, test := range []struct {
		name, child, parent, wantError string
	}{
		{name: "fresh child", child: "new", parent: "parent"},
		{name: "omitted on resume", child: "child"},
		{name: "idempotent retry", child: "child", parent: "parent"},
		{name: "self", child: "parent", parent: "parent", wantError: "own parent"},
		{name: "missing", child: "new", parent: "missing", wantError: "unavailable"},
		{name: "reassignment", child: "child", parent: "other", wantError: "cannot be assigned or changed"},
		{name: "existing root", child: "parent", parent: "other", wantError: "cannot be assigned or changed"},
		{name: "invalid path", child: "new", parent: "../parent", wantError: "invalid"},
		{name: "whitespace", child: "new", parent: " parent ", wantError: "invalid"},
		{name: "newline", child: "new", parent: "parent\nnext", wantError: "invalid"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateParentConversation(t.Context(), service, test.child, test.parent)
			if test.wantError != "" {
				require.ErrorContains(t, err, test.wantError)
			} else {
				require.NoError(t, err)
			}
		})
	}
	delete(store.conversations, "parent")
	require.NoError(t, ValidateParentConversation(t.Context(), service, "child", "parent"))
	detail, err := service.GetConversation(t.Context(), "child")
	require.NoError(t, err)
	assert.Equal(t, "parent", detail.ParentConversationID)
}

func newMockConversationStore() *mockConversationStore {
	return &mockConversationStore{
		conversations: make(map[string]*conversations.ConversationRecord),
		summaries:     []conversations.ConversationSummary{},
	}
}

func (m *mockConversationStore) Save(ctx context.Context, record conversations.ConversationRecord) error {
	if m.saveFunc != nil {
		return m.saveFunc(ctx, record)
	}
	m.conversations[record.ID] = &record
	return nil
}

func (m *mockConversationStore) Load(ctx context.Context, id string) (conversations.ConversationRecord, error) {
	if m.loadFunc != nil {
		rec, err := m.loadFunc(ctx, id)
		if err != nil {
			return conversations.ConversationRecord{}, err
		}
		if rec == nil {
			return conversations.ConversationRecord{}, errors.New("conversation not found")
		}
		return *rec, nil
	}
	record, exists := m.conversations[id]
	if !exists {
		return conversations.ConversationRecord{}, errors.New("conversation not found")
	}
	return *record, nil
}

func (m *mockConversationStore) List(ctx context.Context) ([]conversations.ConversationSummary, error) {
	if m.listFunc != nil {
		return m.listFunc(ctx)
	}
	return m.summaries, nil
}

func (m *mockConversationStore) Query(ctx context.Context, options conversations.QueryOptions) (conversations.QueryResult, error) {
	if m.queryFunc != nil {
		return m.queryFunc(ctx, options)
	}
	return conversations.QueryResult{
		ConversationSummaries: m.summaries,
		Total:                 len(m.summaries),
		QueryOptions:          options,
	}, nil
}

func (m *mockConversationStore) Delete(ctx context.Context, id string) error {
	if m.deleteFunc != nil {
		return m.deleteFunc(ctx, id)
	}
	delete(m.conversations, id)
	return nil
}

func (m *mockConversationStore) ConversationRunnerAffinity(ctx context.Context, id string) (string, string, bool, error) {
	if m.affinityFunc != nil {
		return m.affinityFunc(ctx, id)
	}
	return "", "", false, nil
}

func (m *mockConversationStore) BindConversationRunnerAffinity(ctx context.Context, id, runnerID, environmentProfile string) error {
	if m.bindAffinityFunc != nil {
		return m.bindAffinityFunc(ctx, id, runnerID, environmentProfile)
	}
	return nil
}

func (m *mockConversationStore) Close() error {
	if m.closeFunc != nil {
		return m.closeFunc()
	}
	return nil
}

func TestConversationService_ListConversations(t *testing.T) {
	tests := []struct {
		name           string
		request        *ListConversationsRequest
		storeSummaries []conversations.ConversationSummary
		storeError     error
		expectedError  bool
		expectedCount  int
	}{
		{
			name:    "successful list with defaults",
			request: &ListConversationsRequest{},
			storeSummaries: []conversations.ConversationSummary{
				{ID: "1", CreatedAt: time.Now(), UpdatedAt: time.Now()},
				{ID: "2", CreatedAt: time.Now(), UpdatedAt: time.Now()},
			},
			expectedCount: 2,
		},
		{
			name: "list with search term",
			request: &ListConversationsRequest{
				SearchTerm: "test",
				Limit:      10,
			},
			storeSummaries: []conversations.ConversationSummary{
				{ID: "1", Summary: "test conversation"},
			},
			expectedCount: 1,
		},
		{
			name:           "empty list",
			request:        &ListConversationsRequest{},
			storeSummaries: []conversations.ConversationSummary{},
			expectedCount:  0,
		},
		{
			name:          "store error",
			request:       &ListConversationsRequest{},
			storeError:    assert.AnError,
			expectedError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockStore := newMockConversationStore()
			mockStore.summaries = tt.storeSummaries
			if tt.storeError != nil {
				mockStore.queryFunc = func(_ context.Context, _ conversations.QueryOptions) (conversations.QueryResult, error) {
					return conversations.QueryResult{}, tt.storeError
				}
			}

			service := NewConversationService(mockStore)
			ctx := context.Background()

			response, err := service.ListConversations(ctx, tt.request)

			if tt.expectedError {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.NotNil(t, response)
			assert.Equal(t, tt.expectedCount, len(response.Conversations))
			assert.Equal(t, tt.expectedCount, response.Total)
		})
	}
}

func TestConversationService_ListConversationsPassesFilters(t *testing.T) {
	mockStore := newMockConversationStore()
	var received conversations.QueryOptions
	mockStore.queryFunc = func(_ context.Context, options conversations.QueryOptions) (conversations.QueryResult, error) {
		received = options
		return conversations.QueryResult{
			CWDs:         []string{"/workspace/kodelet", "/workspace/other"},
			QueryOptions: options,
		}, nil
	}
	service := NewConversationService(mockStore)

	response, err := service.ListConversations(t.Context(), &ListConversationsRequest{
		SearchTerm:    "needle",
		SearchMatches: 3,
		CWD:           "/workspace/kodelet",
		RunnerID:      "runner-1",
		Provider:      "anthropic",
		Limit:         1,
		SortBy:        "relevance",
	})
	require.NoError(t, err)
	assert.Equal(t, "needle", received.SearchTerm)
	assert.Equal(t, 3, received.SearchMatches)
	assert.Equal(t, "relevance", received.SortBy)
	assert.Equal(t, "/workspace/kodelet", received.CWD)
	assert.Equal(t, "runner-1", received.RunnerID)
	assert.Equal(t, "anthropic", received.Provider)
	assert.Equal(t, 1, received.Limit)
	assert.Equal(t, []string{"/workspace/kodelet", "/workspace/other"}, response.CWDs)
}

type fakeSearchIndex struct {
	pending int
	err     error
	calls   int
}

func (f *fakeSearchIndex) Refresh(context.Context) (int, error) {
	f.calls++
	return f.pending, f.err
}

func TestConversationService_ListConversationsRefreshesSearchIndex(t *testing.T) {
	mockStore := newMockConversationStore()
	refreshedBeforeQuery := false
	index := &fakeSearchIndex{pending: 7}
	mockStore.queryFunc = func(_ context.Context, options conversations.QueryOptions) (conversations.QueryResult, error) {
		refreshedBeforeQuery = index.calls > 0
		return conversations.QueryResult{QueryOptions: options}, nil
	}
	service := NewConversationService(mockStore)
	service.SetSearchIndex(index)

	response, err := service.ListConversations(t.Context(), &ListConversationsRequest{})
	require.NoError(t, err)
	assert.Zero(t, index.calls, "plain listings do not touch the index")
	assert.Zero(t, response.SearchPending)

	response, err = service.ListConversations(t.Context(), &ListConversationsRequest{SearchTerm: " needle "})
	require.NoError(t, err)
	assert.Equal(t, 1, index.calls)
	assert.True(t, refreshedBeforeQuery)
	assert.Equal(t, 7, response.SearchPending)

	index.err = assert.AnError
	index.pending = 2
	response, err = service.ListConversations(t.Context(), &ListConversationsRequest{SearchTerm: "needle"})
	require.NoError(t, err)
	assert.Equal(t, 2, response.SearchPending)
}

func TestConversationService_ListConversationsHasMoreUsesTotal(t *testing.T) {
	tests := []struct {
		name     string
		total    int
		offset   int
		expected bool
	}{
		{name: "another page remains", total: 3, expected: true},
		{name: "full final page", total: 2, expected: false},
		{name: "offset final page", total: 4, offset: 2, expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockStore := newMockConversationStore()
			mockStore.queryFunc = func(_ context.Context, options conversations.QueryOptions) (conversations.QueryResult, error) {
				return conversations.QueryResult{
					ConversationSummaries: []conversations.ConversationSummary{{ID: "1"}, {ID: "2"}},
					Total:                 tt.total,
					QueryOptions:          options,
				}, nil
			}

			response, err := NewConversationService(mockStore).ListConversations(t.Context(), &ListConversationsRequest{
				Limit:  2,
				Offset: tt.offset,
			})
			require.NoError(t, err)
			assert.Equal(t, tt.expected, response.HasMore)
		})
	}
}

func TestConversationService_GetConversation(t *testing.T) {
	now := time.Now()
	testRecord := &conversations.ConversationRecord{
		ID:          "test-id",
		CreatedAt:   now,
		UpdatedAt:   now,
		Provider:    "anthropic",
		Summary:     "Test conversation",
		Usage:       llm.Usage{InputTokens: 50, OutputTokens: 50},
		RawMessages: []byte(`[{"role":"user","content":"hello"}]`),
		Metadata:    map[string]any{"source": "test"},
		ToolResults: map[string]tools.StructuredToolResult{
			"tool1": {ToolName: "test-tool"},
		},
	}

	tests := []struct {
		name          string
		id            string
		storeRecord   *conversations.ConversationRecord
		storeError    error
		expectedError bool
	}{
		{
			name:        "successful get",
			id:          "test-id",
			storeRecord: testRecord,
		},
		{
			name:          "conversation not found",
			id:            "missing-id",
			storeError:    errors.New("conversation not found"),
			expectedError: true,
		},
		{
			name:          "store error",
			id:            "test-id",
			storeError:    assert.AnError,
			expectedError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockStore := newMockConversationStore()
			if tt.storeRecord != nil {
				mockStore.conversations[tt.storeRecord.ID] = tt.storeRecord
			}
			if tt.storeError != nil {
				mockStore.loadFunc = func(_ context.Context, _ string) (*conversations.ConversationRecord, error) {
					return nil, tt.storeError
				}
			}

			service := NewConversationService(mockStore)
			ctx := context.Background()

			response, err := service.GetConversation(ctx, tt.id)

			if tt.expectedError {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.NotNil(t, response)
			assert.Equal(t, testRecord.ID, response.ID)
			assert.Equal(t, testRecord.Summary, response.Summary)
			assert.Equal(t, testRecord.Metadata, response.Metadata)
			assert.Equal(t, 1, response.MessageCount)
		})
	}
}

func TestConversationService_GetToolResult(t *testing.T) {
	now := time.Date(2026, 5, 23, 12, 0, 0, 0, time.UTC)
	record := &conversations.ConversationRecord{
		ID:        "conv-1",
		CreatedAt: now,
		UpdatedAt: now,
		Provider:  "anthropic",
		ToolResults: map[string]tools.StructuredToolResult{
			"tool-call-1": {
				ToolName:  "bash",
				Success:   true,
				Timestamp: now,
			},
		},
	}

	t.Run("returns existing tool result", func(t *testing.T) {
		mockStore := newMockConversationStore()
		mockStore.conversations[record.ID] = record
		service := NewConversationService(mockStore)

		response, err := service.GetToolResult(context.Background(), "conv-1", "tool-call-1")

		require.NoError(t, err)
		require.NotNil(t, response)
		assert.Equal(t, "tool-call-1", response.ToolCallID)
		assert.Equal(t, "bash", response.Result.ToolName)
		assert.True(t, response.Result.Success)
	})

	t.Run("reports missing tool result", func(t *testing.T) {
		mockStore := newMockConversationStore()
		mockStore.conversations[record.ID] = record
		service := NewConversationService(mockStore)

		response, err := service.GetToolResult(context.Background(), "conv-1", "missing")

		assert.Nil(t, response)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "tool result not found")
	})

	t.Run("wraps load errors", func(t *testing.T) {
		mockStore := newMockConversationStore()
		mockStore.loadFunc = func(_ context.Context, _ string) (*conversations.ConversationRecord, error) {
			return nil, assert.AnError
		}
		service := NewConversationService(mockStore)

		response, err := service.GetToolResult(context.Background(), "conv-1", "tool-call-1")

		assert.Nil(t, response)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to load conversation")
	})

	t.Run("loads one result when the store supports it", func(t *testing.T) {
		mockStore := newMockConversationStore()
		mockStore.loadFunc = func(_ context.Context, _ string) (*conversations.ConversationRecord, error) {
			return nil, errors.New("the whole conversation must not be loaded")
		}
		service := NewConversationService(toolResultLookupStore{mockStore, record.ToolResults})

		response, err := service.GetToolResult(context.Background(), "conv-1", "tool-call-1")
		require.NoError(t, err)
		assert.Equal(t, "bash", response.Result.ToolName)
		_, err = service.GetToolResult(context.Background(), "conv-1", "missing")
		assert.ErrorContains(t, err, "tool result not found")
	})
}

type toolResultLookupStore struct {
	*mockConversationStore
	results map[string]tools.StructuredToolResult
}

func (s toolResultLookupStore) LoadToolResult(_ context.Context, _, toolCallID string) (tools.StructuredToolResult, bool, error) {
	result, found := s.results[toolCallID]
	return result, found, nil
}

func TestConversationService_DeleteConversation(t *testing.T) {
	tests := []struct {
		name          string
		id            string
		storeError    error
		expectedError bool
	}{
		{
			name: "successful delete",
			id:   "test-id",
		},
		{
			name:          "delete error",
			id:            "test-id",
			storeError:    assert.AnError,
			expectedError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockStore := newMockConversationStore()
			if tt.storeError != nil {
				mockStore.deleteFunc = func(_ context.Context, _ string) error {
					return tt.storeError
				}
			}

			service := NewConversationService(mockStore)
			ctx := context.Background()

			err := service.DeleteConversation(ctx, tt.id)

			if tt.expectedError {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)
		})
	}
}

func TestConversationService_RenameConversation(t *testing.T) {
	ctx := context.Background()
	mockStore := newMockConversationStore()
	mockStore.conversations["conversation-1"] = &conversations.ConversationRecord{
		ID:       "conversation-1",
		Summary:  "old name",
		Metadata: map[string]any{ConversationAutoNameMetadataKey: "automatic name", "preserve": true},
	}
	service := NewConversationService(mockStore)

	err := service.RenameConversation(ctx, "conversation-1", "  Authentication\n cleanup  ")
	require.NoError(t, err)

	record, err := mockStore.Load(ctx, "conversation-1")
	require.NoError(t, err)
	assert.Equal(t, "Authentication cleanup", record.Summary)
	assert.Equal(t, "Authentication cleanup", ExplicitConversationName(record.Metadata))
	assert.Equal(t, "automatic name", AutomaticConversationName(record.Metadata))
	assert.Equal(t, true, record.Metadata["preserve"])
}

func TestConversationService_RenameConversationRejectsBlankName(t *testing.T) {
	service := NewConversationService(newMockConversationStore())

	err := service.RenameConversation(context.Background(), "conversation-1", " \n ")

	require.ErrorContains(t, err, "must not be empty")
}

func TestConversationService_ForkConversation(t *testing.T) {
	now := time.Now().UTC()
	metadata, err := AddConfigSnapshot(map[string]any{
		"profile":                         "work",
		conversations.RunnerIDMetadataKey: "runner-1",
		conversations.RunnerEnvironmentProfileMetadataKey:       "gpu",
		conversations.CodexResponsesWindowGenerationMetadataKey: float64(3),
	}, llm.Config{
		Profile:         "work",
		Provider:        "anthropic",
		Model:           "claude-test",
		ReasoningEffort: "max",
	})
	require.NoError(t, err)
	sourceRecord := conversations.ConversationRecord{
		ID:          "source-id",
		CWD:         "/tmp/test-project",
		CreatedAt:   now.Add(-time.Hour),
		UpdatedAt:   now.Add(-time.Minute),
		Provider:    "anthropic",
		Summary:     "Source conversation",
		RawMessages: []byte(`[{"role":"user","content":"hello"}]`),
		Usage: llm.Usage{
			InputTokens:          123,
			OutputTokens:         456,
			InputCost:            1.23,
			OutputCost:           4.56,
			CurrentContextWindow: 64000,
			MaxContextWindow:     200000,
		},
		Metadata: metadata,
		ToolResults: map[string]tools.StructuredToolResult{
			"tool-1": {ToolName: "bash"},
		},
	}

	t.Run("successful fork", func(t *testing.T) {
		mockStore := newMockConversationStore()
		mockStore.conversations[sourceRecord.ID] = &sourceRecord
		mockStore.affinityFunc = func(_ context.Context, id string) (string, string, bool, error) {
			assert.Equal(t, sourceRecord.ID, id)
			return "runner-1", "gpu", true, nil
		}
		var boundConversationID string
		mockStore.bindAffinityFunc = func(_ context.Context, id, runnerID, environmentProfile string) error {
			boundConversationID = id
			assert.Equal(t, "runner-1", runnerID)
			assert.Equal(t, "gpu", environmentProfile)
			return nil
		}

		service := NewConversationService(mockStore)
		response, err := service.ForkConversation(context.Background(), sourceRecord.ID)

		require.NoError(t, err)
		require.NotNil(t, response)
		assert.NotEqual(t, sourceRecord.ID, response.ID)
		assert.Equal(t, sourceRecord.CWD, response.CWD)
		assert.Equal(t, sourceRecord.Provider, response.Provider)
		assert.Equal(t, sourceRecord.Summary, response.Summary)
		assert.Equal(t, 1, response.MessageCount)

		forkedRecord, exists := mockStore.conversations[response.ID]
		require.True(t, exists)
		assert.Equal(t, sourceRecord.RawMessages, forkedRecord.RawMessages)
		assert.Equal(t, sourceRecord.CWD, forkedRecord.CWD)
		assert.Equal(t, sourceRecord.Provider, forkedRecord.Provider)
		assert.Equal(t, sourceRecord.Summary, forkedRecord.Summary)
		assert.Zero(t, forkedRecord.Usage.InputTokens)
		assert.Zero(t, forkedRecord.Usage.OutputTokens)
		assert.Zero(t, forkedRecord.Usage.InputCost)
		assert.Zero(t, forkedRecord.Usage.OutputCost)
		assert.Equal(t, sourceRecord.Usage.CurrentContextWindow, forkedRecord.Usage.CurrentContextWindow)
		assert.Equal(t, sourceRecord.Usage.MaxContextWindow, forkedRecord.Usage.MaxContextWindow)
		assert.NotContains(t, forkedRecord.Metadata, conversations.CodexResponsesWindowGenerationMetadataKey)
		assert.NotContains(t, forkedRecord.Metadata, conversations.RunnerIDMetadataKey)
		assert.NotContains(t, forkedRecord.Metadata, conversations.RunnerEnvironmentProfileMetadataKey)
		assert.Equal(t, sourceRecord.Metadata["profile"], forkedRecord.Metadata["profile"])
		forkMetadata, ok := forkedRecord.Metadata[conversations.ConversationForkMetadataKey].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, sourceRecord.ID, forkMetadata["source_conversation_id"])
		assert.Equal(t, sourceRecord.ID, forkMetadata["root_conversation_id"])
		assert.Equal(t, 1, forkMetadata["depth"])
		assert.Equal(t, string(conversations.ConversationForkModeStoredCopy), forkMetadata["mode"])
		assert.NotContains(t, forkMetadata, "initiator")
		snapshot, ok, err := ConfigSnapshotFromMetadata(forkedRecord.Metadata)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "max", snapshot.ReasoningEffort)
		assert.Equal(t, sourceRecord.ToolResults, forkedRecord.ToolResults)
		assert.Equal(t, response.ID, boundConversationID)
	})

	t.Run("named fork", func(t *testing.T) {
		mockStore := &atomicMockConversationStore{mockConversationStore: newMockConversationStore()}
		mockStore.conversations[sourceRecord.ID] = &sourceRecord
		service := NewConversationService(mockStore)
		ctx := ContextWithConversationForkName(context.Background(), "  Investigate\n fork naming  ")

		response, err := service.ForkConversation(ctx, sourceRecord.ID)

		require.NoError(t, err)
		require.NotNil(t, response)
		assert.Equal(t, "Investigate fork naming", response.Summary)
		forkedRecord, exists := mockStore.conversations[response.ID]
		require.True(t, exists)
		assert.Equal(t, "Investigate fork naming", forkedRecord.Summary)
		assert.Equal(t, "Investigate fork naming", ExplicitConversationName(forkedRecord.Metadata))
		assert.Equal(t, sourceRecord.ID, mockStore.sourceConversationID)
		assert.Equal(t, "Source conversation", sourceRecord.Summary)
	})

	t.Run("load error", func(t *testing.T) {
		mockStore := newMockConversationStore()
		mockStore.loadFunc = func(_ context.Context, _ string) (*conversations.ConversationRecord, error) {
			return nil, assert.AnError
		}

		service := NewConversationService(mockStore)
		response, err := service.ForkConversation(context.Background(), sourceRecord.ID)

		assert.Nil(t, response)
		assert.Error(t, err)
	})

	t.Run("save error", func(t *testing.T) {
		mockStore := newMockConversationStore()
		mockStore.conversations[sourceRecord.ID] = &sourceRecord
		mockStore.saveFunc = func(_ context.Context, _ conversations.ConversationRecord) error {
			return assert.AnError
		}

		service := NewConversationService(mockStore)
		response, err := service.ForkConversation(context.Background(), sourceRecord.ID)

		assert.Nil(t, response)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to save forked conversation")
	})

	t.Run("runner affinity bind error cleans up the fork", func(t *testing.T) {
		mockStore := newMockConversationStore()
		mockStore.conversations[sourceRecord.ID] = &sourceRecord
		mockStore.affinityFunc = func(_ context.Context, _ string) (string, string, bool, error) {
			return "runner-1", "gpu", true, nil
		}
		mockStore.bindAffinityFunc = func(_ context.Context, _, _, _ string) error {
			return assert.AnError
		}

		service := NewConversationService(mockStore)
		response, err := service.ForkConversation(context.Background(), sourceRecord.ID)

		assert.Nil(t, response)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to preserve forked conversation runner affinity")
		assert.Len(t, mockStore.conversations, 1)
		assert.Contains(t, mockStore.conversations, sourceRecord.ID)
	})
}

func TestConversationService_Close(t *testing.T) {
	t.Run("successful close", func(t *testing.T) {
		mockStore := newMockConversationStore()
		closeCalled := false
		mockStore.closeFunc = func() error {
			closeCalled = true
			return nil
		}

		service := NewConversationService(mockStore)
		err := service.Close()

		assert.NoError(t, err)
		assert.True(t, closeCalled)
	})

	t.Run("close with error", func(t *testing.T) {
		mockStore := newMockConversationStore()
		mockStore.closeFunc = func() error {
			return assert.AnError
		}

		service := NewConversationService(mockStore)
		err := service.Close()

		assert.Error(t, err)
	})
}
