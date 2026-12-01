package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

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
	thread, err := NewAnthropicThread(llmtypes.Config{
		Model: anthropic.ModelClaudeSonnet4_6,
	})
	require.NoError(t, err)
	messages, err := DeserializeMessages([]byte(`[]`))
	assert.NoError(t, err)
	assert.Equal(t, 0, len(messages))

	rawMessages := `[
    {
      "content": [
        {
          "text": "ls -la",
          "cache_control": {
            "type": "ephemeral"
          },
          "type": "text"
        }
      ],
      "role": "user"
    },
    {
      "content": [
        {
          "text": "I'll list all files in the current directory with detailed information.",
          "citations": [],
          "type": "text"
        },
        {
          "id": "toolu_01Nc9gURS9CrZjCcruQNCcna",
          "input": {
            "command": "ls -la",
            "description": "List all files with detailed information",
            "timeout": 10
          },
          "name": "bash",
          "type": "tool_use"
        }
      ],
      "role": "assistant"
    },
    {
      "content": [
        {
          "tool_use_id": "toolu_01Nc9gURS9CrZjCcruQNCcna",
          "is_error": false,
          "content": [
            {
              "text": "/root/foo/bar",
              "type": "text"
            }
          ],
          "type": "tool_result"
        }
      ],
      "role": "user"
    },
    {
      "content": [],
      "role": "assistant"
    }
  ]`

	messages, err = DeserializeMessages([]byte(rawMessages))
	assert.NoError(t, err)
	thread.messages = messages

	assert.Equal(t, 4, len(messages)) // remove the empty assistant message
	assert.Equal(t, anthropic.MessageParamRoleUser, messages[0].Role)
	assert.Equal(t, "ls -la", messages[0].Content[0].OfText.Text)
	assert.Equal(t, "text", *messages[0].Content[0].GetType())
	assert.Equal(t, "ephemeral", string(messages[0].Content[0].OfText.CacheControl.Type))

	assert.Equal(t, anthropic.MessageParamRoleAssistant, thread.messages[1].Role)
	assert.Equal(t, "I'll list all files in the current directory with detailed information.", thread.messages[1].Content[0].OfText.Text)
	assert.Equal(t, "text", *thread.messages[1].Content[0].GetType())
	assert.Equal(t, "toolu_01Nc9gURS9CrZjCcruQNCcna", thread.messages[1].Content[1].OfToolUse.ID)
	assert.Equal(t, "bash", thread.messages[1].Content[1].OfToolUse.Name)

	input := thread.messages[1].Content[1].OfToolUse.Input.(map[string]any)
	assert.Equal(t, "ls -la", input["command"])
	assert.Equal(t, "List all files with detailed information", input["description"])
	assert.Equal(t, float64(10), input["timeout"])

	assert.Equal(t, anthropic.MessageParamRoleUser, thread.messages[2].Role)
	assert.Equal(t, "toolu_01Nc9gURS9CrZjCcruQNCcna", thread.messages[2].Content[0].OfToolResult.ToolUseID)
	assert.Equal(t, false, thread.messages[2].Content[0].OfToolResult.IsError.Value)
	assert.Equal(t, "/root/foo/bar", thread.messages[2].Content[0].OfToolResult.Content[0].OfText.Text)
	assert.Equal(t, "text", *thread.messages[2].Content[0].OfToolResult.Content[0].GetType())

	assert.Equal(t, anthropic.MessageParamRoleAssistant, thread.messages[3].Role)
	assert.Equal(t, 0, len(thread.messages[3].Content))
}

func TestSaveConversationMessageCleanup(t *testing.T) {
	tests := []struct {
		name             string
		initialMessages  []anthropic.MessageParam
		expectedMessages []anthropic.MessageParam
		description      string
	}{
		{
			name:             "empty messages list",
			initialMessages:  []anthropic.MessageParam{},
			expectedMessages: []anthropic.MessageParam{},
			description:      "should handle empty message list without error",
		},
		{
			name: "remove single empty message at end",
			initialMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
				{
					Role:    anthropic.MessageParamRoleAssistant,
					Content: []anthropic.ContentBlockParamUnion{}, // empty content
				},
			},
			expectedMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
			},
			description: "should remove empty message at the end",
		},
		{
			name: "remove multiple empty messages at end",
			initialMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
				{
					Role:    anthropic.MessageParamRoleAssistant,
					Content: []anthropic.ContentBlockParamUnion{}, // empty content
				},
				{
					Role:    anthropic.MessageParamRoleUser,
					Content: []anthropic.ContentBlockParamUnion{}, // empty content
				},
			},
			expectedMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
			},
			description: "should remove multiple empty messages at the end",
		},
		{
			name: "remove orphaned tool use message at end",
			initialMessages: func() []anthropic.MessageParam {
				// Create messages similar to the existing test pattern
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"id": "tool_123",
								"input": {
									"command": "test"
								},
								"name": "test_tool",
								"type": "tool_use"
							}
						],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				assert.NoError(t, err)
				return messages
			}(),
			expectedMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
			},
			description: "should remove orphaned tool use message at the end",
		},
		{
			name: "remove orphaned tool use message with text message at end",
			initialMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
				{
					Role: anthropic.MessageParamRoleAssistant,
					Content: []anthropic.ContentBlockParamUnion{
						anthropic.NewTextBlock("Hi there"),
						anthropic.NewToolUseBlock("tool_123", "test_tool", "test"),
					},
				},
			},
			expectedMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
			},
			description: "should remove orphaned tool use message with text message at the end",
		},
		{
			name: "preserve valid tool use followed by tool result",
			initialMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"id": "tool_123",
								"input": {
									"command": "test"
								},
								"name": "test_tool",
								"type": "tool_use"
							}
						],
						"role": "assistant"
					},
					{
						"content": [
							{
								"tool_use_id": "tool_123",
								"is_error": false,
								"content": [
									{
										"text": "result",
										"type": "text"
									}
								],
								"type": "tool_result"
							}
						],
						"role": "user"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				assert.NoError(t, err)
				return messages
			}(),
			expectedMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"id": "tool_123",
								"input": {
									"command": "test"
								},
								"name": "test_tool",
								"type": "tool_use"
							}
						],
						"role": "assistant"
					},
					{
						"content": [
							{
								"tool_use_id": "tool_123",
								"is_error": false,
								"content": [
									{
										"text": "result",
										"type": "text"
									}
								],
								"type": "tool_result"
							}
						],
						"role": "user"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				assert.NoError(t, err)
				return messages
			}(),
			description: "should preserve valid tool use when followed by tool result",
		},
		{
			name: "strip empty textblock but keep thinking content",
			initialMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"text": "",
								"type": "text"
							},
							{
								"thinking": "The user is asking for a simple arithmetic calculation. 2+2 equals 4.",
								"type": "thinking"
							}
						],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				require.NoError(t, err)
				return messages
			}(),
			expectedMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"thinking": "The user is asking for a simple arithmetic calculation. 2+2 equals 4.",
								"type": "thinking"
							}
						],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				require.NoError(t, err)
				return messages
			}(),
			description: "should drop only the empty textblock and keep the thinking content",
		},
		{
			name: "remove empty thinking block only",
			initialMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"thinking": "",
								"type": "thinking"
							}
						],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				require.NoError(t, err)
				return messages
			}(),
			expectedMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
			},
			description: "should remove message with only empty thinking block",
		},
		{
			name: "remove whitespace-only thinking block",
			initialMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"thinking": "   \n\t  ",
								"type": "thinking"
							}
						],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				require.NoError(t, err)
				return messages
			}(),
			expectedMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
			},
			description: "should remove message with only whitespace thinking block",
		},
		{
			name: "strip empty thinking block but keep valid text",
			initialMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"text": "Hi there!",
								"type": "text"
							},
							{
								"thinking": "",
								"type": "thinking"
							}
						],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				require.NoError(t, err)
				return messages
			}(),
			expectedMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"text": "Hi there!",
								"type": "text"
							}
						],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				require.NoError(t, err)
				return messages
			}(),
			description: "should drop only the empty thinking block and keep the assistant text",
		},
		{
			name: "preserve message with valid thinking block",
			initialMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"text": "Hi there!",
								"type": "text"
							},
							{
								"thinking": "The user is greeting me, I should respond politely.",
								"type": "thinking"
							}
						],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				require.NoError(t, err)
				return messages
			}(),
			expectedMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"text": "Hi there!",
								"type": "text"
							},
							{
								"thinking": "The user is greeting me, I should respond politely.",
								"type": "thinking"
							}
						],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				require.NoError(t, err)
				return messages
			}(),
			description: "should preserve message with valid thinking block",
		},
		{
			name: "complex cleanup scenario",
			initialMessages: func() []anthropic.MessageParam {
				rawMessages := `[
					{
						"content": [
							{
								"text": "Hello",
								"type": "text"
							}
						],
						"role": "user"
					},
					{
						"content": [
							{
								"text": "Valid response",
								"type": "text"
							}
						],
						"role": "assistant"
					},
					{
						"content": [
							{
								"id": "tool_orphaned",
								"input": {
									"command": "orphaned"
								},
								"name": "test_tool",
								"type": "tool_use"
							}
						],
						"role": "assistant"
					},
					{
						"content": [],
						"role": "user"
					},
					{
						"content": [],
						"role": "assistant"
					}
				]`
				messages, err := DeserializeMessages([]byte(rawMessages))
				assert.NoError(t, err)
				return messages
			}(),
			expectedMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
				{
					Role: anthropic.MessageParamRoleAssistant,
					Content: []anthropic.ContentBlockParamUnion{
						anthropic.NewTextBlock("Valid response"),
					},
				},
			},
			description: "should remove multiple types of invalid messages from the end",
		},
		{
			name: "preserve valid messages only",
			initialMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
				{
					Role: anthropic.MessageParamRoleAssistant,
					Content: []anthropic.ContentBlockParamUnion{
						anthropic.NewTextBlock("Hi there!"),
					},
				},
			},
			expectedMessages: []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("Hello")),
				{
					Role: anthropic.MessageParamRoleAssistant,
					Content: []anthropic.ContentBlockParamUnion{
						anthropic.NewTextBlock("Hi there!"),
					},
				},
			},
			description: "should preserve all valid messages without modification",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a thread without persistence to avoid store issues
			thread, err := NewAnthropicThread(llmtypes.Config{
				Model: anthropic.ModelClaudeSonnet4_6,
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
					assert.Fail(t, fmt.Sprintf("Expected message %d missing in test: %s", i, tt.description))
					continue
				}

				actualMsg := thread.messages[i]
				assert.Equal(t, expectedMsg.Role, actualMsg.Role,
					"Role mismatch at message %d for test: %s", i, tt.description)
				assert.Equal(t, len(expectedMsg.Content), len(actualMsg.Content),
					"Content length mismatch at message %d for test: %s", i, tt.description)

				// Compare content blocks - focus on key properties
				for j, expectedContent := range expectedMsg.Content {
					if j >= len(actualMsg.Content) {
						assert.Fail(t, fmt.Sprintf("Expected content block %d missing at message %d for test: %s",
							j, i, tt.description))
						continue
					}

					actualContent := actualMsg.Content[j]

					// Compare text content if it's a text block
					if expectedContent.OfText != nil && actualContent.OfText != nil {
						assert.Equal(t, expectedContent.OfText.Text, actualContent.OfText.Text,
							"Text content mismatch at message %d, content %d for test: %s", i, j, tt.description)
					}

					// Compare tool use if it's a tool use block
					if expectedContent.OfToolUse != nil && actualContent.OfToolUse != nil {
						assert.Equal(t, expectedContent.OfToolUse.ID, actualContent.OfToolUse.ID,
							"Tool use ID mismatch at message %d, content %d for test: %s", i, j, tt.description)
						assert.Equal(t, expectedContent.OfToolUse.Name, actualContent.OfToolUse.Name,
							"Tool use name mismatch at message %d, content %d for test: %s", i, j, tt.description)
					}

					// Compare tool result if it's a tool result block
					if expectedContent.OfToolResult != nil && actualContent.OfToolResult != nil {
						assert.Equal(t, expectedContent.OfToolResult.ToolUseID, actualContent.OfToolResult.ToolUseID,
							"Tool result ID mismatch at message %d, content %d for test: %s", i, j, tt.description)
					}
				}
			}
		})
	}
}

func TestSaveConversationPreservesProviderNeutralMetadata(t *testing.T) {
	thread, err := NewAnthropicThread(llmtypes.Config{Model: anthropic.ModelClaudeSonnet4_6})
	require.NoError(t, err)
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	thread.SetState(tools.NewBasicState(context.Background()))
	metadata := conversations.AddSlashCommandDisplay(nil, "expanded recipe prompt", "/init focus", "init")
	for key, value := range metadata {
		thread.SetMetadataValue(key, value)
	}
	thread.messages = []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("expanded recipe prompt"))}

	err = thread.SaveConversation(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, store.SavedRecords)

	savedMetadata := store.SavedRecords[len(store.SavedRecords)-1].Metadata
	assert.Contains(t, savedMetadata, conversations.MessageDisplayMetadataKey)
	assert.Equal(t, anthropic.ModelClaudeSonnet4_6, savedMetadata["model"])
	snapshot, ok, err := conversations.ConfigSnapshotFromMetadata(savedMetadata)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "anthropic", snapshot.Provider)
	assert.Equal(t, anthropic.ModelClaudeSonnet4_6, snapshot.Model)
	assert.Equal(t, "medium", snapshot.ReasoningEffort)
	assert.Equal(t, "/init focus", store.SavedRecords[len(store.SavedRecords)-1].Summary)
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
	thread, err := NewAnthropicThread(llmtypes.Config{Model: anthropic.ModelClaudeSonnet4_6})
	require.NoError(t, err)
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	thread.ConversationID = "parent-conversation"
	thread.Usage.InputTokens = 10
	thread.Usage.OutputTokens = 5
	thread.Usage.CurrentContextWindow = 123
	thread.Usage.MaxContextWindow = 456
	thread.Usage.ContextBreakdown = &llmtypes.ContextBreakdown{TotalTokens: 123}
	thread.messages = []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("implement context inheritance")),
		{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewThinkingBlock("thinking-signature", "I should delegate this investigation."),
				anthropic.NewTextBlock("I will inspect the implementation."),
				anthropic.NewToolUseBlock("call-subagent", map[string]any{"task": "inspect"}, "subagent"),
			},
		},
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
	thread, err := NewAnthropicThread(llmtypes.Config{Model: anthropic.ModelClaudeSonnet4_6})
	require.NoError(t, err)
	thread.Store = &MockConversationStore{}
	thread.Persisted = true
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
	thread, err := NewAnthropicThread(llmtypes.Config{Model: anthropic.ModelClaudeSonnet4_6})
	require.NoError(t, err)
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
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

func TestExtractMessages(t *testing.T) {
	// Test basic message extraction
	rawMessages := `[
		{
			"content": [
				{
					"text": "Hello there!",
					"type": "text"
				}
			],
			"role": "user"
		},
		{
			"content": [
				{
					"text": "Hi! How can I help you today?",
					"type": "text"
				}
			],
			"role": "assistant"
		}
	]`

	messages, err := ExtractMessages([]byte(rawMessages), nil)
	assert.NoError(t, err)
	assert.Len(t, messages, 2)

	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "Hello there!", messages[0].Content)

	assert.Equal(t, "assistant", messages[1].Role)
	assert.Equal(t, "Hi! How can I help you today?", messages[1].Content)
}

func TestExtractMessagesWithImageOnlyMessage(t *testing.T) {
	messages := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewImageBlock(anthropic.Base64ImageSourceParam{
			MediaType: anthropic.Base64ImageSourceMediaTypeImagePNG,
			Data:      "aGVsbG8=",
		})),
	}
	rawMessages, err := json.Marshal(messages)
	require.NoError(t, err)

	extracted, err := ExtractMessages(rawMessages, nil)
	require.NoError(t, err)
	require.Len(t, extracted, 1)
	assert.Equal(t, "user", extracted[0].Role)
	assert.Equal(t, "Inline image input (image/png).", extracted[0].Content)
}

func TestExtractMessagesWithToolUse(t *testing.T) {
	// Test with tool use and tool result
	rawMessages := `[
		{
			"content": [
				{
					"text": "List the files in the current directory",
					"type": "text"
				}
			],
			"role": "user"
		},
		{
			"content": [
				{
					"text": "I'll list the files for you.",
					"type": "text"
				},
				{
					"id": "toolu_123",
					"input": {
						"command": "ls -la",
						"description": "List files"
					},
					"name": "bash",
					"type": "tool_use"
				}
			],
			"role": "assistant"
		},
		{
			"content": [
				{
					"tool_use_id": "toolu_123",
					"is_error": false,
					"content": [
						{
							"text": "file1.txt\nfile2.txt\nREADME.md",
							"type": "text"
						}
					],
					"type": "tool_result"
				}
			],
			"role": "user"
		},
		{
			"content": [
				{
					"text": "Here are the files in your directory: file1.txt, file2.txt, README.md",
					"type": "text"
				}
			],
			"role": "assistant"
		}
	]`

	messages, err := ExtractMessages([]byte(rawMessages), nil)
	assert.NoError(t, err)
	assert.Len(t, messages, 5) // user + assistant text + tool use + tool result + assistant final

	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "List the files in the current directory", messages[0].Content)

	assert.Equal(t, "assistant", messages[1].Role)
	assert.Equal(t, "I'll list the files for you.", messages[1].Content)

	assert.Equal(t, "assistant", messages[2].Role)
	assert.Contains(t, messages[2].Content, "🔧 Using tool: bash")
	assert.Contains(t, messages[2].Content, "ls -la")

	assert.Equal(t, "assistant", messages[3].Role)
	assert.Contains(t, messages[3].Content, "🔄 Tool result:")
	assert.Contains(t, messages[3].Content, "file1.txt\nfile2.txt\nREADME.md")

	assert.Equal(t, "assistant", messages[4].Role)
	assert.Equal(t, "Here are the files in your directory: file1.txt, file2.txt, README.md", messages[4].Content)
}

func TestExtractMessagesWithMultipleToolResults(t *testing.T) {
	// Test with multiple tool calls and results
	rawMessages := `[
		{
			"content": [
				{
					"text": "Get me the weather and time",
					"type": "text"
				}
			],
			"role": "user"
		},
		{
			"content": [
				{
					"text": "I'll get both the weather and time for you.",
					"type": "text"
				},
				{
					"id": "toolu_weather",
					"input": {
						"location": "NYC"
					},
					"name": "get_weather",
					"type": "tool_use"
				},
				{
					"id": "toolu_time",
					"input": {},
					"name": "get_time",
					"type": "tool_use"
				}
			],
			"role": "assistant"
		},
		{
			"content": [
				{
					"tool_use_id": "toolu_weather",
					"is_error": false,
					"content": [
						{
							"text": "Weather: 75°F, cloudy",
							"type": "text"
						}
					],
					"type": "tool_result"
				}
			],
			"role": "user"
		},
		{
			"content": [
				{
					"tool_use_id": "toolu_time",
					"is_error": false,
					"content": [
						{
							"text": "Current time: 2:30 PM",
							"type": "text"
						}
					],
					"type": "tool_result"
				}
			],
			"role": "user"
		},
		{
			"content": [
				{
					"text": "Here's the information: It's 75°F and cloudy, and the time is 2:30 PM.",
					"type": "text"
				}
			],
			"role": "assistant"
		}
	]`

	toolResults := map[string]tooltypes.StructuredToolResult{
		"toolu_weather": {
			ToolName:  "get_weather",
			Success:   true,
			Timestamp: time.Now(),
			Metadata:  nil,
		},
		"toolu_time": {
			ToolName:  "get_time",
			Success:   true,
			Timestamp: time.Now(),
			Metadata:  nil,
		},
	}

	messages, err := ExtractMessages([]byte(rawMessages), toolResults)
	assert.NoError(t, err)
	assert.Len(t, messages, 7) // user + assistant text + weather tool use + time tool use + weather result + time result + assistant final

	// Check weather tool result uses CLI rendering
	weatherToolResult := messages[4]
	assert.Equal(t, "assistant", weatherToolResult.Role)
	assert.Contains(t, weatherToolResult.Content, "get_weather")

	// Check time tool result uses CLI rendering
	timeToolResult := messages[5]
	assert.Equal(t, "assistant", timeToolResult.Role)
	assert.Contains(t, timeToolResult.Content, "get_time")
}

func TestExtractMessagesWithThinking(t *testing.T) {
	// Test with thinking content
	rawMessages := `[
		{
			"content": [
				{
					"text": "What is 2+2?",
					"type": "text"
				}
			],
			"role": "user"
		},
		{
			"content": [
				{
					"thinking": "The user is asking for a simple arithmetic calculation. 2+2 equals 4.",
					"type": "thinking"
				},
				{
					"text": "2+2 equals 4.",
					"type": "text"
				}
			],
			"role": "assistant"
		}
	]`

	messages, err := ExtractMessages([]byte(rawMessages), nil)
	assert.NoError(t, err)
	assert.Len(t, messages, 3) // user + thinking + assistant text

	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "What is 2+2?", messages[0].Content)

	assert.Equal(t, "assistant", messages[1].Role)
	assert.Contains(t, messages[1].Content, "💭 Thinking:")
	assert.Contains(t, messages[1].Content, "The user is asking for a simple arithmetic calculation. 2+2 equals 4.")

	assert.Equal(t, "assistant", messages[2].Role)
	assert.Equal(t, "2+2 equals 4.", messages[2].Content)
}

func TestExtractMessagesWithThinkingLeadingNewlines(t *testing.T) {
	// Test with thinking content that has leading newlines
	rawMessages := `[
		{
			"content": [
				{
					"text": "What is 2+2?",
					"type": "text"
				}
			],
			"role": "user"
		},
		{
			"content": [
				{
					"thinking": "\n\nThe user is asking for a simple arithmetic calculation. 2+2 equals 4.",
					"type": "thinking"
				},
				{
					"text": "2+2 equals 4.",
					"type": "text"
				}
			],
			"role": "assistant"
		}
	]`

	messages, err := ExtractMessages([]byte(rawMessages), nil)
	assert.NoError(t, err)
	assert.Len(t, messages, 3) // user + thinking + assistant text

	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "What is 2+2?", messages[0].Content)

	// Check thinking message - should NOT have leading newlines
	assert.Equal(t, "assistant", messages[1].Role)
	assert.Equal(t, "💭 Thinking: The user is asking for a simple arithmetic calculation. 2+2 equals 4.", messages[1].Content)
	// Verify no leading newlines in the thinking content
	assert.NotContains(t, messages[1].Content, "💭 Thinking: \n")

	assert.Equal(t, "assistant", messages[2].Role)
	assert.Equal(t, "2+2 equals 4.", messages[2].Content)
}

func TestIsEmptyContentBlock(t *testing.T) {
	tests := []struct {
		name        string
		message     anthropic.MessageParam
		expected    bool
		description string
	}{
		{
			name: "message with empty text block",
			message: anthropic.MessageParam{
				Role: anthropic.MessageParamRoleAssistant,
				Content: []anthropic.ContentBlockParamUnion{
					anthropic.NewTextBlock(""),
				},
			},
			expected:    true,
			description: "should detect empty text block",
		},
		{
			name: "message with whitespace-only text block",
			message: anthropic.MessageParam{
				Role: anthropic.MessageParamRoleAssistant,
				Content: []anthropic.ContentBlockParamUnion{
					anthropic.NewTextBlock("   \n\t  "),
				},
			},
			expected:    true,
			description: "should detect whitespace-only text block",
		},

		{
			name: "message with empty thinking block",
			message: func() anthropic.MessageParam {
				rawMessage := `{
					"content": [
						{
							"thinking": "",
							"type": "thinking"
						}
					],
					"role": "assistant"
				}`
				var msg anthropic.MessageParam
				err := msg.UnmarshalJSON([]byte(rawMessage))
				require.NoError(t, err)
				return msg
			}(),
			expected:    true,
			description: "should detect empty thinking block",
		},
		{
			name: "message with whitespace-only thinking block",
			message: func() anthropic.MessageParam {
				rawMessage := `{
					"content": [
						{
							"thinking": "   \n\t  ",
							"type": "thinking"
						}
					],
					"role": "assistant"
				}`
				var msg anthropic.MessageParam
				err := msg.UnmarshalJSON([]byte(rawMessage))
				require.NoError(t, err)
				return msg
			}(),
			expected:    true,
			description: "should detect whitespace-only thinking block",
		},
		{
			name: "message with valid thinking block",
			message: func() anthropic.MessageParam {
				rawMessage := `{
					"content": [
						{
							"thinking": "I need to think about this problem...",
							"type": "thinking"
						}
					],
					"role": "assistant"
				}`
				var msg anthropic.MessageParam
				err := msg.UnmarshalJSON([]byte(rawMessage))
				require.NoError(t, err)
				return msg
			}(),
			expected:    false,
			description: "should not detect valid thinking block as empty",
		},
		{
			name: "message with empty text and valid thinking block",
			message: func() anthropic.MessageParam {
				rawMessage := `{
					"content": [
						{
							"text": "",
							"type": "text"
						},
						{
							"thinking": "Let me consider this...",
							"type": "thinking"
						}
					],
					"role": "assistant"
				}`
				var msg anthropic.MessageParam
				err := msg.UnmarshalJSON([]byte(rawMessage))
				require.NoError(t, err)
				return msg
			}(),
			expected:    true,
			description: "should detect empty text block even with valid thinking block",
		},
		{
			name: "message with valid text and empty thinking block",
			message: func() anthropic.MessageParam {
				rawMessage := `{
					"content": [
						{
							"text": "Here is my response",
							"type": "text"
						},
						{
							"thinking": "",
							"type": "thinking"
						}
					],
					"role": "assistant"
				}`
				var msg anthropic.MessageParam
				err := msg.UnmarshalJSON([]byte(rawMessage))
				require.NoError(t, err)
				return msg
			}(),
			expected:    true,
			description: "should detect empty thinking block even with valid text block",
		},

		{
			name: "message with tool use block only",
			message: anthropic.MessageParam{
				Role: anthropic.MessageParamRoleAssistant,
				Content: []anthropic.ContentBlockParamUnion{
					anthropic.NewToolUseBlock("tool_123", "test_tool", "test"),
				},
			},
			expected:    false,
			description: "should not detect tool use block as empty",
		},
		{
			name: "message with signature-only thinking block",
			message: anthropic.MessageParam{
				Role: anthropic.MessageParamRoleAssistant,
				Content: []anthropic.ContentBlockParamUnion{
					{OfThinking: &anthropic.ThinkingBlockParam{Thinking: "", Signature: "CAIS4gMKhwEIEBgCKkD2CjQ"}},
				},
			},
			expected:    false,
			description: "should treat signature-only thinking block as meaningful content",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := slices.ContainsFunc(tt.message.Content, isEmptyContentBlock)
			assert.Equal(t, tt.expected, result, tt.description)
		})
	}
}

// Adaptive thinking models emit signature-only thinking blocks.
func TestCleanupPreservesAdaptiveThinkingFinalAnswer(t *testing.T) {
	thread, err := NewAnthropicThread(llmtypes.Config{Model: anthropic.ModelClaudeOpus5})
	require.NoError(t, err)

	thread.messages = []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("do the thing")),
		{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				{OfThinking: &anthropic.ThinkingBlockParam{Thinking: "", Signature: "CAIS4gMKhwEIEBgCKkD2CjQ"}},
				anthropic.NewTextBlock("Here is my final answer."),
			},
		},
	}

	thread.cleanupOrphanedMessages()

	require.Len(t, thread.messages, 2, "final assistant answer must survive cleanup")
	require.Len(t, thread.messages[1].Content, 2, "signature-only thinking block must be retained")
	assert.Equal(t, "Here is my final answer.", thread.messages[1].Content[1].OfText.Text)
}

func TestCleanupDoesNotMutateInputSlice(t *testing.T) {
	messages := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("hello")),
		{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewTextBlock("Hi there!"),
				anthropic.NewTextBlock(""),
			},
		},
	}

	cleaned := cleanedAnthropicMessages(messages)

	require.Len(t, cleaned, 2)
	assert.Len(t, cleaned[1].Content, 1, "empty text block should be stripped from the copy")
	assert.Len(t, messages[1].Content, 2, "input messages must not be mutated")
}

func TestStreamMessages_SimpleTextMessage(t *testing.T) {
	messages := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("Hello, how are you?")),
		{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewTextBlock("I'm doing well, thank you!"),
			},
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

func TestStreamMessages_ImageOnlyMessage(t *testing.T) {
	messages := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewImageBlock(anthropic.Base64ImageSourceParam{
			MediaType: anthropic.Base64ImageSourceMediaTypeImagePNG,
			Data:      "aGVsbG8=",
		})),
	}

	rawMessages, err := json.Marshal(messages)
	require.NoError(t, err)

	streamableMessages, err := StreamMessages(rawMessages, map[string]tooltypes.StructuredToolResult{})
	require.NoError(t, err)
	require.Len(t, streamableMessages, 1)

	assert.Equal(t, "text", streamableMessages[0].Kind)
	assert.Equal(t, "user", streamableMessages[0].Role)
	assert.Equal(t, "Inline image input (image/png).", streamableMessages[0].Content)
	assert.JSONEq(t, `{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]}`, string(streamableMessages[0].RawItem))
}

func TestStreamMessages_ThinkingMessage(t *testing.T) {
	messages := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("What is 2+2?")),
		{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewThinkingBlock("thinking", "Let me think about this simple arithmetic problem. 2 + 2 = 4."),
				anthropic.NewTextBlock("2 + 2 = 4"),
			},
		},
	}

	rawMessages, err := json.Marshal(messages)
	require.NoError(t, err)

	toolResults := make(map[string]tooltypes.StructuredToolResult)

	streamableMessages, err := StreamMessages(rawMessages, toolResults)

	require.NoError(t, err)
	assert.Equal(t, 3, len(streamableMessages))

	assert.Equal(t, "text", streamableMessages[0].Kind)
	assert.Equal(t, "user", streamableMessages[0].Role)
	assert.Equal(t, "What is 2+2?", streamableMessages[0].Content)

	assert.Equal(t, "thinking", streamableMessages[1].Kind)
	assert.Equal(t, "assistant", streamableMessages[1].Role)
	assert.Contains(t, streamableMessages[1].Content, "Let me think")

	// Check assistant response
	assert.Equal(t, "text", streamableMessages[2].Kind)
	assert.Equal(t, "assistant", streamableMessages[2].Role)
	assert.Equal(t, "2 + 2 = 4", streamableMessages[2].Content)
}

func TestStreamMessages_ToolUseMessage(t *testing.T) {
	messages := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("List the files in the current directory")),
		{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewToolUseBlock("call-123", map[string]any{
					"command":     "ls -la",
					"description": "List all files in current directory",
					"timeout":     10,
				}, "bash"),
			},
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
	assert.Equal(t, "List the files in the current directory", streamableMessages[0].Content)

	assert.Equal(t, "tool-use", streamableMessages[1].Kind)
	assert.Equal(t, "assistant", streamableMessages[1].Role)
	assert.Equal(t, "bash", streamableMessages[1].ToolName)
	assert.Equal(t, "call-123", streamableMessages[1].ToolCallID)
	assert.Contains(t, streamableMessages[1].Input, "command")
}

func TestStreamMessages_ToolResultMessage(t *testing.T) {
	messages := []anthropic.MessageParam{
		{
			Role: anthropic.MessageParamRoleUser,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewToolResultBlock("call-123", "file1.txt\nfile2.txt\n", false),
			},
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
	assert.Equal(t, "user", streamableMessages[0].Role)
	assert.Equal(t, "bash", streamableMessages[0].ToolName)
	assert.Equal(t, "call-123", streamableMessages[0].ToolCallID)
	assert.Contains(t, streamableMessages[0].Content, "file1.txt")
}

func TestStreamMessages_ComplexConversation(t *testing.T) {
	messages := []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("Run a command to check the date")),
		{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewThinkingBlock("thinking", "The user wants me to run a command to check the date. I should use the bash tool."),
				anthropic.NewTextBlock("I'll check the current date for you."),
				anthropic.NewToolUseBlock("call-456", map[string]any{
					"command": "date",
					"timeout": 10,
				}, "bash"),
			},
		},
		{
			Role: anthropic.MessageParamRoleUser,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewToolResultBlock("call-456", "Fri Sep 12 15:30:45 UTC 2025", false),
			},
		},
		{
			Role: anthropic.MessageParamRoleAssistant,
			Content: []anthropic.ContentBlockParamUnion{
				anthropic.NewTextBlock("The current date is Friday, September 12, 2025 at 15:30:45 UTC."),
			},
		},
	}

	rawMessages, err := json.Marshal(messages)
	require.NoError(t, err)

	// Mock structured tool result
	toolResults := map[string]tooltypes.StructuredToolResult{
		"call-456": {
			ToolName: "bash",
			Success:  true,
			Metadata: tooltypes.BashMetadata{
				Command:       "date",
				ExitCode:      0,
				Output:        "Fri Sep 12 15:30:45 UTC 2025",
				ExecutionTime: 50 * time.Millisecond,
			},
		},
	}

	streamableMessages, err := StreamMessages(rawMessages, toolResults)

	require.NoError(t, err)
	assert.Equal(t, 6, len(streamableMessages))

	assert.Equal(t, "text", streamableMessages[0].Kind)
	assert.Equal(t, "user", streamableMessages[0].Role)
	assert.Equal(t, "Run a command to check the date", streamableMessages[0].Content)

	assert.Equal(t, "thinking", streamableMessages[1].Kind)
	assert.Equal(t, "assistant", streamableMessages[1].Role)
	assert.Contains(t, streamableMessages[1].Content, "bash tool")

	assert.Equal(t, "text", streamableMessages[2].Kind)
	assert.Equal(t, "assistant", streamableMessages[2].Role)
	assert.Equal(t, "I'll check the current date for you.", streamableMessages[2].Content)

	assert.Equal(t, "tool-use", streamableMessages[3].Kind)
	assert.Equal(t, "assistant", streamableMessages[3].Role)
	assert.Equal(t, "bash", streamableMessages[3].ToolName)
	assert.Equal(t, "call-456", streamableMessages[3].ToolCallID)

	assert.Equal(t, "tool-result", streamableMessages[4].Kind)
	assert.Equal(t, "user", streamableMessages[4].Role)
	assert.Equal(t, "bash", streamableMessages[4].ToolName)
	assert.Equal(t, "call-456", streamableMessages[4].ToolCallID)
	assert.Contains(t, streamableMessages[4].Content, "Fri Sep 12")

	assert.Equal(t, "text", streamableMessages[5].Kind)
	assert.Equal(t, "assistant", streamableMessages[5].Role)
	assert.Contains(t, streamableMessages[5].Content, "Friday, September 12")
}

func TestStreamMessages_EdgeCases(t *testing.T) {
	tests := []struct {
		name           string
		rawMessages    json.RawMessage
		expectedError  string
		expectedLength int
	}{
		{
			name:           "invalid JSON",
			rawMessages:    json.RawMessage(`{"invalid": json}`),
			expectedError:  "failed to deserialize anthropic messages",
			expectedLength: 0,
		},
		{
			name:           "empty messages",
			rawMessages:    func() json.RawMessage { data, _ := json.Marshal([]anthropic.MessageParam{}); return data }(),
			expectedLength: 0,
		},
	}

	toolResults := make(map[string]tooltypes.StructuredToolResult)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			streamableMessages, err := StreamMessages(tt.rawMessages, toolResults)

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
