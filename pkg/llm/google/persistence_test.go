package google

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

func TestConversationRoundTripPreservesThoughtSignatures(t *testing.T) {
	store := conversations.NewConversationStore(dbtest.OpenDefault(t))
	stream := toolLoopStream()
	thread := newTestThread(t, stream, "first_tool", "second_tool")
	thread.Store, thread.Persisted = store, true

	_, err := thread.SendMessage(t.Context(), "read both files", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)

	record, err := store.Load(t.Context(), thread.ConversationID)
	require.NoError(t, err)
	assert.Equal(t, "google", record.Provider)
	assert.Equal(t, "gemini-4-neon", record.Metadata["model"])
	assert.Equal(t, "vertex", record.Metadata["platform"])
	snapshot, present, err := conversations.ConfigSnapshotFromMetadata(record.Metadata)
	require.NoError(t, err)
	require.True(t, present)
	assert.Equal(t, "google", snapshot.Provider)
	assert.Equal(t, "high", snapshot.ReasoningEffort)
	require.NotNil(t, snapshot.Google)
	assert.Equal(t, "vertex", snapshot.Google.Platform)
	assert.Equal(t, 2300, record.Usage.InputTokens)

	follow := &fakeStream{responses: [][]*genai.GenerateContentResponse{{
		finishChunk(genai.FinishReasonStop, nil, &genai.Part{Text: "Still here"}),
	}}}
	reloaded := newTestThread(t, follow, "first_tool", "second_tool")
	reloaded.ConversationID = thread.ConversationID
	reloaded.Store, reloaded.Persisted = store, true
	require.NoError(t, reloaded.loadConversation(t.Context()))

	original, err := json.Marshal(thread.messages)
	require.NoError(t, err)
	restored, err := json.Marshal(reloaded.messages)
	require.NoError(t, err)
	assert.JSONEq(t, string(original), string(restored))

	_, err = reloaded.SendMessage(t.Context(), "and again", &llmtypes.StringCollectorHandler{Silent: true}, llmtypes.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)
	replay := follow.request(t, 0)
	require.Len(t, replay, 5)
	assert.Equal(t, []byte("signature-a"), replay[1].Parts[1].ThoughtSignature, "a resumed conversation still replays signatures")
	assert.Equal(t, []byte("signature-b"), replay[3].Parts[0].ThoughtSignature)
	assert.Equal(t, "and again", replay[4].Parts[0].Text)

	entries, err := StreamMessages(record.RawMessages, record.ToolResults)
	require.NoError(t, err)
	var kinds []string
	for _, entry := range entries {
		kinds = append(kinds, entry.Kind+":"+entry.Role)
	}
	assert.Equal(t, []string{
		"text:user",
		"thinking:assistant",
		"tool-use:assistant",
		"tool-use:assistant",
		"tool-result:assistant",
		"tool-result:assistant",
		"text:assistant",
	}, kinds)
	assert.Equal(t, entries[2].ToolCallID, entries[4].ToolCallID)
	assert.Equal(t, entries[3].ToolCallID, entries[5].ToolCallID)
	assert.Equal(t, `{"path":"a"}`, entries[2].Input)
}

func TestLoadConversationRejectsOtherProviders(t *testing.T) {
	store := conversations.NewConversationStore(dbtest.OpenDefault(t))
	require.NoError(t, store.Save(t.Context(), convtypes.ConversationRecord{
		ID:          "conv-openai",
		Provider:    "openai",
		RawMessages: json.RawMessage(`[]`),
	}))
	thread := newTestThread(t, &fakeStream{})
	thread.ConversationID = "conv-openai"
	thread.Store, thread.Persisted = store, true

	require.ErrorContains(t, thread.loadConversation(t.Context()), `cannot load provider "openai" conversation`)
}

func TestCleanedMessagesDropUnansweredCalls(t *testing.T) {
	user := genai.NewContentFromText("question", genai.RoleUser)
	pending := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
		{Text: "Let me check."},
		{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "bash"}, ThoughtSignature: []byte("sig")},
	}}
	empty := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{}}}

	assert.Equal(t, []*genai.Content{user}, cleanedMessages([]*genai.Content{user, pending, empty}))

	forked := cleanedMessagesForFork([]*genai.Content{user, pending})
	require.Len(t, forked, 2)
	require.Len(t, forked[1].Parts, 1)
	assert.Equal(t, "Let me check.", forked[1].Parts[0].Text)
	assert.Len(t, pending.Parts, 2, "the live history is not modified")

	callOnly := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: "call_2", Name: "bash"}}}}
	assert.Equal(t, []*genai.Content{user}, cleanedMessagesForFork([]*genai.Content{user, callOnly}))

	answered := &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{ID: "call_1", Name: "bash"}}}}
	history := []*genai.Content{user, pending, answered}
	assert.Equal(t, history, cleanedMessages(history), "answered calls are kept")
}

func TestStreamMessagesRendersUserImages(t *testing.T) {
	raw, err := json.Marshal([]*genai.Content{{
		Role: genai.RoleUser,
		Parts: []*genai.Part{
			{InlineData: &genai.Blob{MIMEType: "image/png", Data: []byte("png")}},
			{Text: "what is this?"},
		},
	}})
	require.NoError(t, err)

	entries, err := StreamMessages(raw, nil)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "text", entries[0].Kind)
	assert.Equal(t, "user", entries[0].Role)
	assert.Equal(t, "what is this?", entries[0].Content)
	assert.JSONEq(t, `{"role":"user","content":[
		{"type":"input_image","image_url":"data:image/png;base64,cG5n"},
		{"type":"input_text","text":"what is this?"}
	]}`, string(entries[0].RawItem))
}

func TestExtractMessages(t *testing.T) {
	raw, err := json.Marshal([]*genai.Content{
		genai.NewContentFromText("question", genai.RoleUser),
		{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "\nconsidering", Thought: true},
			{Text: "answer"},
			{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "bash", Args: map[string]any{"command": "ls"}}},
		}},
		{Role: genai.RoleUser, Parts: []*genai.Part{
			{FunctionResponse: &genai.FunctionResponse{ID: "call_1", Name: "bash", Response: map[string]any{"output": "files"}}},
		}},
	})
	require.NoError(t, err)

	messages, err := ExtractMessages(raw, map[string]tooltypes.StructuredToolResult{})
	require.NoError(t, err)
	assert.Equal(t, []llmtypes.Message{
		{Role: "user", Content: "question"},
		{Role: "assistant", Content: "💭 Thinking: considering"},
		{Role: "assistant", Content: "answer"},
		{Role: "assistant", Content: `🔧 Using tool: bash with input: {"command":"ls"}`},
		{Role: "assistant", Content: "🔄 Tool result:\nfiles"},
	}, messages)
}
