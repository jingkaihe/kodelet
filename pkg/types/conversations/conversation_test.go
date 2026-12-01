package conversations

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewConversationRecord(t *testing.T) {
	// Test creation with provided ID
	providedID := "test-conversation-123"
	record := NewConversationRecord(providedID)

	assert.Equal(t, providedID, record.ID, "ID should match provided ID")
	assert.Equal(t, json.RawMessage("[]"), record.RawMessages, "RawMessages should be initialized as empty array")
	assert.NotZero(t, record.CreatedAt, "CreatedAt should be set")
	assert.NotZero(t, record.UpdatedAt, "UpdatedAt should be set")
	assert.NotNil(t, record.Metadata, "Metadata should be initialized")

	// Test creation with generated ID
	record = NewConversationRecord("")
	assert.NotEmpty(t, record.ID, "ID should be generated")
}

func TestParentConversationIDFromMetadata(t *testing.T) {
	assert.Empty(t, ParentConversationIDFromMetadata(nil))
	assert.Empty(t, ParentConversationIDFromMetadata(map[string]any{ParentConversationIDMetadataKey: 42}))
	assert.Equal(t, "parent", ParentConversationIDFromMetadata(map[string]any{ParentConversationIDMetadataKey: " parent "}))
}

func TestForkConversationRecord(t *testing.T) {
	thinkingTokens := 50
	source := NewConversationRecord("source")
	source.RawMessages = json.RawMessage(`[{"role":"user","content":"hello"}]`)
	source.CWD = "/workspace"
	source.Provider = "openai"
	source.Summary = "hello"
	source.Usage = llmtypes.Usage{
		InputTokens:               10,
		OutputTokens:              5,
		CurrentContextWindow:      123,
		MaxContextWindow:          456,
		ContextThinkingByResponse: map[string]int{"response-1": 50},
		ContextBreakdown: &llmtypes.ContextBreakdown{
			SystemPromptTokens:   10,
			ToolDefinitionTokens: 10,
			InputTextTokens:      20,
			OutputTextTokens:     10,
			ThinkingTokens:       &thinkingTokens,
			OtherTokens:          3,
			Tools: []llmtypes.ToolContextUsage{
				{Name: "bash", InputTokens: 10, OutputTokens: 10, Calls: 1},
			},
			TotalTokens: 123,
			CodeMode:    "off",
			Estimated:   true,
		},
	}
	source.Metadata = map[string]any{
		"profile":                                 "work",
		ParentConversationIDMetadataKey:           "grandparent",
		CodexResponsesWindowGenerationMetadataKey: float64(3),
		RunnerIDMetadataKey:                       "runner-1",
		RunnerEnvironmentProfileMetadataKey:       "gpu",
	}
	source.ToolResults = map[string]tooltypes.StructuredToolResult{
		"call-1": {ToolName: "bash", Success: true},
	}

	forked := ForkConversationRecord(source)

	assert.NotEqual(t, source.ID, forked.ID)
	assert.Equal(t, source.RawMessages, forked.RawMessages)
	assert.Equal(t, source.CWD, forked.CWD)
	assert.Equal(t, source.Provider, forked.Provider)
	assert.Equal(t, source.Summary, forked.Summary)
	assert.Zero(t, forked.Usage.InputTokens)
	assert.Zero(t, forked.Usage.OutputTokens)
	assert.Equal(t, 123, forked.Usage.CurrentContextWindow)
	assert.Equal(t, 456, forked.Usage.MaxContextWindow)
	require.Equal(t, source.Usage.ContextBreakdown, forked.Usage.ContextBreakdown)
	forked.Usage.ContextBreakdown.TotalTokens = 999
	*forked.Usage.ContextBreakdown.ThinkingTokens = 999
	forked.Usage.ContextBreakdown.Tools[0].InputTokens = 999
	assert.Equal(t, 123, source.Usage.ContextBreakdown.TotalTokens)
	assert.Equal(t, 50, *source.Usage.ContextBreakdown.ThinkingTokens)
	assert.Equal(t, 10, source.Usage.ContextBreakdown.Tools[0].InputTokens)
	assert.Equal(t, source.Usage.ContextThinkingByResponse, forked.Usage.ContextThinkingByResponse)
	forked.Usage.ContextThinkingByResponse["response-1"] = 999
	assert.Equal(t, 50, source.Usage.ContextThinkingByResponse["response-1"])
	assert.Equal(t, "work", forked.Metadata["profile"])
	assert.NotContains(t, forked.Metadata, CodexResponsesWindowGenerationMetadataKey)
	assert.NotContains(t, forked.Metadata, RunnerIDMetadataKey)
	assert.NotContains(t, forked.Metadata, ParentConversationIDMetadataKey)
	assert.Equal(t, "grandparent", ParentConversationIDFromMetadata(source.Metadata))
	assert.NotContains(t, forked.Metadata, RunnerEnvironmentProfileMetadataKey)
	assert.Equal(t, source.ToolResults, forked.ToolResults)
	forkMetadata, ok := conversationForkMetadataFromMetadata(forked.Metadata)
	require.True(t, ok)
	assert.Equal(t, ConversationForkMetadataVersion, forkMetadata.Version)
	assert.Equal(t, source.ID, forkMetadata.SourceConversationID)
	assert.Equal(t, source.ID, forkMetadata.RootConversationID)
	assert.Equal(t, 1, forkMetadata.Depth)
	assert.Equal(t, ConversationForkModeStoredCopy, forkMetadata.Mode)
	assert.Nil(t, forkMetadata.Initiator)

	forked.RawMessages[0] = 'x'
	forked.Metadata["profile"] = "changed"
	delete(forked.ToolResults, "call-1")
	assert.Equal(t, byte('['), source.RawMessages[0])
	assert.Equal(t, "work", source.Metadata["profile"])
	assert.Contains(t, source.ToolResults, "call-1")
}

func TestForkConversationRecordWithMissingContextBreakdownData(t *testing.T) {
	source := NewConversationRecord("source")
	assert.Nil(t, ForkConversationRecord(source).Usage.ContextBreakdown)

	source.Usage.ContextBreakdown = &llmtypes.ContextBreakdown{InputTextTokens: 10, TotalTokens: 10}
	forked := ForkConversationRecord(source)
	require.Equal(t, source.Usage.ContextBreakdown, forked.Usage.ContextBreakdown)
	assert.Nil(t, forked.Usage.ContextBreakdown.ThinkingTokens)
	assert.Nil(t, forked.Usage.ContextBreakdown.Tools)
}

func TestForkConversationRecordTracksNestedLineageAndInitiator(t *testing.T) {
	source := NewConversationRecord("root-conversation")
	firstFork := ForkConversationRecordWithOptions(source, ConversationForkOptions{AsChild: true})
	persistedMetadata, err := json.Marshal(firstFork.Metadata)
	require.NoError(t, err)
	firstFork.Metadata = nil
	require.NoError(t, json.Unmarshal(persistedMetadata, &firstFork.Metadata))
	initiator := ConversationForkInitiator{
		Type:        ConversationForkInitiatorTypeExtensionTool,
		ExtensionID: "subagent",
		ToolName:    "subagent",
	}

	secondFork := ForkConversationRecordWithOptions(firstFork, ConversationForkOptions{
		Mode:      ConversationForkModeLiveSnapshot,
		Initiator: &initiator,
		AsChild:   true,
	})
	assert.Equal(t, source.ID, ParentConversationIDFromMetadata(firstFork.Metadata))
	assert.Equal(t, source.ID, firstFork.ToSummary().ParentConversationID)
	assert.Equal(t, firstFork.ID, ParentConversationIDFromMetadata(secondFork.Metadata))

	firstMetadata, ok := conversationForkMetadataFromMetadata(firstFork.Metadata)
	require.True(t, ok)
	assert.Equal(t, source.ID, firstMetadata.SourceConversationID)
	assert.Equal(t, source.ID, firstMetadata.RootConversationID)
	assert.Equal(t, 1, firstMetadata.Depth)
	assert.Equal(t, ConversationForkModeStoredCopy, firstMetadata.Mode)

	secondMetadata, ok := conversationForkMetadataFromMetadata(secondFork.Metadata)
	require.True(t, ok)
	assert.Equal(t, firstFork.ID, secondMetadata.SourceConversationID)
	assert.Equal(t, source.ID, secondMetadata.RootConversationID)
	assert.Equal(t, 2, secondMetadata.Depth)
	assert.Equal(t, ConversationForkModeLiveSnapshot, secondMetadata.Mode)
	require.NotNil(t, secondMetadata.Initiator)
	assert.Equal(t, initiator, *secondMetadata.Initiator)
	persistedInitiator, ok := ConversationForkInitiatorFromMetadata(secondFork.Metadata)
	require.True(t, ok)
	assert.Equal(t, initiator, persistedInitiator)
}

func TestConversationForkContext(t *testing.T) {
	assert.False(t, ConversationForkAsChildFromContext(t.Context()))
	assert.True(t, ConversationForkAsChildFromContext(ContextWithConversationForkAsChild(t.Context(), true)))
	initiator := ConversationForkInitiator{
		Type:        ConversationForkInitiatorTypeExtensionTool,
		ExtensionID: " subagent ",
		ToolName:    " delegate ",
	}
	ctx := ContextWithConversationForkInitiator(context.Background(), initiator)

	actual, ok := ConversationForkInitiatorFromContext(ctx)

	require.True(t, ok)
	assert.Equal(t, ConversationForkInitiator{
		Type:        ConversationForkInitiatorTypeExtensionTool,
		ExtensionID: "subagent",
		ToolName:    "delegate",
	}, actual)
}

func TestConversationSummaryGetters(t *testing.T) {
	createdAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	updatedAt := createdAt.Add(time.Hour)
	usage := llmtypes.Usage{InputTokens: 10, OutputTokens: 5}
	summary := ConversationSummary{
		ID:           "conversation-id",
		MessageCount: 3,
		Provider:     "openai",
		Usage:        usage,
		CreatedAt:    createdAt,
		UpdatedAt:    updatedAt,
	}

	assert.Equal(t, "conversation-id", summary.GetID())
	assert.Equal(t, createdAt, summary.GetCreatedAt())
	assert.Equal(t, updatedAt, summary.GetUpdatedAt())
	assert.Equal(t, 3, summary.GetMessageCount())
	assert.Equal(t, usage, summary.GetUsage())
	assert.Equal(t, "openai", summary.GetProvider())
}

func TestToSummaryAppliesMessageDisplay(t *testing.T) {
	expanded := "This is the full recipe prompt"
	key := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(expanded)))
	record := NewConversationRecord("test-id")
	record.RawMessages = json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"` + expanded + `"}]}]`)
	record.Metadata = map[string]any{
		"message_display": map[string]any{
			"v1": map[string]any{
				key: map[string]any{
					"text":    "/init focus",
					"kind":    "slash-command",
					"command": "init",
				},
			},
		},
	}

	summary := record.ToSummary()

	assert.Equal(t, "/init focus", summary.FirstMessage)
}

func TestToSummaryOmitsThinkingBookkeeping(t *testing.T) {
	thinking := 80
	record := NewConversationRecord("test-id")
	record.Usage = llmtypes.Usage{
		ContextThinkingByResponse: map[string]int{"response-1": thinking},
		ContextBreakdown:          &llmtypes.ContextBreakdown{ThinkingTokens: &thinking, TotalTokens: 100},
	}
	assert.Equal(t, record.Usage.ForDisplay(), record.ToSummary().Usage)
	assert.Equal(t, map[string]int{"response-1": thinking}, record.Usage.ContextThinkingByResponse)
}

func TestToSummaryAppliesLegacyMessageDisplay(t *testing.T) {
	expanded := "This is the full recipe prompt"
	key := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(expanded)))
	record := NewConversationRecord("test-id")
	record.RawMessages = json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"` + expanded + `"}]}]`)
	record.Metadata = map[string]any{
		"message_display_overrides": map[string]any{
			"v1": map[string]any{
				key: map[string]any{
					"display": "/init focus",
					"kind":    "slash-command",
					"command": "init",
				},
			},
		},
	}

	summary := record.ToSummary()

	assert.Equal(t, "/init focus", summary.FirstMessage)
}

func TestToSummary(t *testing.T) {
	record := NewConversationRecord("test-id")
	record.RawMessages = json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"This is a test message"}]},{"role":"assistant"}]`)
	record.Summary = "Test conversation summary"

	summary := record.ToSummary()

	assert.Equal(t, record.ID, summary.ID, "ID should match")
	assert.Equal(t, 2, summary.MessageCount, "Message count should be 2 based on role count")
	assert.Equal(t, "This is a test message", summary.FirstMessage, "First message content should match")
	assert.Equal(t, "Test conversation summary", summary.Summary, "Summary should match")
	assert.Equal(t, record.CreatedAt, summary.CreatedAt, "CreatedAt should match")
	assert.Equal(t, record.UpdatedAt, summary.UpdatedAt, "UpdatedAt should match")

	// Test truncation of long first message
	longMessage := "This is a very long message that should be truncated when converted to a summary. It contains more than 100 characters to test the truncation logic."
	record = NewConversationRecord("test-id-2")
	record.RawMessages = json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"` + longMessage + `"}]}]`)

	summary = record.ToSummary()
	assert.Equal(t, 100, len(summary.FirstMessage), "Long first message should be truncated to 100 chars")
	assert.Equal(t, longMessage[:97]+"...", summary.FirstMessage, "Should truncate and add ellipsis")
}

func TestToSummaryFindsTheFirstUserText(t *testing.T) {
	record := NewConversationRecord("scan")
	record.RawMessages = json.RawMessage(`[null,{"role":"user","content":""},{"role":"user","content":[{"type":"text","text":"first"}]},{"role":"assistant","content":"later"}]`)
	summary := record.ToSummary()
	assert.Equal(t, "first", summary.FirstMessage)
	assert.Equal(t, 3, summary.MessageCount)

	// As with a whole-array decode, a non-object item hides the first message.
	record.RawMessages = json.RawMessage(`[{"role":"user","content":"first"},"text"]`)
	assert.Empty(t, record.ToSummary().FirstMessage)
}
