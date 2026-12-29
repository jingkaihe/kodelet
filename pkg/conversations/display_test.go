package conversations

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConversationNameMetadata(t *testing.T) {
	metadata := SetConversationName(nil, "  Authentication\n cleanup  ")

	assert.Equal(t, "Authentication cleanup", ExplicitConversationName(metadata))
	assert.Equal(t, "Authentication cleanup", ResolveConversationName(metadata, "fallback"))
	assert.Equal(t, "fallback", ResolveConversationName(nil, "fallback"))
}

func TestConversationTitle(t *testing.T) {
	assert.Equal(t, "Named", ConversationTitle(SetConversationName(nil, "Named"), "summary"))
	assert.Equal(t, "first message", ConversationTitle(nil, " \n", "first\n message"))
	assert.Empty(t, ConversationTitle(nil))

	long := ConversationTitle(nil, strings.Repeat("long ", 40))
	assert.Len(t, []rune(long), ConversationTitleLimit)
	assert.True(t, strings.HasSuffix(long, "…"))
}

func TestEnsureConversationNamePersistsAutomaticFallback(t *testing.T) {
	metadata, name := EnsureConversationName(nil, "  Authentication\n cleanup  ")

	assert.Equal(t, "Authentication cleanup", name)
	assert.Equal(t, "Authentication cleanup", AutomaticConversationName(metadata))

	metadata, name = EnsureConversationName(metadata, "different fallback")
	assert.Equal(t, "Authentication cleanup", name)
	assert.Equal(t, "Authentication cleanup", AutomaticConversationName(metadata))
}

func TestExplicitConversationNameOverridesAutomaticName(t *testing.T) {
	metadata := SetAutomaticConversationName(nil, "automatic name")
	metadata = SetConversationName(metadata, "explicit name")

	assert.Equal(t, "explicit name", ResolveConversationName(metadata, "fallback"))
}

func TestSetConversationNameIgnoresBlankName(t *testing.T) {
	metadata := map[string]any{"preserve": true}

	assert.Equal(t, metadata, SetConversationName(metadata, " \n "))
	assert.NotContains(t, metadata, ConversationNameMetadataKey)
}

func TestConversationForkNameContext(t *testing.T) {
	ctx := ContextWithConversationForkName(context.Background(), "  Investigate\n fork naming  ")

	assert.Equal(t, "Investigate fork naming", ConversationForkNameFromContext(ctx))
}

func TestAddSlashCommandDisplayAndLookup(t *testing.T) {
	metadata := AddSlashCommandDisplay(nil, "full recipe prompt", "/init focus", "init")

	display, ok := LookupMessageDisplay(metadata, "full recipe prompt")
	require.True(t, ok)
	assert.Equal(t, "/init focus", display.Text)
	assert.Equal(t, MessageDisplayKindSlashCommand, display.Kind)
	assert.Equal(t, "init", display.Command)
	assert.Contains(t, metadata, MessageDisplayMetadataKey)

	_, ok = LookupMessageDisplay(metadata, "different prompt")
	assert.False(t, ok)
}

func TestAddMessageDisplayAndLookup(t *testing.T) {
	metadata := AddMessageDisplay(nil, "Inspect project dependencies", "Review dependencies", "", "")

	display, ok := LookupMessageDisplay(metadata, "Inspect project dependencies")
	require.True(t, ok)
	assert.Equal(t, "Review dependencies", display.Text)
	assert.Empty(t, display.Kind)
	assert.Empty(t, display.Command)
}

func TestDisplayLeavesOutCallSpeech(t *testing.T) {
	message := StreamableMessage{Kind: "text", Role: "user", Content: WithCallSpeech("much", "user: How much\n")}
	message.RawItem = json.RawMessage(`{"content":"with speech"}`)
	assert.Equal(t, "much", MessageText(ApplyDisplayToStreamableMessages([]StreamableMessage{message}, nil)[0]))
}

func TestLookupMessageDisplayReadsLegacyMetadata(t *testing.T) {
	key := MessageDisplayKey("full recipe prompt")
	metadata := map[string]any{
		legacyMessageDisplayMetadataKey: map[string]any{
			MessageDisplayVersion: map[string]any{
				key: map[string]any{
					"display": "/init focus",
					"kind":    MessageDisplayKindSlashCommand,
					"command": "init",
				},
			},
		},
	}

	display, ok := LookupMessageDisplay(metadata, "full recipe prompt")
	require.True(t, ok)
	assert.Equal(t, "/init focus", display.Text)
	assert.Equal(t, MessageDisplayKindSlashCommand, display.Kind)
}

func TestAddSlashCommandDisplayPreservesLegacyMetadata(t *testing.T) {
	legacyKey := MessageDisplayKey("legacy prompt")
	metadata := map[string]any{
		legacyMessageDisplayMetadataKey: map[string]any{
			MessageDisplayVersion: map[string]any{
				legacyKey: map[string]any{"display": "/legacy"},
			},
		},
	}

	metadata = AddSlashCommandDisplay(metadata, "new prompt", "/new", "new")

	_, ok := metadata[legacyMessageDisplayMetadataKey]
	assert.False(t, ok)
	display, ok := LookupMessageDisplay(metadata, "legacy prompt")
	require.True(t, ok)
	assert.Equal(t, "/legacy", display.Text)
	display, ok = LookupMessageDisplay(metadata, "new prompt")
	require.True(t, ok)
	assert.Equal(t, "/new", display.Text)
}

func TestApplyDisplayToStreamableMessages(t *testing.T) {
	metadata := AddSlashCommandDisplay(nil, "full recipe prompt", "/init focus", "init")
	messages := []StreamableMessage{
		{Kind: "text", Role: "user", Content: "full recipe prompt"},
		{Kind: "text", Role: "assistant", Content: "full recipe prompt"},
		{Kind: "tool-use", Role: "assistant", Input: "{}"},
	}

	got := ApplyDisplayToStreamableMessages(messages, metadata)
	require.Len(t, got, 3)
	assert.Equal(t, "/init focus", got[0].Content)
	assert.Equal(t, "full recipe prompt", got[1].Content)
	assert.Equal(t, "{}", got[2].Input)
	assert.Equal(t, "full recipe prompt", messages[0].Content, "input slice is not mutated")
}

func TestApplyDisplayToStreamableMessagesReplacesTheRawItem(t *testing.T) {
	metadata := AddSlashCommandDisplay(nil, "full recipe prompt", "/init focus", "init")
	rawItem := json.RawMessage(`{"type": "message", "role": "user", "content": [{"type": "input_text", "text": "full recipe prompt"}]}`)
	messages := []StreamableMessage{{Kind: "text", Role: "user", Content: "full recipe prompt", RawItem: rawItem}}
	assert.Equal(t, "full recipe prompt", MessageText(messages[0]))

	got := ApplyDisplayToStreamableMessages(messages, metadata)
	require.Len(t, got, 1)
	assert.Equal(t, "/init focus", MessageText(got[0]), "OpenAI Responses items show what the user typed")
	assert.Equal(t, rawItem, messages[0].RawItem, "input slice is not mutated")
}

func TestApplyDisplayToLLMMessages(t *testing.T) {
	metadata := AddSlashCommandDisplay(nil, "full recipe prompt", "/init focus", "init")
	messages := []llmtypes.Message{
		{Role: "user", Content: "full recipe prompt"},
		{Role: "assistant", Content: "full recipe prompt"},
	}

	got := ApplyDisplayToLLMMessages(messages, metadata)
	require.Len(t, got, 2)
	assert.Equal(t, "/init focus", got[0].Content)
	assert.Equal(t, "full recipe prompt", got[1].Content)
}

func TestResourceReloadDisplaySurvivesPersistence(t *testing.T) {
	const modelText = "Workspace resources reloaded. Use refreshed tools. [reload-id]"
	metadata := AddMessageDisplay(nil, modelText, "Resources reloaded", MessageDisplayKindResourceReload, "")
	encoded, err := json.Marshal(metadata)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(encoded, &metadata))
	for _, role := range []string{"user", "assistant"} {
		messages := []StreamableMessage{{Kind: "text", Role: role, Content: modelText, RawItem: json.RawMessage(`{"content":"hidden feedback"}`)}}
		got := ApplyDisplayToStreamableMessages(messages, metadata)
		require.Len(t, got, 1)
		assert.Equal(t, MessageDisplayKindResourceReload, got[0].Kind)
		assert.Equal(t, MessageDisplayKey(modelText), got[0].ResourceReloadID)
		assert.Equal(t, "assistant", got[0].Role)
		assert.Nil(t, got[0].RawItem, "hidden model feedback must not leak into rich history rendering")
		assert.Equal(t, "Resources reloaded", got[0].Content)
		assert.Equal(t, modelText, messages[0].Content, "model history is unchanged")
		assert.Contains(t, RenderMarkdown(got, nil, MarkdownOptions{}), "### Resources reloaded")
		assert.NotContains(t, RenderMarkdown(got, nil, MarkdownOptions{}), "Use refreshed tools")
		assert.Equal(t, []llmtypes.Message{{Role: "assistant", Content: "Resources reloaded"}}, ApplyDisplayToLLMMessages([]llmtypes.Message{{Role: role, Content: modelText}}, metadata))
	}
}

func TestResourceReloadRefusalDisplaysAsHostMarker(t *testing.T) {
	const modelText = "Resource reload refused: workers retained\n\n[Resource reload ID: reload-id]"
	const display = "Resource reload refused: workers retained"
	metadata := AddMessageDisplay(nil, modelText, display, MessageDisplayKindResourceReloadRefused, "")
	got := ApplyDisplayToStreamableMessages([]StreamableMessage{{Kind: "text", Role: "user", Content: modelText}}, metadata)
	require.Len(t, got, 1)
	assert.Equal(t, StreamableMessage{
		Kind: MessageDisplayKindResourceReloadRefused, Role: "assistant", Content: display,
		ResourceReloadID: MessageDisplayKey(modelText),
	}, got[0])
	assert.Contains(t, RenderMarkdown(got, nil, MarkdownOptions{}), "### "+display)
	assert.Equal(t, []llmtypes.Message{{Role: "assistant", Content: display}}, ApplyDisplayToLLMMessages([]llmtypes.Message{{Role: "user", Content: modelText}}, metadata))
}

func TestApplyDisplayPreservesMessagesWithoutOverrides(t *testing.T) {
	content := "<context>\nInspect project dependencies.\n</context>"
	streamable := []StreamableMessage{{Kind: "text", Role: "user", Content: content}}
	assert.Equal(t, streamable, ApplyDisplayToStreamableMessages(streamable, nil))

	llmMessages := []llmtypes.Message{{Role: "user", Content: content}}
	assert.Equal(t, llmMessages, ApplyDisplayToLLMMessages(llmMessages, nil))
}

func TestApplyDisplayPreservesRepeatedCommandMessages(t *testing.T) {
	prompt := "Inspect project dependencies"
	metadata := AddSlashCommandDisplay(nil, prompt, "/review dependencies", "review")

	streamable := ApplyDisplayToStreamableMessages([]StreamableMessage{
		{Kind: "text", Role: "user", Content: prompt},
		{Kind: "text", Role: "user", Content: prompt},
	}, metadata)
	require.Len(t, streamable, 2)
	assert.Equal(t, "/review dependencies", streamable[0].Content)
	assert.Equal(t, "/review dependencies", streamable[1].Content)

	llmMessages := ApplyDisplayToLLMMessages([]llmtypes.Message{
		{Role: "user", Content: prompt},
		{Role: "user", Content: prompt},
	}, metadata)
	require.Len(t, llmMessages, 2)
	assert.Equal(t, "/review dependencies", llmMessages[0].Content)
	assert.Equal(t, "/review dependencies", llmMessages[1].Content)
}

func TestAddMessageDisplayIgnoresBlankInputs(t *testing.T) {
	metadata := map[string]any{"preserve": "value"}

	assert.Equal(t, metadata, AddMessageDisplay(metadata, " ", "/cmd", MessageDisplayKindSlashCommand, "cmd"))
	assert.Equal(t, metadata, AddMessageDisplay(metadata, "expanded", " ", MessageDisplayKindSlashCommand, "cmd"))
	assert.NotContains(t, metadata, MessageDisplayMetadataKey)
}

func TestLookupMessageDisplayParsesCurrentAndLegacyShapes(t *testing.T) {
	legacyKey := MessageDisplayKey("legacy prompt")
	currentKey := MessageDisplayKey("current prompt")
	metadata := map[string]any{
		legacyMessageDisplayMetadataKey: map[string]any{
			MessageDisplayVersion: map[string]MessageDisplay{
				legacyKey: {Text: "/legacy", Kind: MessageDisplayKindSlashCommand},
			},
		},
		MessageDisplayMetadataKey: map[string]any{
			MessageDisplayVersion: map[string]any{
				currentKey: map[string]string{
					"text":    "/current",
					"kind":    MessageDisplayKindSlashCommand,
					"command": "current",
				},
				"blank":       map[string]any{"text": "ignored"},
				"unknown-raw": 123,
			},
		},
	}

	legacy, ok := LookupMessageDisplay(metadata, "legacy prompt")
	require.True(t, ok)
	assert.Equal(t, "/legacy", legacy.Text)

	current, ok := LookupMessageDisplay(metadata, "current prompt")
	require.True(t, ok)
	assert.Equal(t, "/current", current.Text)
	assert.Equal(t, MessageDisplayKindSlashCommand, current.Kind)
	assert.Equal(t, "current", current.Command)

	_, ok = LookupMessageDisplay(metadata, " ")
	assert.False(t, ok)
}

func TestLookupMessageDisplayIgnoresMalformedMetadata(t *testing.T) {
	for _, metadata := range []map[string]any{
		{MessageDisplayMetadataKey: "not-a-map"},
		{MessageDisplayMetadataKey: map[string]any{}},
		{MessageDisplayMetadataKey: map[string]any{MessageDisplayVersion: "not-a-version-map"}},
		{MessageDisplayMetadataKey: map[string]any{MessageDisplayVersion: map[string]any{MessageDisplayKey("prompt"): map[string]any{}}}},
	} {
		_, ok := LookupMessageDisplay(metadata, "prompt")
		assert.False(t, ok)
	}
}

func TestPreserveStoredConversationNameReadsOnlyMetadata(t *testing.T) {
	mockStore := newMockConversationStore()
	mockStore.loadFunc = func(context.Context, string) (*conversations.ConversationRecord, error) {
		return nil, errors.New("the whole conversation must not be loaded")
	}
	store := metadataOnlyStore{mockStore, SetConversationName(nil, "Saved name")}

	metadata := PreserveStoredConversationName(context.Background(), store, "conv-1", map[string]any{})
	assert.Equal(t, "Saved name", ExplicitConversationName(metadata))
}

type metadataOnlyStore struct {
	*mockConversationStore
	metadata map[string]any
}

func (s metadataOnlyStore) LoadMetadata(context.Context, string) (map[string]any, error) {
	return s.metadata, nil
}
