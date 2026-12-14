package anthropic

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	conversations "github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/tools"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

// MockConversationStore is a test implementation of the ConversationStore interface
type MockConversationStore struct {
	SavedRecords []convtypes.ConversationRecord
	LoadedRecord *convtypes.ConversationRecord
	SaveErr      error
}

func (m *MockConversationStore) Save(_ context.Context, record convtypes.ConversationRecord) error {
	m.SavedRecords = append(m.SavedRecords, record)
	return m.SaveErr
}

func (m *MockConversationStore) Load(_ context.Context, id string) (convtypes.ConversationRecord, error) {
	if m.LoadedRecord != nil {
		return *m.LoadedRecord, nil
	}

	// Find the record with the matching ID
	for _, record := range m.SavedRecords {
		if record.ID == id {
			return record, nil
		}
	}

	return convtypes.ConversationRecord{}, convtypes.ErrConversationNotFound
}

func (m *MockConversationStore) List(_ context.Context) ([]convtypes.ConversationSummary, error) {
	return nil, nil
}

func (m *MockConversationStore) Delete(_ context.Context, _ string) error {
	return nil
}

func (m *MockConversationStore) Query(_ context.Context, _ convtypes.QueryOptions) (convtypes.QueryResult, error) {
	return convtypes.QueryResult{}, nil
}

func (m *MockConversationStore) Close() error {
	return nil
}

func TestLoadConversationRejectsBoundaryRemovedByCleanup(t *testing.T) {
	thread := createTestThread()
	thread.AddUserMessage(t.Context(), "live history")
	original := slices.Clone(thread.messages)
	thread.Store = &MockConversationStore{LoadedRecord: &convtypes.ConversationRecord{
		RawMessages:       json.RawMessage(`[{"role":"user","content":[{"type":"text","text":""}]}]`),
		CompactionHistory: &convtypes.CompactionHistory{ActiveDisplayStart: 1},
	}}
	thread.LoadConversation = thread.loadConversation

	require.ErrorContains(t, thread.EnablePersistence(t.Context(), true), "after Anthropic cleanup")
	assert.False(t, thread.IsPersisted())
	assert.Equal(t, original, thread.messages)
	assert.Nil(t, thread.CompactionHistory)
}

func TestDeserializeMessages(t *testing.T) {
	messages, err := DeserializeMessages([]byte(`[]`))
	require.NoError(t, err)
	assert.Empty(t, messages)

	const raw = `[
		{"role":"user","content":[
			{"type":"text","text":"ls -la","cache_control":{"type":"ephemeral"}}
		]},
		{"role":"assistant","content":[
			{"type":"text","text":"Listing files.","citations":[]},
			{"type":"tool_use","id":"call-1","name":"bash",
			 "input":{"command":"ls -la","description":"List files","timeout":10}}
		]},
		{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"call-1","is_error":false,
			 "content":[{"type":"text","text":"/root/foo/bar"}]}
		]},
		{"role":"assistant","content":[]}
	]`
	messages, err = DeserializeMessages([]byte(raw))
	require.NoError(t, err)
	require.Len(t, messages, 4)

	assert.Equal(t, anthropic.MessageParamRoleUser, messages[0].Role)
	require.Len(t, messages[0].Content, 1)
	prompt := messages[0].Content[0].OfText
	require.NotNil(t, prompt)
	assert.Equal(t, "text", string(prompt.Type))
	assert.Equal(t, "ls -la", prompt.Text)
	assert.Equal(t, "ephemeral", string(prompt.CacheControl.Type))

	assert.Equal(t, anthropic.MessageParamRoleAssistant, messages[1].Role)
	require.Len(t, messages[1].Content, 2)
	require.NotNil(t, messages[1].Content[0].OfText)
	assert.Equal(t, "Listing files.", messages[1].Content[0].OfText.Text)
	call := messages[1].Content[1].OfToolUse
	require.NotNil(t, call)
	assert.Equal(t, "call-1", call.ID)
	assert.Equal(t, "bash", call.Name)
	assert.Equal(t, map[string]any{
		"command":     "ls -la",
		"description": "List files",
		"timeout":     float64(10),
	}, call.Input)

	assert.Equal(t, anthropic.MessageParamRoleUser, messages[2].Role)
	require.Len(t, messages[2].Content, 1)
	result := messages[2].Content[0].OfToolResult
	require.NotNil(t, result)
	assert.Equal(t, call.ID, result.ToolUseID)
	assert.False(t, result.IsError.Value)
	require.Len(t, result.Content, 1)
	require.NotNil(t, result.Content[0].OfText)
	assert.Equal(t, "/root/foo/bar", result.Content[0].OfText.Text)

	assert.Equal(t, anthropic.MessageParamRoleAssistant, messages[3].Role)
	assert.Empty(t, messages[3].Content, "deserialization must not clean the history")
}

func TestSaveConversationMessageCleanup(t *testing.T) {
	hello := anthropic.NewUserMessage(anthropic.NewTextBlock("Hello"))
	text := anthropic.NewTextBlock("Hi there!")
	answer := anthropic.NewAssistantMessage(text)
	thinking := anthropic.NewThinkingBlock("", "A greeting")
	emptyText := anthropic.NewTextBlock("")
	emptyThinking := anthropic.NewThinkingBlock("", "")
	blankThinking := anthropic.NewThinkingBlock("", " \n\t")
	tool := anthropic.NewToolUseBlock("call-1", map[string]any{"command": "pwd"}, "bash")
	call := anthropic.NewAssistantMessage(tool)
	result := anthropic.NewUserMessage(anthropic.NewToolResultBlock("call-1", "/tmp", false))
	empty := anthropic.NewAssistantMessage()

	for _, tt := range []struct {
		name     string
		messages []anthropic.MessageParam
		want     []anthropic.MessageParam
	}{
		{
			name:     "empty history",
			messages: []anthropic.MessageParam{},
			want:     []anthropic.MessageParam{},
		},
		{
			name:     "drop trailing empty messages of either role",
			messages: []anthropic.MessageParam{hello, empty, anthropic.NewUserMessage()},
			want:     []anthropic.MessageParam{hello},
		},
		{
			name:     "stop at the last valid message",
			messages: []anthropic.MessageParam{hello, empty, answer},
			want:     []anthropic.MessageParam{hello, empty, answer},
		},
		{
			name:     "drop orphaned call exposed by empty messages",
			messages: []anthropic.MessageParam{hello, answer, call, empty},
			want:     []anthropic.MessageParam{hello, answer},
		},
		{
			name:     "drop whole assistant message with an orphaned call",
			messages: []anthropic.MessageParam{hello, anthropic.NewAssistantMessage(text, tool)},
			want:     []anthropic.MessageParam{hello},
		},
		{
			name:     "keep completed tool exchange",
			messages: []anthropic.MessageParam{hello, call, result},
			want:     []anthropic.MessageParam{hello, call, result},
		},
		{
			name:     "drop message with only blank thinking",
			messages: []anthropic.MessageParam{hello, anthropic.NewAssistantMessage(blankThinking)},
			want:     []anthropic.MessageParam{hello},
		},
		{
			name:     "strip empty text but keep thinking",
			messages: []anthropic.MessageParam{hello, anthropic.NewAssistantMessage(emptyText, thinking)},
			want:     []anthropic.MessageParam{hello, anthropic.NewAssistantMessage(thinking)},
		},
		{
			name:     "strip empty thinking but keep text",
			messages: []anthropic.MessageParam{hello, anthropic.NewAssistantMessage(text, emptyThinking)},
			want:     []anthropic.MessageParam{hello, answer},
		},
		{
			name:     "preserve valid blocks in order",
			messages: []anthropic.MessageParam{hello, anthropic.NewAssistantMessage(text, thinking)},
			want:     []anthropic.MessageParam{hello, anthropic.NewAssistantMessage(text, thinking)},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			thread := createTestThread()
			thread.messages = tt.messages
			thread.cleanupOrphanedMessages()
			assert.Equal(t, tt.want, thread.messages)
		})
	}
}

func newPersistedTestThread(t *testing.T) (*Thread, *MockConversationStore) {
	t.Helper()
	thread, err := NewAnthropicThread(llmtypes.Config{Model: anthropic.ModelClaudeSonnet4_6})
	require.NoError(t, err)
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	return thread, store
}

func TestSaveConversationPreservesProviderNeutralMetadata(t *testing.T) {
	thread, store := newPersistedTestThread(t)
	thread.SetState(tools.NewBasicState(t.Context()))
	metadata := conversations.AddSlashCommandDisplay(nil, "expanded recipe prompt", "/init focus", "init")
	for key, value := range metadata {
		thread.SetMetadataValue(key, value)
	}
	thread.messages = []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("expanded recipe prompt"))}

	require.NoError(t, thread.SaveConversation(t.Context()))
	require.Len(t, store.SavedRecords, 1)
	saved := store.SavedRecords[0]
	assert.Equal(t, "/init focus", saved.Summary)
	assert.Contains(t, saved.Metadata, conversations.MessageDisplayMetadataKey)
	assert.Equal(t, anthropic.ModelClaudeSonnet4_6, saved.Metadata["model"])
	snapshot, ok, err := conversations.ConfigSnapshotFromMetadata(saved.Metadata)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "anthropic", snapshot.Provider)
	assert.Equal(t, anthropic.ModelClaudeSonnet4_6, snapshot.Model)
	assert.Equal(t, "medium", snapshot.ReasoningEffort)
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
			thread := &Thread{Thread: base.NewThread(llmtypes.Config{Model: anthropic.ModelClaudeSonnet4_6}, "checkpoint")}
			store := &MockConversationStore{SaveErr: tt.saveErr}
			thread.Store, thread.Persisted = store, true
			backing := []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("previous")),
				anthropic.NewAssistantMessage(anthropic.NewTextBlock("outside live history")),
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
			saved, err := DeserializeMessages(store.SavedRecords[0].RawMessages)
			require.NoError(t, err)
			require.Len(t, saved, 2)
			require.Len(t, saved[1].Content, 2)
			require.NotNil(t, saved[1].Content[0].OfImage)
			require.NotNil(t, saved[1].Content[1].OfText)
			assert.Equal(t, "pending", saved[1].Content[1].OfText.Text)
			assert.Equal(t, "checkpoint", store.SavedRecords[0].ID)
			assert.Equal(t, "previous", conversations.AutomaticConversationName(thread.GetMetadata()), "checkpoint naming retains its existing live metadata update")
		})
	}
}

func TestForkConversationSnapshotsLiveContextWithoutMutatingParent(t *testing.T) {
	thread, store := newPersistedTestThread(t)
	thread.ConversationID = "parent-conversation"
	thread.Usage.InputTokens = 10
	thread.Usage.OutputTokens = 5
	thread.Usage.CurrentContextWindow = 123
	thread.Usage.MaxContextWindow = 456
	thread.Usage.ContextBreakdown = &llmtypes.ContextBreakdown{TotalTokens: 123}
	thread.messages = []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("implement context inheritance")),
		anthropic.NewAssistantMessage(
			anthropic.NewThinkingBlock("thinking-signature", "I should delegate this investigation."),
			anthropic.NewTextBlock("I will inspect the implementation."),
			anthropic.NewToolUseBlock("call-subagent", map[string]any{"task": "inspect"}, "subagent"),
		),
	}

	originalMessages, err := json.Marshal(thread.messages)
	require.NoError(t, err)
	originalMetadata, originalUsage := thread.GetMetadata(), thread.GetUsage()
	forkContext := convtypes.ContextWithConversationForkInitiator(context.Background(), convtypes.ConversationForkInitiator{
		Type:        convtypes.ConversationForkInitiatorTypeExtensionTool,
		ExtensionID: "subagent",
		ToolName:    "subagent",
	})
	snapshot, err := thread.SnapshotConversationFork(forkContext)
	require.NoError(t, err)
	assert.Equal(t, thread.ConversationID, snapshot.ID)
	assert.Empty(t, store.SavedRecords, "capturing a child seed must not publish a temporary conversation")
	assert.NotContains(t, string(snapshot.RawMessages), "call-subagent")
	assert.Contains(t, string(snapshot.RawMessages), "thinking-signature")
	assert.Nil(t, snapshot.Usage.ContextBreakdown, "pending calls removed from the snapshot invalidate the live breakdown")
	forkedID, err := thread.ForkConversation(forkContext)

	require.NoError(t, err)
	require.Len(t, store.SavedRecords, 1)
	assert.NotEqual(t, thread.ConversationID, forkedID)
	assert.Equal(t, forkedID, store.SavedRecords[0].ID)
	assert.Len(t, thread.messages, 2)
	liveMessages, err := json.Marshal(thread.messages)
	require.NoError(t, err)
	assert.Equal(t, originalMessages, liveMessages)
	assert.Equal(t, originalMetadata, thread.GetMetadata())
	assert.Equal(t, originalUsage, thread.GetUsage())
	assert.Equal(t, "parent-conversation", thread.ConversationID)
	var savedMessages []anthropic.MessageParam
	require.NoError(t, json.Unmarshal(store.SavedRecords[0].RawMessages, &savedMessages))
	require.Len(t, savedMessages, 2)
	assert.Equal(t, anthropic.MessageParamRoleUser, savedMessages[0].Role)
	require.Len(t, savedMessages[1].Content, 2)
	require.NotNil(t, savedMessages[1].Content[0].OfThinking)
	assert.Equal(t, "I should delegate this investigation.", savedMessages[1].Content[0].OfThinking.Thinking)
	require.NotNil(t, savedMessages[1].Content[1].OfText)
	assert.Equal(t, "I will inspect the implementation.", savedMessages[1].Content[1].OfText.Text)
	for _, contentBlock := range savedMessages[1].Content {
		assert.Nil(t, contentBlock.OfToolUse)
	}
	assert.Zero(t, store.SavedRecords[0].Usage.InputTokens)
	assert.Zero(t, store.SavedRecords[0].Usage.OutputTokens)
	assert.Equal(t, 123, store.SavedRecords[0].Usage.CurrentContextWindow)
	assert.Equal(t, 456, store.SavedRecords[0].Usage.MaxContextWindow)
	assert.Nil(t, store.SavedRecords[0].Usage.ContextBreakdown)
	forkMetadata, ok := store.SavedRecords[0].Metadata[convtypes.ConversationForkMetadataKey].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, convtypes.ConversationForkMetadataVersion, forkMetadata["version"])
	assert.Equal(t, thread.ConversationID, forkMetadata["source_conversation_id"])
	assert.Equal(t, thread.ConversationID, forkMetadata["root_conversation_id"])
	assert.Equal(t, 1, forkMetadata["depth"])
	assert.Equal(t, string(convtypes.ConversationForkModeLiveSnapshot), forkMetadata["mode"])
	assert.Equal(t, map[string]any{
		"type":         convtypes.ConversationForkInitiatorTypeExtensionTool,
		"extension_id": "subagent",
		"tool_name":    "subagent",
	}, forkMetadata["initiator"])
}

func TestSnapshotConversationForkPreservesUnchangedContextBreakdown(t *testing.T) {
	thread, _ := newPersistedTestThread(t)
	thread.ConversationID = "parent-conversation"
	thread.messages = []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("hello")),
		anthropic.NewAssistantMessage(anthropic.NewTextBlock("hi")),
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
	thread.messages = []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("original question")),
		anthropic.NewAssistantMessage(anthropic.NewToolUseBlock("historic-tool", map[string]any{"command": "pwd"}, "bash")),
		anthropic.NewUserMessage(anthropic.NewToolResultBlock("historic-tool", "/workspace", false)),
		anthropic.NewAssistantMessage(anthropic.NewTextBlock("original answer")),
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
	thread.AddUserMessage(t.Context(), "continued question")
	thread.messages = append(thread.messages, anthropic.NewAssistantMessage(anthropic.NewTextBlock("continued answer")))
	thread.RecordContextThinking("continued-response", 10)
	thread.SetContextBreakdown(base.EstimateContextBreakdown(nil, nil, thread.messages, "off"))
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
	assert.Equal(t, map[string]int{"continued-response": 10}, resumed.GetUsage().ContextThinkingByResponse)
	resumed.RecordContextThinking("resumed-response", 7)
	resumed.SetContextBreakdown(base.EstimateContextBreakdown(nil, nil, resumed.messages, "off"))
	require.NotNil(t, resumed.GetUsage().ContextBreakdown.ThinkingTokens)
	assert.Equal(t, 17, *resumed.GetUsage().ContextBreakdown.ThinkingTokens)
	assert.Equal(t, map[string]int{"continued-response": 10}, saved.Usage.ContextThinkingByResponse, "resume must not mutate saved usage")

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
	assert.Empty(t, resumed.GetUsage().ContextThinkingByResponse)
	assert.Nil(t, resumed.GetUsage().ContextBreakdown)
	assert.Equal(t, map[string]int{"continued-response": 10}, saved.Usage.ContextThinkingByResponse,
		"context replacement must not clear the saved source's thinking")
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

func TestSaveConversationKeepsInitialNameAndPreservesExplicitRenames(t *testing.T) {
	thread, store := newPersistedTestThread(t)
	thread.messages = []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("first user request"))}

	require.NoError(t, thread.SaveConversation(context.Background()))
	require.Len(t, store.SavedRecords, 1)
	assert.Equal(t, "first user request", store.SavedRecords[0].Summary)
	assert.Equal(t, "first user request", conversations.AutomaticConversationName(store.SavedRecords[0].Metadata))

	thread.messages = []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("compacted history"))}
	require.NoError(t, thread.SaveConversation(context.Background()))
	require.Len(t, store.SavedRecords, 2)
	assert.Equal(t, "first user request", store.SavedRecords[1].Summary)

	externallyRenamed := store.SavedRecords[1]
	externallyRenamed.Metadata = conversations.SetConversationName(externallyRenamed.Metadata, "external rename")
	externallyRenamed.Summary = "external rename"
	store.LoadedRecord = &externallyRenamed

	require.NoError(t, thread.SaveConversation(context.Background()))
	require.Len(t, store.SavedRecords, 3)
	assert.Equal(t, "external rename", store.SavedRecords[2].Summary)
	assert.Equal(t, "external rename", conversations.ExplicitConversationName(thread.GetMetadata()))

	name, err := conversations.RenameThread(context.Background(), thread, "active rename")
	require.NoError(t, err)
	assert.Equal(t, "active rename", name)
	require.Len(t, store.SavedRecords, 4)
	assert.Equal(t, "active rename", store.SavedRecords[3].Summary)

	externallyRenamedAgain := store.SavedRecords[3]
	externallyRenamedAgain.Metadata = conversations.SetConversationName(externallyRenamedAgain.Metadata, "newer external rename")
	externallyRenamedAgain.Summary = "newer external rename"
	store.LoadedRecord = &externallyRenamedAgain
	require.NoError(t, thread.SaveConversation(context.Background()))
	require.Len(t, store.SavedRecords, 5)
	assert.Equal(t, "newer external rename", store.SavedRecords[4].Summary)
}

func TestIsEmptyContentBlock(t *testing.T) {
	for _, tt := range []struct {
		name  string
		block anthropic.ContentBlockParamUnion
		empty bool
	}{
		{"empty text", anthropic.NewTextBlock(""), true},
		{"blank text", anthropic.NewTextBlock(" \n\t"), true},
		{"text", anthropic.NewTextBlock("answer"), false},
		{"empty thinking", anthropic.NewThinkingBlock("", ""), true},
		{"blank thinking", anthropic.NewThinkingBlock("", " \n\t"), true},
		{"thinking", anthropic.NewThinkingBlock("", "reasoning"), false},
		{"signature only", anthropic.NewThinkingBlock("sig", ""), false},
		{"tool use", anthropic.NewToolUseBlock("call-1", map[string]any{}, "test"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.empty, isEmptyContentBlock(tt.block))
		})
	}
}

func TestCleanupPreservesAdaptiveThinkingFinalAnswer(t *testing.T) {
	thread, err := NewAnthropicThread(llmtypes.Config{Model: anthropic.ModelClaudeOpus5})
	require.NoError(t, err)
	thread.messages = []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("do the thing")),
		anthropic.NewAssistantMessage(
			anthropic.NewThinkingBlock("signature", ""),
			anthropic.NewTextBlock("Here is my final answer."),
		),
	}

	thread.cleanupOrphanedMessages()

	require.Len(t, thread.messages, 2)
	blocks := thread.messages[1].Content
	require.Len(t, blocks, 2)
	require.NotNil(t, blocks[0].OfThinking)
	require.NotNil(t, blocks[1].OfText)
	assert.Equal(t, "signature", blocks[0].OfThinking.Signature)
	assert.Equal(t, "Here is my final answer.", blocks[1].OfText.Text)
}

func TestCleanupDoesNotMutateInputSlice(t *testing.T) {
	messages := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("hello")),
		anthropic.NewAssistantMessage(anthropic.NewTextBlock(""), anthropic.NewTextBlock("Hi there!")),
	}

	cleaned := cleanedAnthropicMessages(messages)

	require.Len(t, cleaned, 2)
	require.Len(t, cleaned[1].Content, 1)
	assert.Equal(t, "Hi there!", cleaned[1].Content[0].OfText.Text)
	require.Len(t, messages[1].Content, 2)
	assert.Empty(t, messages[1].Content[0].OfText.Text, "input blocks must not be overwritten")
}

func TestMessageProjections(t *testing.T) {
	const files = "file1.txt\nfile2.txt"
	raw, err := json.Marshal([]anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("List files")),
		anthropic.NewAssistantMessage(
			anthropic.NewThinkingBlock("sig", "\n\nUse bash"),
			anthropic.NewTextBlock("Checking."),
			anthropic.NewToolUseBlock("call-1", map[string]any{"command": "ls -la"}, "bash"),
		),
		anthropic.NewUserMessage(anthropic.NewToolResultBlock("call-1", files, false)),
		anthropic.NewAssistantMessage(anthropic.NewTextBlock("Two files.")),
	})
	require.NoError(t, err)

	// CLI display trims thinking and presents tool results as assistant output.
	extracted, err := ExtractMessages(raw, nil)
	require.NoError(t, err)
	assert.Equal(t, []llmtypes.Message{
		{Role: "user", Content: "List files"},
		{Role: "assistant", Content: "💭 Thinking: Use bash"},
		{Role: "assistant", Content: "Checking."},
		{Role: "assistant", Content: `🔧 Using tool: bash with input: {"command":"ls -la"}`},
		{Role: "assistant", Content: "🔄 Tool result:\n" + files},
		{Role: "assistant", Content: "Two files."},
	}, extracted)

	// Replay retains the original roles, thinking whitespace and call IDs.
	stream, err := StreamMessages(raw, nil)
	require.NoError(t, err)
	assert.Equal(t, []StreamableMessage{
		{Role: "user", Kind: "text", Content: "List files"},
		{Role: "assistant", Kind: "thinking", Content: "\n\nUse bash"},
		{Role: "assistant", Kind: "text", Content: "Checking."},
		{
			Role:       "assistant",
			Kind:       "tool-use",
			ToolName:   "bash",
			ToolCallID: "call-1",
			Input:      `{"command":"ls -la"}`,
		},
		{
			Role:       "user",
			Kind:       "tool-result",
			ToolCallID: "call-1",
			Content:    files,
			ToolOutput: files,
		},
		{Role: "assistant", Kind: "text", Content: "Two files."},
	}, stream)
}

func TestStructuredToolResultProjections(t *testing.T) {
	raw, err := json.Marshal([]anthropic.MessageParam{
		anthropic.NewAssistantMessage(
			anthropic.NewToolUseBlock("files", map[string]any{"command": "ls"}, "bash"),
			anthropic.NewToolUseBlock("time", map[string]any{}, "get_time"),
		),
		anthropic.NewUserMessage(anthropic.NewToolResultBlock("files", "one file", false)),
		anthropic.NewUserMessage(anthropic.NewToolResultBlock("time", "2:30 PM", false)),
	})
	require.NoError(t, err)
	results := map[string]tooltypes.StructuredToolResult{
		"files": {
			ToolName: "bash",
			Success:  true,
			Metadata: tooltypes.BashMetadata{Command: "ls", Output: "README.md"},
		},
		"time": {ToolName: "get_time", Success: true},
	}

	extracted, err := ExtractMessages(raw, results)
	require.NoError(t, err)
	require.Len(t, extracted, 4)
	assert.Equal(t, "assistant", extracted[2].Role)
	assert.Contains(t, extracted[2].Content, "README.md")
	assert.Equal(t, "assistant", extracted[3].Role)
	assert.Contains(t, extracted[3].Content, "get_time")

	stream, err := StreamMessages(raw, results)
	require.NoError(t, err)
	require.Len(t, stream, 4)
	assert.Equal(t, "one file", stream[2].ToolOutput)
	assert.Equal(t, "2:30 PM", stream[3].ToolOutput)
	for i, id := range []string{"files", "time"} {
		call, result := stream[i], stream[i+2]
		assert.Equal(t, "tool-use", call.Kind)
		assert.Equal(t, id, call.ToolCallID)
		assert.Equal(t, "tool-result", result.Kind)
		assert.Equal(t, "user", result.Role)
		assert.Equal(t, id, result.ToolCallID)
		assert.Equal(t, results[id].ToolName, result.ToolName)
		want, err := json.Marshal(results[id])
		require.NoError(t, err)
		assert.JSONEq(t, string(want), result.Content)
	}
}

func TestImageOnlyMessageProjections(t *testing.T) {
	for _, tt := range []struct {
		name    string
		image   anthropic.ContentBlockParamUnion
		display string
		item    string
	}{
		{
			name:    "inline",
			image:   anthropic.NewImageBlockBase64("image/png", "aGVsbG8="),
			display: "Inline image input (image/png).",
			item:    `{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]}`,
		},
		{
			name:    "URL",
			image:   anthropic.NewImageBlock(anthropic.URLImageSourceParam{URL: "https://example.com/pic.png"}),
			display: "Image input: https://example.com/pic.png",
			item:    `{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/pic.png"}]}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal([]anthropic.MessageParam{anthropic.NewUserMessage(tt.image)})
			require.NoError(t, err)

			extracted, err := ExtractMessages(raw, nil)
			require.NoError(t, err)
			assert.Equal(t, []llmtypes.Message{{Role: "user", Content: tt.display}}, extracted)

			stream, err := StreamMessages(raw, nil)
			require.NoError(t, err)
			require.Len(t, stream, 1)
			assert.Equal(t, "text", stream[0].Kind)
			assert.Equal(t, "user", stream[0].Role)
			assert.Equal(t, tt.display, stream[0].Content)
			assert.JSONEq(t, tt.item, string(stream[0].RawItem))
		})
	}
}

func TestEmptyAndInvalidMessageProjections(t *testing.T) {
	stream, err := StreamMessages([]byte(`[]`), nil)
	require.NoError(t, err)
	assert.Empty(t, stream)

	invalid := []byte(`{"invalid": json}`)
	stream, err = StreamMessages(invalid, nil)
	require.ErrorContains(t, err, "failed to deserialize anthropic messages")
	assert.Nil(t, stream)

	extracted, err := ExtractMessages(invalid, nil)
	require.ErrorContains(t, err, "error deserializing messages")
	assert.Nil(t, extracted)
}

func TestSaveConversationTracksChangedToolResults(t *testing.T) {
	thread, err := NewAnthropicThread(llmtypes.Config{Model: anthropic.ModelClaudeSonnet4_6})
	require.NoError(t, err)
	store := &MockConversationStore{LoadedRecord: &convtypes.ConversationRecord{
		ID: "conv-test", Provider: "anthropic", RawMessages: json.RawMessage(`[]`),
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
