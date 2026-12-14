package openai

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	conversationmeta "github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/jingkaihe/kodelet/pkg/types/conversations"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"github.com/sashabaranov/go-openai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

// MockConversationStore is a test implementation of the ConversationStore interface
type MockConversationStore struct {
	SavedRecords []conversations.ConversationRecord
	LoadedRecord *conversations.ConversationRecord
	SaveErr      error
}

func (m *MockConversationStore) Save(_ context.Context, record conversations.ConversationRecord) error {
	m.SavedRecords = append(m.SavedRecords, record)
	return m.SaveErr
}

func (m *MockConversationStore) Load(_ context.Context, id string) (conversations.ConversationRecord, error) {
	if m.LoadedRecord != nil {
		return *m.LoadedRecord, nil
	}

	// Find the record with the matching ID
	for _, record := range m.SavedRecords {
		if record.ID == id {
			return record, nil
		}
	}

	return conversations.ConversationRecord{}, conversations.ErrConversationNotFound
}

func (m *MockConversationStore) List(_ context.Context) ([]conversations.ConversationSummary, error) {
	return nil, nil
}

func (m *MockConversationStore) Delete(_ context.Context, _ string) error {
	return nil
}

func (m *MockConversationStore) Query(_ context.Context, _ conversations.QueryOptions) (conversations.QueryResult, error) {
	return conversations.QueryResult{}, nil
}

func (m *MockConversationStore) Close() error {
	return nil
}

func TestLoadConversationRejectsBoundaryRemovedByCleanup(t *testing.T) {
	thread := createTestThread()
	thread.AddUserMessage(t.Context(), "live history")
	original := slices.Clone(thread.messages)
	thread.Store = &MockConversationStore{LoadedRecord: &conversations.ConversationRecord{
		RawMessages:       json.RawMessage(`[{"role":"user","content":""}]`),
		CompactionHistory: &conversations.CompactionHistory{ActiveDisplayStart: 1},
	}}
	thread.LoadConversation = thread.loadConversation

	require.ErrorContains(t, thread.EnablePersistence(t.Context(), true), "after OpenAI Chat Completions cleanup")
	assert.False(t, thread.IsPersisted())
	assert.Equal(t, original, thread.messages)
	assert.Nil(t, thread.CompactionHistory)
}

func testToolCall(id, name, arguments string) openai.ToolCall {
	return openai.ToolCall{
		ID:       id,
		Type:     openai.ToolTypeFunction,
		Function: openai.FunctionCall{Name: name, Arguments: arguments},
	}
}

func TestSaveConversationMessageCleanup(t *testing.T) {
	user := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: "Inspect the files"}
	answer := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: "Done"}
	emptyUser := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser}
	emptyAssistant := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant}
	image := testImageMessage()
	view := testToolCall("call_view", "view_image", `{"path":"test.png"}`)
	read := testToolCall("call_read", "read_file", `{"path":"README.md"}`)
	call := openai.ChatCompletionMessage{
		Role:      openai.ChatMessageRoleAssistant,
		ToolCalls: []openai.ToolCall{view},
	}
	callWithText := call
	callWithText.Content = "I'll inspect the image."
	both := openai.ChatCompletionMessage{
		Role:      openai.ChatMessageRoleAssistant,
		ToolCalls: []openai.ToolCall{view, read},
	}
	viewResult := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: view.ID, Content: "image"}
	readResult := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: read.ID, Content: "file"}

	for _, tt := range []struct {
		name       string
		keep, drop []openai.ChatCompletionMessage
	}{
		{name: "empty history"},
		{
			name: "empty assistant",
			keep: []openai.ChatCompletionMessage{user},
			drop: []openai.ChatCompletionMessage{emptyAssistant},
		},
		{
			name: "multiple empty messages",
			keep: []openai.ChatCompletionMessage{user},
			drop: []openai.ChatCompletionMessage{emptyAssistant, emptyUser},
		},
		{
			name: "orphaned tool call",
			keep: []openai.ChatCompletionMessage{user},
			drop: []openai.ChatCompletionMessage{call},
		},
		{
			name: "orphaned tool call with text",
			keep: []openai.ChatCompletionMessage{user},
			drop: []openai.ChatCompletionMessage{callWithText},
		},
		{
			name: "user image",
			keep: []openai.ChatCompletionMessage{user, image},
		},
		{
			name: "synthetic image following contiguous results",
			keep: []openai.ChatCompletionMessage{user, both, viewResult, readResult},
			drop: []openai.ChatCompletionMessage{image},
		},
		{
			name: "completed tool exchange",
			keep: []openai.ChatCompletionMessage{user, call, viewResult, answer},
		},
		{
			name: "empty messages after orphaned call",
			keep: []openai.ChatCompletionMessage{user, answer},
			drop: []openai.ChatCompletionMessage{call, emptyUser, emptyAssistant},
		},
		{
			name: "completed text exchange",
			keep: []openai.ChatCompletionMessage{user, answer},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			thread := &Thread{messages: slices.Concat(tt.keep, tt.drop)}
			thread.cleanupOrphanedMessages()
			assert.Equal(t, tt.keep, thread.messages)
		})
	}
}

func newPersistedTestThread(id string) (*Thread, *MockConversationStore) {
	thread := &Thread{Thread: base.NewThread(llmtypes.Config{Model: "gpt-4.1"}, id)}
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	return thread, store
}

func imageToolHistory() []openai.ChatCompletionMessage {
	return []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "Inspect this image"},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{
				testToolCall("call_view_image", "view_image", `{"path":"/tmp/test.png"}`),
			},
		},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_view_image", Content: "view image result"},
		testImageMessage(),
	}
}

func TestSaveConversation_CleansCopyWithoutMutatingLiveMessages(t *testing.T) {
	thread, store := newPersistedTestThread("conv-followup-cleanup")
	thread.messages = imageToolHistory()

	require.NoError(t, thread.SaveConversation(t.Context()))
	require.Len(t, store.SavedRecords, 1)
	want := imageToolHistory()
	assert.Equal(t, want, thread.messages, "live requests still need the image follow-up")

	var saved []openai.ChatCompletionMessage
	require.NoError(t, json.Unmarshal(store.SavedRecords[0].RawMessages, &saved))
	assert.Equal(t, want[:3], saved)
}

func TestSavePendingUserMessageRestoresLiveHistory(t *testing.T) {
	for _, tt := range []struct {
		name    string
		saveErr error
	}{
		{name: "success"},
		{name: "save error", saveErr: errors.New("save failed")},
		{name: "cancelled", saveErr: context.Canceled},
	} {
		t.Run(tt.name, func(t *testing.T) {
			thread, store := newPersistedTestThread("checkpoint")
			store.SaveErr = tt.saveErr
			backing := []openai.ChatCompletionMessage{
				{Role: openai.ChatMessageRoleUser, Content: "previous"},
				{Role: openai.ChatMessageRoleAssistant, Content: "outside live history"},
			}
			original := slices.Clone(backing)
			thread.messages = backing[:1]

			err := thread.SavePendingUserMessage(llmtypes.WithUserMessageSource(t.Context(), "voice-source"), "pending", "data:image/png;base64,aGVsbG8=")
			if tt.saveErr != nil {
				require.ErrorIs(t, err, tt.saveErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, original[:1], thread.messages)
			assert.Same(t, &backing[0], &thread.messages[0], "restore the original slice, not its clone")
			assert.Equal(t, original, backing, "checkpoint appends must not overwrite spare backing capacity")
			assert.NotContains(t, thread.GetMetadata(), base.UserMessageSourcesMetadataKey)
			require.Len(t, store.SavedRecords, 1)
			assert.Equal(t, map[string]string{"1": "voice-source"}, store.SavedRecords[0].Metadata[base.UserMessageSourcesMetadataKey])
			var saved []openai.ChatCompletionMessage
			require.NoError(t, json.Unmarshal(store.SavedRecords[0].RawMessages, &saved))
			require.Len(t, saved, 2)
			require.Len(t, saved[1].MultiContent, 2)
			require.NotNil(t, saved[1].MultiContent[0].ImageURL)
			assert.Equal(t, "data:image/png;base64,aGVsbG8=", saved[1].MultiContent[0].ImageURL.URL)
			assert.Equal(t, "pending", saved[1].MultiContent[1].Text)
			assert.Equal(t, "checkpoint", store.SavedRecords[0].ID)
			assert.Equal(t, "previous", conversationmeta.AutomaticConversationName(thread.GetMetadata()), "checkpoint naming retains its existing live metadata update")
		})
	}
}

func TestForkConversationSnapshotsLiveContextWithoutMutatingParent(t *testing.T) {
	thread, store := newPersistedTestThread("parent-conversation")
	thread.Config.OpenAI = &llmtypes.OpenAIConfig{}
	thread.Usage.InputTokens = 10
	thread.Usage.OutputTokens = 5
	thread.Usage.CurrentContextWindow = 123
	thread.Usage.MaxContextWindow = 456
	thread.Usage.ContextBreakdown = &llmtypes.ContextBreakdown{TotalTokens: 123}
	thread.messages = []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "implement context inheritance"},
		{
			Role:    openai.ChatMessageRoleAssistant,
			Content: "I will inspect the implementation.",
			ToolCalls: []openai.ToolCall{
				testToolCall("call-subagent", "subagent", `{"task":"inspect"}`),
			},
		},
	}

	originalMessages, err := json.Marshal(thread.messages)
	require.NoError(t, err)
	originalMetadata, originalUsage := thread.GetMetadata(), thread.GetUsage()
	snapshot, err := thread.SnapshotConversationFork(t.Context())
	require.NoError(t, err)
	assert.Equal(t, thread.ConversationID, snapshot.ID)
	assert.Empty(t, store.SavedRecords, "capturing a child seed must not publish a temporary conversation")
	assert.NotContains(t, string(snapshot.RawMessages), "call-subagent")
	assert.Nil(t, snapshot.Usage.ContextBreakdown, "pending calls removed from the snapshot invalidate the live breakdown")

	forkedID, err := thread.ForkConversation(t.Context())
	require.NoError(t, err)
	require.Len(t, store.SavedRecords, 1)
	fork := store.SavedRecords[0]
	assert.NotEqual(t, thread.ConversationID, forkedID)
	assert.Equal(t, forkedID, fork.ID)
	assert.Len(t, thread.messages, 2)
	liveMessages, err := json.Marshal(thread.messages)
	require.NoError(t, err)
	assert.Equal(t, originalMessages, liveMessages)
	assert.Equal(t, originalMetadata, thread.GetMetadata())
	assert.Equal(t, originalUsage, thread.GetUsage())
	assert.Equal(t, "parent-conversation", thread.ConversationID)
	var savedMessages []openai.ChatCompletionMessage
	require.NoError(t, json.Unmarshal(fork.RawMessages, &savedMessages))
	require.Len(t, savedMessages, 2)
	assert.Equal(t, "implement context inheritance", savedMessages[0].Content)
	assert.Equal(t, "I will inspect the implementation.", savedMessages[1].Content)
	assert.Empty(t, savedMessages[1].ToolCalls)
	assert.Equal(t, llmtypes.OpenAIAPIMode(""), thread.Config.OpenAI.APIMode)
	assert.Zero(t, fork.Usage.InputTokens)
	assert.Zero(t, fork.Usage.OutputTokens)
	assert.Equal(t, 123, fork.Usage.CurrentContextWindow)
	assert.Equal(t, 456, fork.Usage.MaxContextWindow)
	assert.Nil(t, fork.Usage.ContextBreakdown)
	forkMetadata, ok := fork.Metadata[conversations.ConversationForkMetadataKey].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, thread.ConversationID, forkMetadata["source_conversation_id"])
	assert.Equal(t, thread.ConversationID, forkMetadata["root_conversation_id"])
	assert.Equal(t, 1, forkMetadata["depth"])
	assert.Equal(t, string(conversations.ConversationForkModeLiveSnapshot), forkMetadata["mode"])
	assert.NotContains(t, forkMetadata, "initiator")
}

func TestSnapshotConversationForkPreservesUnchangedContextBreakdown(t *testing.T) {
	thread, _ := newPersistedTestThread("parent-conversation")
	thread.messages = []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "hello"},
		{Role: openai.ChatMessageRoleAssistant, Content: "hi"},
	}
	thread.Usage.ContextBreakdown = &llmtypes.ContextBreakdown{InputTextTokens: 10, TotalTokens: 10}

	snapshot, err := thread.SnapshotConversationFork(t.Context())
	require.NoError(t, err)
	require.Equal(t, thread.GetUsage().ContextBreakdown, snapshot.Usage.ContextBreakdown)
	snapshot.Usage.ContextBreakdown.TotalTokens = 999
	assert.Equal(t, 10, thread.Usage.ContextBreakdown.TotalTokens)
}

func TestCompactionHistoryAndResultsSurviveSaveLoadAndFork(t *testing.T) {
	thread := createTestThread()
	thread.messages = []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "original question"},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{
				testToolCall("historic-tool", "bash", `{"command":"pwd"}`),
			},
		},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "historic-tool", Content: "/workspace"},
		{Role: openai.ChatMessageRoleAssistant, Content: "original answer"},
	}
	thread.ToolResults["historic-tool"] = tooltypes.StructuredToolResult{
		ToolName: "bash",
		Success:  true,
		Metadata: tooltypes.BashMetadata{Command: "pwd", Output: "/workspace"},
		Attachments: []tooltypes.ToolAttachment{{
			Type:       "image",
			ArtifactID: "historic-image",
		}},
	}
	original, err := json.Marshal(thread.messages)
	require.NoError(t, err)
	require.NoError(t, thread.SwapContext(t.Context(), "replacement summary"))
	thread.messages = append(thread.messages,
		openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: "continued question"},
		openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: "continued answer"},
	)
	active, err := json.Marshal(thread.messages)
	require.NoError(t, err)
	store := &MockConversationStore{}
	thread.Store, thread.Persisted = store, true
	require.NoError(t, thread.SaveConversation(t.Context()))
	require.Len(t, store.SavedRecords, 1)
	saved := store.SavedRecords[0]
	assert.JSONEq(t, string(active), string(saved.RawMessages), "persist only active inference messages, not the archive")
	assert.NotContains(t, string(saved.RawMessages), "historic-tool")
	require.NotNil(t, saved.CompactionHistory)
	require.Len(t, saved.CompactionHistory.Segments, 1)
	assert.JSONEq(t, string(original), string(saved.CompactionHistory.Segments[0].RawMessages))
	assert.Equal(t, thread.GetStructuredToolResults(), saved.ToolResults)
	require.Len(t, saved.ToolResults["historic-tool"].Attachments, 1)
	assert.Equal(t, "historic-image", saved.ToolResults["historic-tool"].Attachments[0].ArtifactID)

	resumed := createTestThread()
	resumed.Store, resumed.Persisted = store, true
	require.NoError(t, resumed.loadConversation(t.Context()))
	loadedActive, err := json.Marshal(resumed.messages)
	require.NoError(t, err)
	assert.JSONEq(t, string(active), string(loadedActive))
	assert.Equal(t, saved.CompactionHistory, resumed.GetCompactionHistory())
	assert.Equal(t, saved.ToolResults, resumed.GetStructuredToolResults())
	assert.NotSame(t, saved.CompactionHistory, resumed.CompactionHistory)

	forkID, err := resumed.ForkConversation(t.Context())
	require.NoError(t, err)
	require.Len(t, store.SavedRecords, 2)
	fork := store.SavedRecords[1]
	assert.Equal(t, forkID, fork.ID)
	assert.NotEqual(t, saved.ID, forkID)
	assert.JSONEq(t, string(active), string(fork.RawMessages))
	assert.Equal(t, saved.CompactionHistory, fork.CompactionHistory)
	assert.Equal(t, saved.ToolResults, fork.ToolResults)
	assert.NotSame(t, saved.CompactionHistory, fork.CompactionHistory)
	assert.NotSame(t, resumed.CompactionHistory, fork.CompactionHistory)

	// A resumed second compaction excludes the first summary and cannot mutate
	// the persisted source or fork's archived segments.
	require.NoError(t, resumed.SwapContext(t.Context(), "second summary"))
	history := resumed.GetCompactionHistory()
	require.Len(t, history.Segments, 2)
	tail, err := saved.CompactionHistory.VisibleMessages(active)
	require.NoError(t, err)
	assert.JSONEq(t, string(tail), string(history.Segments[1].RawMessages))
	assert.Len(t, saved.CompactionHistory.Segments, 1)
	assert.Len(t, fork.CompactionHistory.Segments, 1)
	resumed.CompactionHistory.Segments[0].RawMessages[0] = ' '
	assert.JSONEq(t, string(original), string(saved.CompactionHistory.Segments[0].RawMessages))
	assert.JSONEq(t, string(original), string(fork.CompactionHistory.Segments[0].RawMessages))
}

func TestCleanedOpenAIMessagesForForkDropsAssistantWithoutReplayableContent(t *testing.T) {
	user := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: "inspect this"}
	for name, assistant := range map[string]openai.ChatCompletionMessage{
		"reasoning only": {ReasoningContent: "I should delegate this."},
		"refusal only":   {Refusal: "I cannot complete that directly."},
	} {
		t.Run(name, func(t *testing.T) {
			assistant.Role = openai.ChatMessageRoleAssistant
			assistant.ToolCalls = []openai.ToolCall{
				testToolCall("call-subagent", "subagent", `{"task":"inspect"}`),
			}
			cleaned := cleanedOpenAIMessagesForFork([]openai.ChatCompletionMessage{user, assistant})
			assert.Equal(t, []openai.ChatCompletionMessage{user}, cleaned)
		})
	}
}

func TestSaveConversationMetadataIncludesPlatformAndAPIMode(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")

	thread, err := NewOpenAIThread(llmtypes.Config{
		Model: "accounts/fireworks/models/kimi-k2p5",
		OpenAI: &llmtypes.OpenAIConfig{
			Platform:    "fireworks",
			ServiceTier: llmtypes.OpenAIServiceTierPriority,
		},
	})
	require.NoError(t, err)

	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	thread.ConversationID = "conv-metadata"
	thread.SetState(tools.NewBasicState(context.Background()))
	thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hello"}}

	require.NoError(t, thread.SaveConversation(t.Context()))
	require.Len(t, store.SavedRecords, 1)

	metadata := store.SavedRecords[0].Metadata
	assert.Equal(t, "fireworks", metadata["platform"])
	assert.Equal(t, "chat_completions", metadata["api_mode"])
	assert.Equal(t, "priority", metadata["service_tier"])
	assert.Equal(t, "accounts/fireworks/models/kimi-k2p5", metadata["model"])
	snapshot, ok, err := conversationmeta.ConfigSnapshotFromMetadata(metadata)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "openai", snapshot.Provider)
	assert.Equal(t, "accounts/fireworks/models/kimi-k2p5", snapshot.Model)
	require.NotNil(t, snapshot.OpenAI)
	assert.Equal(t, "fireworks", snapshot.OpenAI.Platform)
	assert.Equal(t, llmtypes.OpenAIServiceTierPriority, snapshot.OpenAI.ServiceTier)
}

func TestSaveConversationPreservesProviderNeutralMetadata(t *testing.T) {
	thread, store := newPersistedTestThread("conv-metadata")
	thread.Config.OpenAI = &llmtypes.OpenAIConfig{Platform: "openai"}
	metadata := conversationmeta.AddSlashCommandDisplay(nil, "expanded recipe prompt", "/init focus", "init")
	for key, value := range metadata {
		thread.SetMetadataValue(key, value)
	}
	thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "expanded recipe prompt"}}

	require.NoError(t, thread.SaveConversation(t.Context()))
	require.Len(t, store.SavedRecords, 1)

	saved := store.SavedRecords[0]
	assert.Contains(t, saved.Metadata, conversationmeta.MessageDisplayMetadataKey)
	assert.Equal(t, "chat_completions", saved.Metadata["api_mode"])
	assert.Equal(t, "/init focus", saved.Summary)
}

func TestSaveConversationKeepsInitialNameAndPreservesExplicitRenames(t *testing.T) {
	thread, store := newPersistedTestThread("conv-name")
	thread.Config.OpenAI = &llmtypes.OpenAIConfig{Platform: "openai"}
	thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "first user request"}}

	require.NoError(t, thread.SaveConversation(context.Background()))
	require.Len(t, store.SavedRecords, 1)
	assert.Equal(t, "first user request", store.SavedRecords[0].Summary)
	assert.Equal(t, "first user request", conversationmeta.AutomaticConversationName(store.SavedRecords[0].Metadata))

	thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "compacted history"}}
	require.NoError(t, thread.SaveConversation(context.Background()))
	require.Len(t, store.SavedRecords, 2)
	assert.Equal(t, "first user request", store.SavedRecords[1].Summary)

	externallyRenamed := store.SavedRecords[1]
	externallyRenamed.Metadata = conversationmeta.SetConversationName(externallyRenamed.Metadata, "external rename")
	externallyRenamed.Summary = "external rename"
	store.LoadedRecord = &externallyRenamed

	require.NoError(t, thread.SaveConversation(context.Background()))
	require.Len(t, store.SavedRecords, 3)
	assert.Equal(t, "external rename", store.SavedRecords[2].Summary)
	assert.Equal(t, "external rename", conversationmeta.ExplicitConversationName(thread.GetMetadata()))

	name, err := conversationmeta.RenameThread(context.Background(), thread, "active rename")
	require.NoError(t, err)
	assert.Equal(t, "active rename", name)
	require.Len(t, store.SavedRecords, 4)
	assert.Equal(t, "active rename", store.SavedRecords[3].Summary)

	externallyRenamedAgain := store.SavedRecords[3]
	externallyRenamedAgain.Metadata = conversationmeta.SetConversationName(externallyRenamedAgain.Metadata, "newer external rename")
	externallyRenamedAgain.Summary = "newer external rename"
	store.LoadedRecord = &externallyRenamedAgain
	require.NoError(t, thread.SaveConversation(context.Background()))
	require.Len(t, store.SavedRecords, 5)
	assert.Equal(t, "newer external rename", store.SavedRecords[4].Summary)
}

func TestLoadConversationCleansTrailingMessages(t *testing.T) {
	history := imageToolHistory()
	for _, tt := range []struct {
		name         string
		stored, want []openai.ChatCompletionMessage
	}{
		{"orphaned tool call", history[:2], history[:1]},
		{"synthetic image follow-up", history, history[:3]},
	} {
		t.Run(tt.name, func(t *testing.T) {
			thread, store := newPersistedTestThread("conv-test")
			raw, err := json.Marshal(tt.stored)
			require.NoError(t, err)
			store.LoadedRecord = &conversations.ConversationRecord{
				ID:          thread.ConversationID,
				Provider:    "openai",
				RawMessages: raw,
			}

			thread.ConversationMu.Lock()
			defer thread.ConversationMu.Unlock()
			require.NoError(t, thread.loadConversation(t.Context()))
			assert.Equal(t, tt.want, thread.messages)
		})
	}
}

func TestStreamMessagesTextAndReasoning(t *testing.T) {
	raw := json.RawMessage(`[
		{"role":"system", "content":"Internal instructions"},
		{"role":"user", "content":"Hello"},
		{"role":"assistant", "content":"Hi there!"},
		{"role":"user", "content":"Think step by step."},
		{"role":"assistant", "reasoning_content":"\nfirst reason", "content":"Final answer"}
	]`)
	messages, err := StreamMessages(raw, nil)
	require.NoError(t, err)
	assert.Equal(t, []StreamableMessage{
		{Kind: "text", Role: "user", Content: "Hello"},
		{Kind: "text", Role: "assistant", Content: "Hi there!"},
		{Kind: "text", Role: "user", Content: "Think step by step."},
		{Kind: "thinking", Role: "assistant", Content: "first reason"},
		{Kind: "text", Role: "assistant", Content: "Final answer"},
	}, messages)
}

func TestStreamMessagesToolExchange(t *testing.T) {
	const output = "file1.txt\nfile2.txt\n"
	raw, err := json.Marshal([]openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "List the files"},
		{
			Role:    openai.ChatMessageRoleAssistant,
			Content: "I'll inspect the directory.",
			ToolCalls: []openai.ToolCall{
				testToolCall("call-123", "bash", `{"command": "ls -la", "timeout": 10}`),
			},
		},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call-123", Content: output},
	})
	require.NoError(t, err)
	results := map[string]tooltypes.StructuredToolResult{
		"call-123": {
			ToolName: "bash",
			Success:  true,
			Metadata: tooltypes.BashMetadata{Command: "ls -la", Output: output},
		},
	}

	messages, err := StreamMessages(raw, results)
	require.NoError(t, err)
	require.Len(t, messages, 4)
	assert.Equal(t, []StreamableMessage{
		{Kind: "text", Role: "user", Content: "List the files"},
		{Kind: "text", Role: "assistant", Content: "I'll inspect the directory."},
	}, messages[:2])
	call, result := messages[2], messages[3]
	assert.Equal(t, "tool-use", call.Kind)
	assert.Equal(t, "assistant", call.Role)
	assert.Equal(t, "bash", call.ToolName)
	assert.Equal(t, "call-123", call.ToolCallID)
	assert.JSONEq(t, `{"command":"ls -la","timeout":10}`, call.Input)

	assert.Equal(t, "tool-result", result.Kind)
	assert.Equal(t, "assistant", result.Role)
	assert.Equal(t, call.ToolName, result.ToolName)
	assert.Equal(t, call.ToolCallID, result.ToolCallID)
	assert.Equal(t, output, result.ToolOutput)
	assert.Contains(t, result.Content, "file1.txt")
	assert.True(t, json.Valid([]byte(result.Content)), "structured results should be JSON")
}

func TestStreamMessages_ImageOnlyMultiContentMessage(t *testing.T) {
	raw, err := json.Marshal([]openai.ChatCompletionMessage{testImageMessage()})
	require.NoError(t, err)
	messages, err := StreamMessages(raw, nil)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, "text", messages[0].Kind)
	assert.Equal(t, "user", messages[0].Role)
	assert.Empty(t, messages[0].Content)
	assert.JSONEq(t, `{
		"role": "user",
		"content": [{"type":"input_image", "image_url":"data:image/png;base64,aGVsbG8="}]
	}`, string(messages[0].RawItem))
}

func TestStreamMessagesInvalidJSON(t *testing.T) {
	_, err := StreamMessages(json.RawMessage(`{"invalid": json}`), nil)
	require.ErrorContains(t, err, "error unmarshaling messages")
}

func TestSaveConversationTracksChangedToolResults(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")
	thread, err := NewOpenAIThread(llmtypes.Config{Model: "gpt-4.1"})
	require.NoError(t, err)
	store := &MockConversationStore{LoadedRecord: &conversations.ConversationRecord{
		ID: "conv-test", Provider: "openai", RawMessages: json.RawMessage(`[]`),
		ToolResults: map[string]tooltypes.StructuredToolResult{"stored": {ToolName: "bash"}},
	}}
	thread.Store = store
	thread.Persisted = true
	thread.ConversationID = "conv-test"
	thread.SetState(tools.NewBasicState(context.Background()))
	thread.ConversationMu.Lock()
	require.NoError(t, thread.loadConversation(t.Context()))
	thread.ConversationMu.Unlock()
	thread.SetStructuredToolResult("new", tooltypes.StructuredToolResult{ToolName: "bash"})

	store.SaveErr = errors.New("disk full")
	require.Error(t, thread.SaveConversation(t.Context()))
	store.SaveErr = nil
	require.NoError(t, thread.SaveConversation(t.Context()))
	require.NoError(t, thread.SaveConversation(t.Context()))

	require.Len(t, store.SavedRecords, 3)
	changed := map[string]struct{}{"new": {}}
	assert.Equal(t, changed, store.SavedRecords[0].ChangedToolResults)
	assert.Equal(t, changed, store.SavedRecords[1].ChangedToolResults, "a failed save keeps changes pending")
	assert.Equal(t, map[string]struct{}{}, store.SavedRecords[2].ChangedToolResults)
	assert.Len(t, store.SavedRecords[2].ToolResults, 2)
}
