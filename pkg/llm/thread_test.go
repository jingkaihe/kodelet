package llm

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/tools"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/sashabaranov/go-openai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Live API tests require explicit opt-in, not just ambient credentials.
func requireAnthropicIntegration(t *testing.T) {
	t.Helper()
	if os.Getenv("KODELET_ANTHROPIC_INTEGRATION_TESTS") != "1" {
		t.Skip("set KODELET_ANTHROPIC_INTEGRATION_TESTS=1 to run live Anthropic API tests")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY environment variable not set")
	}
}

func TestExtensionMessageDisplayHistory(t *testing.T) {
	for _, provider := range []string{"anthropic", "google", "openai", "openai-responses"} {
		for _, state := range []string{"snapshot", "saved", "compacted"} {
			t.Run(provider+"/"+state, func(t *testing.T) {
				item := func(text string) json.RawMessage {
					message := map[string]any{"role": "user"}
					switch provider {
					case "anthropic":
						message["content"] = []map[string]string{{"type": "text", "text": text}}
					case "google":
						message["parts"] = []map[string]string{{"text": text}}
					case "openai":
						message["content"] = text
					case "openai-responses":
						message["type"], message["content"] = "message", text
					}
					encoded, err := json.Marshal(message)
					require.NoError(t, err)
					return encoded
				}
				// Empty user items still consume an ordinal even when a renderer drops them.
				archive := []json.RawMessage{item(""), item("same words"), item("visible notice"), item("same words")}
				tail := []json.RawMessage{item("hidden reminder"), item("visible tail"), item("same words")}
				raw, err := json.Marshal(append(archive, tail...))
				require.NoError(t, err)
				record := convtypes.ConversationRecord{
					Provider: provider, RawMessages: raw,
					Metadata: map[string]any{convtypes.ExtensionMessagesMetadataKey: map[string]convtypes.ExtensionMessageMetadata{
						"1": {ExtensionID: "reminders", Visibility: "hidden"},
						"2": {ExtensionID: "reminders", Visibility: "visible"},
						"4": {ExtensionID: "reminders", Visibility: "hidden"},
						"5": {ExtensionID: "reminders", Visibility: "visible"},
					}},
				}
				if state == "compacted" {
					archived, err := json.Marshal(archive)
					require.NoError(t, err)
					record.CompactionHistory = &convtypes.CompactionHistory{
						ActiveDisplayStart: 1,
						Segments: []convtypes.CompactedSegment{{
							RawMessages: archived,
							Marker:      llmtypes.CompactionMarker{ID: "checkpoint", Method: "api"},
						}},
					}
					record.RawMessages, err = json.Marshal(append([]json.RawMessage{item("bootstrap")}, tail...))
					require.NoError(t, err)
				}
				if state != "snapshot" {
					encoded, err := json.Marshal(record)
					require.NoError(t, err)
					require.NoError(t, json.Unmarshal(encoded, &record))
				}
				before, err := json.Marshal(record)
				require.NoError(t, err)
				entries, err := ExtractConversationRecordEntries(record)
				require.NoError(t, err)
				var texts []string
				for _, entry := range entries {
					if entry.Kind == "text" && strings.TrimSpace(entry.Content) != "" {
						texts = append(texts, entry.Content)
						if entry.Content == "visible notice" || entry.Content == "visible tail" {
							assert.Equal(t, "reminders", entry.ExtensionID)
						} else {
							assert.Empty(t, entry.ExtensionID)
						}
					}
					if entry.Compaction != nil {
						assert.Equal(t, "checkpoint", entry.Compaction.ID)
					}
				}
				assert.Equal(t, []string{"visible notice", "same words", "visible tail", "same words"}, texts)
				messages, err := ExtractConversationRecordMessages(record)
				require.NoError(t, err)
				var humanTexts []string
				var extensionTexts []string
				for _, message := range messages {
					assert.NotContains(t, message.Content, "hidden reminder")
					if message.Role == "user" && message.Content != "" {
						humanTexts = append(humanTexts, message.Content)
					}
					if message.Role == "extension" {
						extensionTexts = append(extensionTexts, message.Content)
					}
				}
				assert.Equal(t, []string{"same words", "same words"}, humanTexts)
				assert.Equal(t, []string{"Extension: reminders\n\nvisible notice", "Extension: reminders\n\nvisible tail"}, extensionTexts)
				markdown, err := RenderConversationRecordMarkdown(record, ConversationMarkdownOptions{})
				require.NoError(t, err)
				assert.NotContains(t, markdown, "hidden reminder")
				assert.Contains(t, markdown, "Extension: `reminders`")
				after, err := json.Marshal(record)
				require.NoError(t, err)
				assert.Equal(t, before, after, "display must not modify raw model input, archive or metadata")
			})
		}
	}
}

func TestExtractConversationRecordEntriesCompaction(t *testing.T) {
	record := convtypes.ConversationRecord{
		Provider: "openai",
		Metadata: map[string]any{"api_mode": "responses"},
		RawMessages: json.RawMessage(`[
			{"type":"message","role":"user","content":"latest summary"},
			{"type":"message","role":"user","content":"third question"}
		]`),
		CompactionHistory: &convtypes.CompactionHistory{
			ActiveDisplayStart: 1,
			Segments: []convtypes.CompactedSegment{
				{
					RawMessages: json.RawMessage(`[{"type":"message","role":"user","content":"first question"},{"type":"message","role":"assistant","content":"first answer"}]`),
					Marker:      llmtypes.CompactionMarker{ID: "one", Method: "api"},
				},
				{
					RawMessages: json.RawMessage(`[{"type":"message","role":"user","content":"second question"}]`),
					Marker:      llmtypes.CompactionMarker{ID: "two", Method: "summary", Summary: "latest summary"},
				},
			},
		},
	}
	before := append(json.RawMessage(nil), record.RawMessages...)
	entries, err := ExtractConversationRecordEntries(record)
	require.NoError(t, err)
	require.Len(t, entries, 6)
	assert.Equal(t, "first question", entries[0].Content)
	assert.Equal(t, "first answer", entries[1].Content)
	assert.Equal(t, "context-compacted", entries[2].Kind)
	assert.Empty(t, entries[2].Compaction.Summary)
	assert.Equal(t, "second question", entries[3].Content)
	assert.Equal(t, "latest summary", entries[4].Compaction.Summary)
	assert.Equal(t, "third question", entries[5].Content)
	assert.Equal(t, before, record.RawMessages, "display projection must not modify inference input")
	markdown, err := RenderConversationRecordMarkdown(record, ConversationMarkdownOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(markdown, "Context compacted"))
	assert.Equal(t, 1, strings.Count(markdown, "latest summary"))
	assert.Contains(t, markdown, "<summary>Context compacted</summary>")
	messages, err := ExtractConversationRecordMessages(record)
	require.NoError(t, err)
	require.Len(t, messages, 6)
	assert.Equal(t, "Context compacted", messages[2].Content)
	assert.Equal(t, "Context compacted\n\nlatest summary", messages[4].Content)

	record.CompactionHistory.ActiveDisplayStart = 100
	_, err = ExtractConversationRecordEntries(record)
	require.ErrorContains(t, err, "invalid compaction display boundary")
}

func TestCompactedExportsPreserveProviderRendering(t *testing.T) {
	for _, tt := range []struct {
		name     string
		provider string
		raw      json.RawMessage
	}{
		{
			name: "chat completions image", provider: "openai",
			raw: json.RawMessage(`[{"role":"user","content":[
				{"type":"text","text":"inspect this"},
				{"type":"image_url","image_url":{"url":"https://example.com/image.png"}}
			]}]`),
		},
		{
			name: "anthropic tool result", provider: "anthropic",
			raw: json.RawMessage(`[
				{"role":"assistant","content":[{"type":"tool_use","id":"call","name":"bash","input":{"command":"pwd"}}]},
				{"role":"user","content":[{"type":"tool_result","tool_use_id":"call","content":"/workspace"}]}
			]`),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			baseline, err := ExtractConversationRecordMessages(convtypes.ConversationRecord{
				Provider: tt.provider, RawMessages: tt.raw,
			})
			require.NoError(t, err)
			require.NotEmpty(t, baseline)
			var active []json.RawMessage
			require.NoError(t, json.Unmarshal(tt.raw, &active))
			active = append([]json.RawMessage{json.RawMessage(`{"role":"user","content":"hidden replacement"}`)}, active...)
			raw, err := json.Marshal(active)
			require.NoError(t, err)
			record := convtypes.ConversationRecord{
				Provider: tt.provider, RawMessages: raw,
				CompactionHistory: &convtypes.CompactionHistory{
					ActiveDisplayStart: 1,
					Segments: []convtypes.CompactedSegment{{
						RawMessages: tt.raw,
						Marker:      llmtypes.CompactionMarker{ID: "one", Method: "api"},
					}},
				},
			}
			messages, err := ExtractConversationRecordMessages(record)
			require.NoError(t, err)
			require.Len(t, messages, 2*len(baseline)+1)
			assert.Equal(t, baseline, messages[:len(baseline)])
			assert.Equal(t, baseline, messages[len(baseline)+1:])
			assert.Equal(t, "Context compacted", messages[len(baseline)].Content)
		})
	}
}

func TestNewThreadResolvesModels(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")
	t.Setenv("KODELET_OPENAI_API_MODE", "")
	t.Setenv("OPENAI_API_BASE", "")
	aliases := map[string]string{"sonnet-46": "claude-sonnet-4-6", "gpt41": "gpt-4.1", "gpt-5.6": "gpt-5.6-terra"}
	for _, tt := range []struct {
		name, provider      string
		model, weak         string
		aliases             map[string]string
		wantModel, wantWeak string
	}{
		{"default", "openai", "", "", nil, "gpt-6-astra", ""},
		{"custom model", "openai", "test-model", "", nil, "test-model", ""},
		{"built-in aliases", "openai", "gpt-6", "gpt-5.6", nil, "gpt-6-astra", "gpt-5.6-sol"},
		{"user aliases override defaults", "openai", "gpt-5.6", "gpt41", aliases, "gpt-5.6-terra", "gpt-4.1"},
		{"anthropic alias", "anthropic", "sonnet-46", "", aliases, "claude-sonnet-4-6", ""},
		{"full model name", "anthropic", "claude-sonnet-4-6", "", aliases, "claude-sonnet-4-6", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := llmtypes.Config{
				Provider:  tt.provider,
				Model:     tt.model,
				WeakModel: tt.weak,
				Aliases:   tt.aliases,
				MaxTokens: 5000,
			}
			thread, err := NewThread(cfg)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, CloseThread(thread)) })
			got := thread.GetConfig()
			assert.Equal(t, tt.wantModel, got.Model)
			assert.Equal(t, tt.wantWeak, got.WeakModel)
			assert.Equal(t, 5000, got.MaxTokens)
			assert.Equal(t, tt.model, cfg.Model)
			assert.Equal(t, tt.weak, cfg.WeakModel)
		})
	}
	assert.NotContains(t, aliases, "gpt-6", "resolving aliases must not mutate the caller's map")
}

func TestNewThreadGoogle(t *testing.T) {
	for _, name := range []string{"GOOGLE_API_KEY", "GOOGLE_CLOUD_PROJECT", "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GEMINI_BASE_URL"} {
		t.Setenv(name, "")
	}
	t.Setenv("GEMINI_API_KEY", "test-key")

	thread, err := NewThread(llmtypes.Config{Provider: "google", Model: "gemini-4-neon"})
	require.NoError(t, err)
	assert.Equal(t, "google", thread.Provider())
	require.NoError(t, SetEnvironment(thread, agentenv.NewLocalEnvironment(t.TempDir(), nil)))
}

func TestExtractConversationRecordGoogle(t *testing.T) {
	record := convtypes.ConversationRecord{
		Provider: "google",
		RawMessages: json.RawMessage(`[
			{"role":"user","parts":[{"text":"read it"}]},
			{"role":"model","parts":[
				{"text":"planning","thought":true},
				{"functionCall":{"id":"call_1","name":"file_read","args":{"file_path":"a.txt"}},"thoughtSignature":"c2ln"}
			]},
			{"role":"user","parts":[{"functionResponse":{"id":"call_1","name":"file_read","response":{"output":"contents"}}}]},
			{"role":"model","parts":[{"text":"It says contents."}]}
		]`),
	}

	entries, err := ExtractConversationRecordEntries(record)
	require.NoError(t, err)
	var kinds []string
	for _, entry := range entries {
		kinds = append(kinds, entry.Kind)
	}
	assert.Equal(t, []string{"text", "thinking", "tool-use", "tool-result", "text"}, kinds)

	messages, err := ExtractConversationRecordMessages(record)
	require.NoError(t, err)
	assert.Len(t, messages, 5)
}

func TestSetEnvironmentAttachesEnvironmentToProviderThread(t *testing.T) {
	require.ErrorContains(t, SetEnvironment(nil, nil), "thread is required")
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	thread, err := NewThread(llmtypes.Config{Provider: "anthropic", Model: "claude-sonnet-4-6"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, CloseThread(thread)) })
	environment := agentenv.NewLocalEnvironment(t.TempDir(), nil)

	require.NoError(t, SetEnvironment(thread, environment))
	getter, ok := thread.(interface{ GetEnvironment() agentenv.Environment })
	require.True(t, ok)
	assert.Same(t, environment, getter.GetEnvironment())
}

func TestExtractConversationRecordMessagesAppliesMessageDisplay(t *testing.T) {
	expanded := "Full rendered recipe prompt"
	metadata := conversations.AddSlashCommandDisplay(nil, expanded, "/init focus", "init")
	rawMessages := []byte(`[{"role":"user","content":[{"type":"text","text":"Full rendered recipe prompt"}]}]`)

	messages, err := ExtractConversationRecordMessages(convtypes.ConversationRecord{
		Provider: "anthropic", RawMessages: rawMessages, Metadata: metadata,
	})
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, "/init focus", messages[0].Content)
}

func TestExtractConversationRecordEntriesAppliesMessageDisplay(t *testing.T) {
	expanded := "Full rendered recipe prompt"
	metadata := conversations.AddSlashCommandDisplay(nil, expanded, "/init focus", "init")
	rawMessages := []byte(`[{"role":"user","content":[{"type":"text","text":"Full rendered recipe prompt"}]}]`)

	messages, err := ExtractConversationRecordEntries(convtypes.ConversationRecord{
		Provider: "anthropic", RawMessages: rawMessages, Metadata: metadata,
	})
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, "/init focus", messages[0].Content)
}

// MockMessageHandler is a mock implementation of MessageHandler
type MockMessageHandler struct {
	mock.Mock
}

func (m *MockMessageHandler) HandleText(text string) {
	m.Called(text)
}

func (m *MockMessageHandler) HandleToolUse(toolCallID string, toolName string, input string) {
	m.Called(toolCallID, toolName, input)
}

func (m *MockMessageHandler) HandleToolResult(toolCallID string, toolName string, result tooltypes.ToolResult) {
	m.Called(toolCallID, toolName, result)
}

func (m *MockMessageHandler) HandleThinking(thinking string) {
	m.Called(thinking)
}

func (m *MockMessageHandler) HandleDone() {
	m.Called()
}

// TestSendMessageRealClient tests the SendMessage method with the real Anthropic client
func TestSendMessageRealClient(t *testing.T) {
	requireAnthropicIntegration(t)

	ctx := context.Background()
	mockHandler := new(MockMessageHandler)

	// Set up expectations for the handler - allow optional tool use
	mockHandler.On("HandleText", mock.Anything).Return()
	mockHandler.On("HandleToolUse", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	mockHandler.On("HandleToolResult", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	mockHandler.On("HandleThinking", mock.Anything).Return().Maybe()
	mockHandler.On("HandleDone").Return()

	// Create a real thread
	thread, err := NewThread(llmtypes.Config{
		Provider:  "anthropic",
		Model:     anthropic.ModelClaudeHaiku4_5_20251001, // Using a real model
		MaxTokens: 100,
	})
	assert.NoError(t, err)
	thread.SetState(tools.NewBasicState(context.TODO()))

	// Send a simple message that should not trigger tool use
	_, err = thread.SendMessage(ctx, "Say hello world", mockHandler, llmtypes.MessageOpt{})

	// Verify
	assert.NoError(t, err)
	mockHandler.AssertExpectations(t)
}

func TestExtractConversationRecordEntriesPreservesResponsesRawItem(t *testing.T) {
	rawMessages := json.RawMessage(`[
		{
			"type": "message",
			"role": "user",
			"raw_item": {
				"role": "user",
				"content": [
					{"type": "input_image", "image_url": "data:image/png;base64,aGVsbG8="}
				]
			}
		}
	]`)

	messages, err := ExtractConversationRecordEntries(convtypes.ConversationRecord{
		Provider: "openai", RawMessages: rawMessages,
		Metadata: map[string]any{"api_mode": "responses"},
	})
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, "text", messages[0].Kind)
	assert.Empty(t, messages[0].Content)
	assert.Contains(t, string(messages[0].RawItem), `"input_image"`)
}

func TestExtractConversationRecordEntriesSupportsLegacyResponsesProvider(t *testing.T) {
	rawMessages := json.RawMessage(`[
		{"type":"message","role":"user","content":"hello"},
		{"type":"message","role":"assistant","content":"world"}
	]`)

	messages, err := ExtractConversationRecordEntries(convtypes.ConversationRecord{
		Provider: "openai-responses", RawMessages: rawMessages,
	})
	require.NoError(t, err)
	require.Len(t, messages, 2)
	assert.Equal(t, "hello", messages[0].Content)
	assert.Equal(t, "world", messages[1].Content)
}

func TestExtractConversationRecordEntriesPreservesOpenAIRawItem(t *testing.T) {
	rawMessages, err := json.Marshal([]openai.ChatCompletionMessage{
		{
			Role: openai.ChatMessageRoleUser,
			MultiContent: []openai.ChatMessagePart{
				{
					Type: openai.ChatMessagePartTypeImageURL,
					ImageURL: &openai.ChatMessageImageURL{
						URL:    "data:image/png;base64,aGVsbG8=",
						Detail: openai.ImageURLDetailAuto,
					},
				},
			},
		},
	})
	require.NoError(t, err)

	messages, err := ExtractConversationRecordEntries(convtypes.ConversationRecord{
		Provider: "openai", RawMessages: rawMessages,
		Metadata: map[string]any{"api_mode": "chat_completions"},
	})
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, "text", messages[0].Kind)
	assert.Empty(t, messages[0].Content)
	assert.Contains(t, string(messages[0].RawItem), `"input_image"`)
}

// TestSendMessageWithToolUse tests the tool-using capability of the Thread with real API
func TestSendMessageWithToolUse(t *testing.T) {
	requireAnthropicIntegration(t)

	// Add timeout for API calls
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Set up handler that will collect the response
	handler := &llmtypes.StringCollectorHandler{Silent: true}

	// Create thread
	thread, err := NewThread(llmtypes.Config{
		Provider:  "anthropic",
		Model:     anthropic.ModelClaudeHaiku4_5_20251001,
		MaxTokens: 1000,
	})
	assert.NoError(t, err)
	thread.SetState(tools.NewBasicState(context.TODO()))

	// Send message that should trigger thinking tool use
	_, err = thread.SendMessage(ctx, "Use the thinking tool to calculate 25 * 32", handler, llmtypes.MessageOpt{})

	// Verify response
	assert.NoError(t, err)
	responseText := handler.CollectedText()

	// The response should contain the calculation result (800)
	assert.Contains(t, responseText, "800", "Response should include the calculation result")
}

func TestNewThreadDoesNotRemapSnapshotModels(t *testing.T) {
	snapshot := &llmtypes.ConversationConfigSnapshot{
		Version:         llmtypes.ConversationConfigSnapshotVersion,
		Provider:        "anthropic",
		Model:           "gpt-5.6",
		WeakModel:       "persisted-weak",
		ReasoningEffort: "medium",
	}
	config, err := snapshot.Apply(llmtypes.Config{
		Aliases: map[string]string{
			"gpt-5.6":        "remapped-main",
			"persisted-weak": "remapped-weak",
		},
	})
	require.NoError(t, err)

	thread, err := NewThread(config)
	require.NoError(t, err)
	require.NotNil(t, thread)
	assert.Equal(t, "gpt-5.6", thread.GetConfig().Model, "built-in aliases must not remap snapshot models")
	assert.Equal(t, "persisted-weak", thread.GetConfig().WeakModel, "live aliases must not remap snapshot weak models")
}
