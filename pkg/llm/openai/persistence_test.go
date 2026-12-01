package openai

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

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

// skipIfNoOpenAIAPIKeyPersistence skips the test if OPENAI_API_KEY is not set
func skipIfNoOpenAIAPIKeyPersistence(t *testing.T) {
	if os.Getenv("OPENAI_API_KEY") == "" {
		t.Skip("OPENAI_API_KEY environment variable not set")
	}
}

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

func TestSaveConversationMessageCleanup(t *testing.T) {
	tests := []struct {
		name             string
		initialMessages  []openai.ChatCompletionMessage
		expectedMessages []openai.ChatCompletionMessage
		description      string
	}{
		{
			name:             "empty messages list",
			initialMessages:  []openai.ChatCompletionMessage{},
			expectedMessages: []openai.ChatCompletionMessage{},
			description:      "should handle empty message list without error",
		},
		{
			name: "remove single empty message at end",
			initialMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "", // empty content, no tool calls
				},
			},
			expectedMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
			},
			description: "should remove empty message at the end",
		},
		{
			name: "remove multiple empty messages at end",
			initialMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "", // empty content
				},
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "", // empty content
				},
			},
			expectedMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
			},
			description: "should remove multiple empty messages at the end",
		},
		{
			name: "remove orphaned tool call message at end",
			initialMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role: openai.ChatMessageRoleAssistant,
					ToolCalls: []openai.ToolCall{
						{
							ID:   "call_123",
							Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{
								Name:      "test_tool",
								Arguments: `{"command": "test"}`,
							},
						},
					},
				},
			},
			expectedMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
			},
			description: "should remove orphaned tool call message at the end",
		},
		{
			name: "remove orphaned tool call message with content at end",
			initialMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "I'll help you with that.",
					ToolCalls: []openai.ToolCall{
						{
							ID:   "call_123",
							Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{
								Name:      "test_tool",
								Arguments: `{"command": "test"}`,
							},
						},
					},
				},
			},
			expectedMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
			},
			description: "should remove orphaned tool call message with content at the end",
		},
		{
			name: "preserve image-only multimodal message at end",
			initialMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Analyze this image",
				},
				{
					Role: openai.ChatMessageRoleUser,
					MultiContent: []openai.ChatMessagePart{
						{
							Type: openai.ChatMessagePartTypeImageURL,
							ImageURL: &openai.ChatMessageImageURL{
								URL: "data:image/png;base64,aGVsbG8=",
							},
						},
					},
				},
			},
			expectedMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Analyze this image",
				},
				{
					Role: openai.ChatMessageRoleUser,
					MultiContent: []openai.ChatMessagePart{
						{
							Type: openai.ChatMessagePartTypeImageURL,
							ImageURL: &openai.ChatMessageImageURL{
								URL: "data:image/png;base64,aGVsbG8=",
							},
						},
					},
				},
			},
			description: "should preserve image-only multimodal messages needed for follow-up context",
		},
		{
			name: "remove synthetic image-only follow-up after tool results",
			initialMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Inspect these files and image",
				},
				{
					Role: openai.ChatMessageRoleAssistant,
					ToolCalls: []openai.ToolCall{
						{
							ID:   "call_view_image",
							Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{
								Name:      "view_image",
								Arguments: `{"path":"/tmp/test.png"}`,
							},
						},
						{
							ID:   "call_read_file",
							Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{
								Name:      "read_file",
								Arguments: `{"path":"README.md"}`,
							},
						},
					},
				},
				{
					Role:       openai.ChatMessageRoleTool,
					Content:    "view image result",
					ToolCallID: "call_view_image",
				},
				{
					Role:       openai.ChatMessageRoleTool,
					Content:    "file contents",
					ToolCallID: "call_read_file",
				},
				{
					Role: openai.ChatMessageRoleUser,
					MultiContent: []openai.ChatMessagePart{
						{
							Type: openai.ChatMessagePartTypeImageURL,
							ImageURL: &openai.ChatMessageImageURL{
								URL: "data:image/png;base64,aGVsbG8=",
							},
						},
					},
				},
			},
			expectedMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Inspect these files and image",
				},
				{
					Role: openai.ChatMessageRoleAssistant,
					ToolCalls: []openai.ToolCall{
						{
							ID:   "call_view_image",
							Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{
								Name:      "view_image",
								Arguments: `{"path":"/tmp/test.png"}`,
							},
						},
						{
							ID:   "call_read_file",
							Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{
								Name:      "read_file",
								Arguments: `{"path":"README.md"}`,
							},
						},
					},
				},
				{
					Role:       openai.ChatMessageRoleTool,
					Content:    "view image result",
					ToolCallID: "call_view_image",
				},
				{
					Role:       openai.ChatMessageRoleTool,
					Content:    "file contents",
					ToolCallID: "call_read_file",
				},
			},
			description: "should drop the internal image-only follow-up while preserving contiguous tool results",
		},
		{
			name: "preserve valid tool call followed by tool result",
			initialMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role: openai.ChatMessageRoleAssistant,
					ToolCalls: []openai.ToolCall{
						{
							ID:   "call_123",
							Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{
								Name:      "test_tool",
								Arguments: `{"command": "test"}`,
							},
						},
					},
				},
				{
					Role:       openai.ChatMessageRoleTool,
					Content:    "tool result",
					ToolCallID: "call_123",
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "The result is: tool result",
				},
			},
			expectedMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role: openai.ChatMessageRoleAssistant,
					ToolCalls: []openai.ToolCall{
						{
							ID:   "call_123",
							Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{
								Name:      "test_tool",
								Arguments: `{"command": "test"}`,
							},
						},
					},
				},
				{
					Role:       openai.ChatMessageRoleTool,
					Content:    "tool result",
					ToolCallID: "call_123",
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "The result is: tool result",
				},
			},
			description: "should preserve valid tool call when followed by tool result and final assistant message",
		},
		{
			name: "complex cleanup scenario",
			initialMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "Valid response",
				},
				{
					Role: openai.ChatMessageRoleAssistant,
					ToolCalls: []openai.ToolCall{
						{
							ID:   "call_orphaned",
							Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{
								Name:      "test_tool",
								Arguments: `{"command": "orphaned"}`,
							},
						},
					},
				},
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "", // empty
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "", // empty
				},
			},
			expectedMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "Valid response",
				},
			},
			description: "should remove multiple types of invalid messages from the end",
		},
		{
			name: "preserve valid messages only",
			initialMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "Hi there!",
				},
			},
			expectedMessages: []openai.ChatCompletionMessage{
				{
					Role:    openai.ChatMessageRoleUser,
					Content: "Hello",
				},
				{
					Role:    openai.ChatMessageRoleAssistant,
					Content: "Hi there!",
				},
			},
			description: "should preserve all valid messages without modification",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			skipIfNoOpenAIAPIKeyPersistence(t)

			// Create a thread without persistence to avoid store issues
			thread, err := NewOpenAIThread(llmtypes.Config{
				Model: "gpt-4.1",
			})
			require.NoError(t, err)

			// Set up state
			state := tools.NewBasicState(context.TODO())
			thread.SetState(state)

			// Set the initial messages
			thread.messages = tt.initialMessages

			// Test the cleanup logic directly by calling the extracted function
			thread.cleanupOrphanedMessages()

			// Verify the messages were cleaned up correctly
			assert.Equal(t, len(tt.expectedMessages), len(thread.messages),
				"Message count mismatch for test: %s", tt.description)

			for i, expectedMsg := range tt.expectedMessages {
				if i >= len(thread.messages) {
					assert.Fail(t, "Expected message %d missing in test: %s", i, tt.description)
					continue
				}

				actualMsg := thread.messages[i]
				assert.Equal(t, expectedMsg.Role, actualMsg.Role,
					"Role mismatch at message %d for test: %s", i, tt.description)
				assert.Equal(t, expectedMsg.Content, actualMsg.Content,
					"Content mismatch at message %d for test: %s", i, tt.description)

				// Compare tool calls if they exist
				assert.Equal(t, len(expectedMsg.ToolCalls), len(actualMsg.ToolCalls),
					"Tool calls count mismatch at message %d for test: %s", i, tt.description)

				for j, expectedToolCall := range expectedMsg.ToolCalls {
					if j >= len(actualMsg.ToolCalls) {
						assert.Fail(t, "Expected tool call %d missing at message %d for test: %s",
							j, i, tt.description)
						continue
					}

					actualToolCall := actualMsg.ToolCalls[j]
					assert.Equal(t, expectedToolCall.ID, actualToolCall.ID,
						"Tool call ID mismatch at message %d, tool call %d for test: %s", i, j, tt.description)
					assert.Equal(t, expectedToolCall.Function.Name, actualToolCall.Function.Name,
						"Tool call name mismatch at message %d, tool call %d for test: %s", i, j, tt.description)
				}

				// Compare tool call ID if this is a tool result message
				if expectedMsg.Role == openai.ChatMessageRoleTool {
					assert.Equal(t, expectedMsg.ToolCallID, actualMsg.ToolCallID,
						"Tool call ID mismatch at message %d for test: %s", i, tt.description)
				}
			}
		})
	}
}

func TestSaveConversation_CleansCopyWithoutMutatingLiveMessages(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")

	thread, err := NewOpenAIThread(llmtypes.Config{
		Model: "gpt-4.1",
	})
	require.NoError(t, err)

	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	thread.ConversationID = "conv-followup-cleanup"
	thread.SetState(tools.NewBasicState(context.Background()))
	thread.messages = []openai.ChatCompletionMessage{
		{
			Role:    openai.ChatMessageRoleUser,
			Content: "Inspect this image",
		},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{
				{
					ID:   "call_view_image",
					Type: openai.ToolTypeFunction,
					Function: openai.FunctionCall{
						Name:      "view_image",
						Arguments: `{"path":"/tmp/test.png"}`,
					},
				},
			},
		},
		{
			Role:       openai.ChatMessageRoleTool,
			Content:    "view image result",
			ToolCallID: "call_view_image",
		},
		{
			Role: openai.ChatMessageRoleUser,
			MultiContent: []openai.ChatMessagePart{
				{
					Type: openai.ChatMessagePartTypeImageURL,
					ImageURL: &openai.ChatMessageImageURL{
						URL: "data:image/png;base64,aGVsbG8=",
					},
				},
			},
		},
	}

	err = thread.SaveConversation(context.Background())
	require.NoError(t, err)
	require.Len(t, store.SavedRecords, 1)

	assert.Len(t, thread.messages, 4, "live thread state should keep the synthetic follow-up for the next in-memory request")

	var savedMessages []openai.ChatCompletionMessage
	err = json.Unmarshal(store.SavedRecords[0].RawMessages, &savedMessages)
	require.NoError(t, err)
	require.Len(t, savedMessages, 3)
	assert.Equal(t, openai.ChatMessageRoleTool, savedMessages[len(savedMessages)-1].Role)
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
			thread := &Thread{Thread: base.NewThread(llmtypes.Config{Model: "gpt-4.1"}, "checkpoint")}
			store := &MockConversationStore{SaveErr: tt.saveErr}
			thread.Store, thread.Persisted = store, true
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
	t.Setenv("OPENAI_API_KEY", "test-key")

	thread, err := NewOpenAIThread(llmtypes.Config{Model: "gpt-4.1"})
	require.NoError(t, err)
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	thread.ConversationID = "parent-conversation"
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
			ToolCalls: []openai.ToolCall{{
				ID:   "call-subagent",
				Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{
					Name:      "subagent",
					Arguments: `{"task":"inspect"}`,
				},
			}},
		},
	}

	originalMessages, err := json.Marshal(thread.messages)
	require.NoError(t, err)
	originalMetadata, originalUsage := thread.GetMetadata(), thread.GetUsage()
	snapshot, err := thread.SnapshotConversationFork(context.Background())
	require.NoError(t, err)
	assert.Equal(t, thread.ConversationID, snapshot.ID)
	assert.Empty(t, store.SavedRecords, "capturing a child seed must not publish a temporary conversation")
	assert.NotContains(t, string(snapshot.RawMessages), "call-subagent")
	assert.Nil(t, snapshot.Usage.ContextBreakdown, "pending calls removed from the snapshot invalidate the live breakdown")
	forkedID, err := thread.ForkConversation(context.Background())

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
	var savedMessages []openai.ChatCompletionMessage
	require.NoError(t, json.Unmarshal(store.SavedRecords[0].RawMessages, &savedMessages))
	require.Len(t, savedMessages, 2)
	assert.Equal(t, "implement context inheritance", savedMessages[0].Content)
	assert.Equal(t, "I will inspect the implementation.", savedMessages[1].Content)
	assert.Empty(t, savedMessages[1].ToolCalls)
	assert.Equal(t, llmtypes.OpenAIAPIMode(""), thread.Config.OpenAI.APIMode)
	assert.Zero(t, store.SavedRecords[0].Usage.InputTokens)
	assert.Zero(t, store.SavedRecords[0].Usage.OutputTokens)
	assert.Equal(t, 123, store.SavedRecords[0].Usage.CurrentContextWindow)
	assert.Equal(t, 456, store.SavedRecords[0].Usage.MaxContextWindow)
	assert.Nil(t, store.SavedRecords[0].Usage.ContextBreakdown)
	forkMetadata, ok := store.SavedRecords[0].Metadata[conversations.ConversationForkMetadataKey].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, thread.ConversationID, forkMetadata["source_conversation_id"])
	assert.Equal(t, thread.ConversationID, forkMetadata["root_conversation_id"])
	assert.Equal(t, 1, forkMetadata["depth"])
	assert.Equal(t, string(conversations.ConversationForkModeLiveSnapshot), forkMetadata["mode"])
	assert.NotContains(t, forkMetadata, "initiator")
}

func TestSnapshotConversationForkPreservesUnchangedContextBreakdown(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")
	thread, err := NewOpenAIThread(llmtypes.Config{Model: "gpt-4.1"})
	require.NoError(t, err)
	thread.Store = &MockConversationStore{}
	thread.Persisted = true
	thread.ConversationID = "parent-conversation"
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
			ToolCalls: []openai.ToolCall{{
				ID:   "historic-tool",
				Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{
					Name:      "bash",
					Arguments: `{"command":"pwd"}`,
				},
			}},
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
	tests := []struct {
		name      string
		assistant openai.ChatCompletionMessage
	}{
		{
			name: "reasoning only",
			assistant: openai.ChatCompletionMessage{
				Role:             openai.ChatMessageRoleAssistant,
				ReasoningContent: "I should delegate this.",
			},
		},
		{
			name: "refusal only",
			assistant: openai.ChatCompletionMessage{
				Role:    openai.ChatMessageRoleAssistant,
				Refusal: "I cannot complete that directly.",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.assistant.ToolCalls = []openai.ToolCall{{
				ID:   "call-subagent",
				Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{
					Name:      "subagent",
					Arguments: `{"task":"inspect"}`,
				},
			}}
			messages := []openai.ChatCompletionMessage{
				{Role: openai.ChatMessageRoleUser, Content: "inspect this"},
				tt.assistant,
			}

			cleaned := cleanedOpenAIMessagesForFork(messages)

			require.Len(t, cleaned, 1)
			assert.Equal(t, openai.ChatMessageRoleUser, cleaned[0].Role)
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

	err = thread.SaveConversation(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, store.SavedRecords)

	metadata := store.SavedRecords[len(store.SavedRecords)-1].Metadata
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
	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{Model: "gpt-4.1", OpenAI: &llmtypes.OpenAIConfig{Platform: "openai"}}, "conv-metadata"),
	}
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	thread.SetState(tools.NewBasicState(context.Background()))
	metadata := conversationmeta.AddSlashCommandDisplay(nil, "expanded recipe prompt", "/init focus", "init")
	for key, value := range metadata {
		thread.SetMetadataValue(key, value)
	}
	thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "expanded recipe prompt"}}

	err := thread.SaveConversation(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, store.SavedRecords)

	savedMetadata := store.SavedRecords[len(store.SavedRecords)-1].Metadata
	assert.Contains(t, savedMetadata, conversationmeta.MessageDisplayMetadataKey)
	assert.Equal(t, "chat_completions", savedMetadata["api_mode"])
	assert.Equal(t, "/init focus", store.SavedRecords[len(store.SavedRecords)-1].Summary)
}

func TestSaveConversationKeepsInitialNameAndPreservesExplicitRenames(t *testing.T) {
	thread := &Thread{
		Thread: base.NewThread(llmtypes.Config{Model: "gpt-4.1", OpenAI: &llmtypes.OpenAIConfig{Platform: "openai"}}, "conv-name"),
	}
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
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

func TestLoadConversation_CleansOrphanedTrailingToolCall(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")

	thread, err := NewOpenAIThread(llmtypes.Config{
		Model: "gpt-4.1",
	})
	require.NoError(t, err)

	thread.SetState(tools.NewBasicState(context.Background()))

	rawMessages, err := json.Marshal([]openai.ChatCompletionMessage{
		{
			Role:    openai.ChatMessageRoleUser,
			Content: "List files",
		},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{
				{
					ID:   "call_1",
					Type: openai.ToolTypeFunction,
					Function: openai.FunctionCall{
						Name:      "bash",
						Arguments: `{"command":"ls"}`,
					},
				},
			},
		},
	})
	require.NoError(t, err)

	record := conversations.ConversationRecord{
		ID:          "conv-test",
		Provider:    "openai",
		RawMessages: rawMessages,
	}

	thread.Store = &MockConversationStore{LoadedRecord: &record}
	thread.Persisted = true
	thread.ConversationID = record.ID

	thread.ConversationMu.Lock()
	require.NoError(t, thread.loadConversation(context.Background()))
	thread.ConversationMu.Unlock()

	require.Len(t, thread.messages, 1)
	assert.Equal(t, openai.ChatMessageRoleUser, thread.messages[0].Role)
	assert.Equal(t, "List files", thread.messages[0].Content)
}

func TestLoadConversation_CleansTrailingInternalImageFollowup(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")

	thread, err := NewOpenAIThread(llmtypes.Config{
		Model: "gpt-4.1",
	})
	require.NoError(t, err)

	thread.SetState(tools.NewBasicState(context.Background()))

	rawMessages, err := json.Marshal([]openai.ChatCompletionMessage{
		{
			Role:    openai.ChatMessageRoleUser,
			Content: "Inspect this image",
		},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{
				{
					ID:   "call_view_image",
					Type: openai.ToolTypeFunction,
					Function: openai.FunctionCall{
						Name:      "view_image",
						Arguments: `{"path":"/tmp/test.png"}`,
					},
				},
			},
		},
		{
			Role:       openai.ChatMessageRoleTool,
			Content:    "view image result",
			ToolCallID: "call_view_image",
		},
		{
			Role: openai.ChatMessageRoleUser,
			MultiContent: []openai.ChatMessagePart{
				{
					Type: openai.ChatMessagePartTypeImageURL,
					ImageURL: &openai.ChatMessageImageURL{
						URL: "data:image/png;base64,aGVsbG8=",
					},
				},
			},
		},
	})
	require.NoError(t, err)

	record := conversations.ConversationRecord{
		ID:          "conv-image-followup",
		Provider:    "openai",
		RawMessages: rawMessages,
	}

	thread.Store = &MockConversationStore{LoadedRecord: &record}
	thread.Persisted = true
	thread.ConversationID = record.ID

	thread.ConversationMu.Lock()
	require.NoError(t, thread.loadConversation(context.Background()))
	thread.ConversationMu.Unlock()

	require.Len(t, thread.messages, 3)
	assert.Equal(t, openai.ChatMessageRoleTool, thread.messages[2].Role)
	assert.Equal(t, "call_view_image", thread.messages[2].ToolCallID)
}

func TestStreamMessages_SimpleTextMessage(t *testing.T) {
	messages := []openai.ChatCompletionMessage{
		{
			Role:    openai.ChatMessageRoleUser,
			Content: "Hello, how are you?",
		},
		{
			Role:    openai.ChatMessageRoleAssistant,
			Content: "I'm doing well, thank you!",
		},
	}

	rawMessages, err := json.Marshal(messages)
	require.NoError(t, err)

	toolResults := make(map[string]tooltypes.StructuredToolResult)

	streamableMessages, err := StreamMessages(rawMessages, toolResults)

	require.NoError(t, err)
	assert.Equal(t, 2, len(streamableMessages))

	assert.Equal(t, "text", streamableMessages[0].Kind)
	assert.Equal(t, "user", streamableMessages[0].Role)
	assert.Equal(t, "Hello, how are you?", streamableMessages[0].Content)

	assert.Equal(t, "text", streamableMessages[1].Kind)
	assert.Equal(t, "assistant", streamableMessages[1].Role)
	assert.Equal(t, "I'm doing well, thank you!", streamableMessages[1].Content)
}

func TestStreamMessages_ToolUseMessage(t *testing.T) {
	toolCall := openai.ToolCall{
		ID:   "call-123",
		Type: openai.ToolTypeFunction,
		Function: openai.FunctionCall{
			Name:      "bash",
			Arguments: `{"command": "ls -la", "timeout": 10}`,
		},
	}

	messages := []openai.ChatCompletionMessage{
		{
			Role:    openai.ChatMessageRoleUser,
			Content: "List the files in the current directory",
		},
		{
			Role:      openai.ChatMessageRoleAssistant,
			Content:   "I'll inspect the directory.",
			ToolCalls: []openai.ToolCall{toolCall},
		},
	}

	rawMessages, err := json.Marshal(messages)
	require.NoError(t, err)

	toolResults := make(map[string]tooltypes.StructuredToolResult)

	streamableMessages, err := StreamMessages(rawMessages, toolResults)

	require.NoError(t, err)
	require.Len(t, streamableMessages, 3)

	assert.Equal(t, "text", streamableMessages[0].Kind)
	assert.Equal(t, "user", streamableMessages[0].Role)
	assert.Equal(t, "List the files in the current directory", streamableMessages[0].Content)

	assert.Equal(t, "text", streamableMessages[1].Kind)
	assert.Equal(t, "assistant", streamableMessages[1].Role)
	assert.Equal(t, "I'll inspect the directory.", streamableMessages[1].Content)

	assert.Equal(t, "tool-use", streamableMessages[2].Kind)
	assert.Equal(t, "assistant", streamableMessages[2].Role)
	assert.Equal(t, "bash", streamableMessages[2].ToolName)
	assert.Equal(t, "call-123", streamableMessages[2].ToolCallID)
	assert.JSONEq(t, `{"command":"ls -la","timeout":10}`, streamableMessages[2].Input)
}

func TestStreamMessages_ToolResultMessage(t *testing.T) {
	messages := []openai.ChatCompletionMessage{
		{
			Role:       openai.ChatMessageRoleTool,
			Content:    "file1.txt\nfile2.txt\n",
			ToolCallID: "call-123",
		},
	}

	rawMessages, err := json.Marshal(messages)
	require.NoError(t, err)

	// Mock structured tool result
	toolResults := map[string]tooltypes.StructuredToolResult{
		"call-123": {
			ToolName: "bash",
			Success:  true,
			Metadata: tooltypes.BashMetadata{
				Command:       "ls -la",
				ExitCode:      0,
				Output:        "file1.txt\nfile2.txt\n",
				ExecutionTime: 100 * time.Millisecond,
			},
		},
	}

	streamableMessages, err := StreamMessages(rawMessages, toolResults)

	require.NoError(t, err)
	assert.Equal(t, 1, len(streamableMessages))

	assert.Equal(t, "tool-result", streamableMessages[0].Kind)
	assert.Equal(t, "assistant", streamableMessages[0].Role) // Tool results show as assistant
	assert.Equal(t, "bash", streamableMessages[0].ToolName)
	assert.Equal(t, "call-123", streamableMessages[0].ToolCallID)
	assert.Contains(t, streamableMessages[0].Content, "file1.txt")
}

func TestStreamMessages_WithReasoningContent(t *testing.T) {
	messages := []openai.ChatCompletionMessage{
		{
			Role:    openai.ChatMessageRoleUser,
			Content: "Think step by step.",
		},
		{
			Role:             openai.ChatMessageRoleAssistant,
			ReasoningContent: "\nfirst reason about the problem",
			Content:          "Final answer",
		},
	}

	rawMessages, err := json.Marshal(messages)
	require.NoError(t, err)

	streamableMessages, err := StreamMessages(rawMessages, map[string]tooltypes.StructuredToolResult{})
	require.NoError(t, err)
	require.Len(t, streamableMessages, 3)

	assert.Equal(t, "text", streamableMessages[0].Kind)
	assert.Equal(t, "user", streamableMessages[0].Role)
	assert.Equal(t, "Think step by step.", streamableMessages[0].Content)

	assert.Equal(t, "thinking", streamableMessages[1].Kind)
	assert.Equal(t, "assistant", streamableMessages[1].Role)
	assert.Equal(t, "first reason about the problem", streamableMessages[1].Content)

	assert.Equal(t, "text", streamableMessages[2].Kind)
	assert.Equal(t, "assistant", streamableMessages[2].Role)
	assert.Equal(t, "Final answer", streamableMessages[2].Content)
}

func TestStreamMessages_ImageOnlyMultiContentMessage(t *testing.T) {
	messages := []openai.ChatCompletionMessage{
		{
			Role: openai.ChatMessageRoleUser,
			MultiContent: []openai.ChatMessagePart{
				{
					Type: openai.ChatMessagePartTypeImageURL,
					ImageURL: &openai.ChatMessageImageURL{
						URL: "data:image/png;base64,aGVsbG8=",
					},
				},
			},
		},
	}

	rawMessages, err := json.Marshal(messages)
	require.NoError(t, err)

	streamableMessages, err := StreamMessages(rawMessages, map[string]tooltypes.StructuredToolResult{})
	require.NoError(t, err)
	require.Len(t, streamableMessages, 1)

	assert.Equal(t, "text", streamableMessages[0].Kind)
	assert.Equal(t, "user", streamableMessages[0].Role)
	assert.Empty(t, streamableMessages[0].Content)
	assert.Contains(t, string(streamableMessages[0].RawItem), `"input_image"`)
}

func TestStreamMessages_EdgeCases(t *testing.T) {
	tests := []struct {
		name           string
		messages       []openai.ChatCompletionMessage
		rawMessages    json.RawMessage
		expectedError  string
		expectedLength int
	}{
		{
			name: "system message skipped",
			messages: []openai.ChatCompletionMessage{
				{Role: openai.ChatMessageRoleSystem, Content: "You are a helpful assistant"},
				{Role: openai.ChatMessageRoleUser, Content: "Hello"},
				{Role: openai.ChatMessageRoleAssistant, Content: "Hi there!"},
			},
			expectedLength: 2, // System message should be skipped
		},
		{
			name:          "invalid JSON",
			rawMessages:   json.RawMessage(`{"invalid": json}`),
			expectedError: "error unmarshaling messages",
		},
	}

	toolResults := make(map[string]tooltypes.StructuredToolResult)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var rawMessages json.RawMessage
			var err error

			if tt.rawMessages != nil {
				rawMessages = tt.rawMessages
			} else {
				rawMessages, err = json.Marshal(tt.messages)
				require.NoError(t, err)
			}

			streamableMessages, err := StreamMessages(rawMessages, toolResults)

			if tt.expectedError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
				assert.Nil(t, streamableMessages)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectedLength, len(streamableMessages))
			}
		})
	}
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
