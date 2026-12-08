package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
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

// skipIfNoOpenAIAPIKey skips the test if OPENAI_API_KEY is not set
func skipIfNoOpenAIAPIKey(t *testing.T) {
	if os.Getenv("OPENAI_API_KEY") == "" {
		t.Skip("OPENAI_API_KEY environment variable not set")
	}
}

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
	for _, provider := range []string{"anthropic", "openai", "openai-responses"} {
		for _, state := range []string{"snapshot", "saved", "compacted"} {
			t.Run(provider+"/"+state, func(t *testing.T) {
				item := func(text string) json.RawMessage {
					content := any(text)
					if provider == "anthropic" {
						content = []map[string]string{{"type": "text", "text": text}}
					}
					encoded, err := json.Marshal(map[string]any{"type": "message", "role": "user", "content": content})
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

func TestNewThread(t *testing.T) {
	tests := []struct {
		name          string
		config        llmtypes.Config
		expectedModel string
		expectedMax   int
	}{
		{
			name: "WithConfigValues",
			config: llmtypes.Config{
				Provider:  "openai",
				Model:     "test-model",
				MaxTokens: 5000,
			},
			expectedModel: "test-model",
			expectedMax:   5000,
		},
		{
			name: "WithDefaultValues",
			config: llmtypes.Config{
				Provider: "openai",
			},
			expectedModel: "gpt-5.5",
			expectedMax:   8192,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Skip OpenAI tests if API key is not set
			if tc.config.Provider == "openai" {
				skipIfNoOpenAIAPIKey(t)
			}

			// Cannot type assert with the new structure - need a different approach
			thread, err := NewThread(tc.config)
			assert.NoError(t, err)
			assert.NotNil(t, thread)
		})
	}
}

func TestNewThreadGoogle(t *testing.T) {
	for _, name := range []string{"GOOGLE_API_KEY", "GOOGLE_CLOUD_PROJECT", "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GEMINI_BASE_URL"} {
		t.Setenv(name, "")
	}
	t.Setenv("GEMINI_API_KEY", "test-key")

	thread, err := NewThread(llmtypes.Config{Provider: "google", Model: "gemini-4-neon", ReasoningEffort: "xhigh"})
	require.NoError(t, err)
	assert.Equal(t, "google", thread.Provider())
	assert.Equal(t, "xhigh", thread.GetConfig().ReasoningEffort)
	require.NoError(t, SetEnvironment(thread, agentenv.NewLocalEnvironment(t.TempDir(), nil)))

	_, err = NewThread(llmtypes.Config{Provider: "google", Model: "gemini-4-neon", ReasoningEffort: "max"})
	require.ErrorContains(t, err, "not supported by the google provider")

	t.Setenv("GEMINI_API_KEY", "")
	_, err = NewThread(llmtypes.Config{Provider: "google", Model: "gemini-4-neon"})
	require.ErrorContains(t, err, "GEMINI_API_KEY or GOOGLE_API_KEY")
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
	assert.Equal(t, "file_read", entries[3].ToolName)
	assert.Equal(t, "contents", entries[3].ToolOutput)

	messages, err := ExtractConversationRecordMessages(record)
	require.NoError(t, err)
	require.Len(t, messages, 5)
	assert.Equal(t, "It says contents.", messages[4].Content)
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

func TestConsoleMessageHandler(_ *testing.T) {
	// This test mainly ensures the methods don't panic
	// For a more thorough test, we would need to capture stdout
	handler := &llmtypes.ConsoleMessageHandler{Silent: true}

	handler.HandleText("Test text")
	handler.HandleToolUse("call-1", "test-tool", "test-input")
	handler.HandleToolResult("call-1", "test-tool", tooltypes.BaseToolResult{Result: "test-result"})
	handler.HandleDone()

	// With Silent = false, the methods should print to stdout
	// but we're not capturing that output in this test
	handler = &llmtypes.ConsoleMessageHandler{Silent: false}
	handler.HandleText("Test text")
	handler.HandleToolUse("call-1", "test-tool", "test-input")
	handler.HandleToolResult("call-1", "test-tool", tooltypes.BaseToolResult{Result: "test-result"})
	handler.HandleDone()
}

func TestStringCollectorHandler(t *testing.T) {
	handler := &llmtypes.StringCollectorHandler{Silent: true}

	handler.HandleText("Line 1")
	handler.HandleText("Line 2")
	handler.HandleToolUse("call-1", "test-tool", "test-input")
	handler.HandleToolResult("call-1", "test-tool", tooltypes.BaseToolResult{Result: "test-result"})
	handler.HandleDone()

	expected := "Line 1\nLine 2\n"
	assert.Equal(t, expected, handler.CollectedText())

	// Test with Silent = false (just for coverage)
	handler = &llmtypes.StringCollectorHandler{Silent: false}
	handler.HandleToolUse("call-1", "test-tool", "test-input")
	handler.HandleToolResult("call-1", "test-tool", tooltypes.BaseToolResult{Result: "test-result"})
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

// TestStringCollectorHandlerCapture tests that StringCollectorHandler captures stdout correctly
func TestStringCollectorHandlerCapture(t *testing.T) {
	// Capture stdout
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	// Create handler
	handler := &llmtypes.StringCollectorHandler{Silent: false}

	// Run methods
	handler.HandleText("Test text")
	handler.HandleToolUse("call-1", "test-tool", "test-input")
	handler.HandleToolResult("call-1", "test-tool", tooltypes.BaseToolResult{Result: "test-result"})

	// Restore stdout
	w.Close()
	os.Stdout = oldStdout

	// Read captured output
	var buf bytes.Buffer
	io.Copy(&buf, r)
	output := buf.String()

	// Verify output contains expected text
	assert.Contains(t, output, "Test text")
	assert.Contains(t, output, "Using tool: test-tool")
	assert.Contains(t, output, "Success: true")

	// Verify collected text
	assert.Equal(t, "Test text\n", handler.CollectedText())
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

func TestResolveModelAlias(t *testing.T) {
	tests := []struct {
		name     string
		model    string
		aliases  map[string]string
		expected string
	}{
		{
			name:     "resolves existing alias",
			model:    "sonnet-46",
			aliases:  map[string]string{"sonnet-46": "claude-sonnet-4-6"},
			expected: "claude-sonnet-4-6",
		},
		{
			name:     "returns original when no alias found",
			model:    "claude-sonnet-4-6",
			aliases:  map[string]string{"sonnet-46": "claude-sonnet-4-6"},
			expected: "claude-sonnet-4-6",
		},
		{
			name:     "resolves built-in GPT-6 alias",
			model:    "gpt-6",
			aliases:  nil,
			expected: "gpt-6-astra",
		},
		{
			name:     "resolves built-in default alias",
			model:    "gpt-5.6",
			aliases:  nil,
			expected: "gpt-5.6-sol",
		},
		{
			name:     "user aliases override built-in default alias",
			model:    "gpt-5.6",
			aliases:  map[string]string{"gpt-5.6": "gpt-5.6-terra"},
			expected: "gpt-5.6-terra",
		},
		{
			name:     "handles nil aliases map with no matching default",
			model:    "claude-sonnet-4-6",
			aliases:  nil,
			expected: "claude-sonnet-4-6",
		},
		{
			name:  "resolves from multiple aliases",
			model: "gpt41",
			aliases: map[string]string{
				"sonnet-46": "claude-sonnet-4-6",
				"gpt41":     "gpt-4.1",
			},
			expected: "gpt-4.1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := resolveModelAlias(tt.model, tt.aliases)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestNewThreadWithAliases(t *testing.T) {
	tests := []struct {
		name        string
		config      llmtypes.Config
		description string
	}{
		{
			name: "resolves Anthropic alias to Claude model",
			config: llmtypes.Config{
				Provider: "anthropic",
				Model:    "sonnet-46",
				Aliases: map[string]string{
					"sonnet-46": "claude-sonnet-4-6",
				},
			},
			description: "should resolve sonnet-46 alias to full Claude model name",
		},
		{
			name: "resolves OpenAI alias to GPT model",
			config: llmtypes.Config{
				Provider: "openai",
				Model:    "gpt41",
				Aliases: map[string]string{
					"gpt41": "gpt-4.1",
				},
			},
			description: "should resolve gpt41 alias to full OpenAI model name",
		},
		{
			name: "resolves built-in GPT-5.6 alias for OpenAI main and weak models",
			config: llmtypes.Config{
				Provider:  "openai",
				Model:     "gpt-5.6",
				WeakModel: "gpt-5.6",
			},
			description: "should resolve gpt-5.6 alias to gpt-5.6-sol",
		},
		{
			name: "uses full model name when no alias exists",
			config: llmtypes.Config{
				Provider: "anthropic",
				Model:    "claude-sonnet-4-6",
				Aliases: map[string]string{
					"sonnet-46": "claude-sonnet-4-6",
				},
			},
			description: "should use original model name when it's not an alias",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Skip OpenAI tests if API key is not set
			if tt.config.Provider == "openai" {
				skipIfNoOpenAIAPIKey(t)
			}

			originalModel := tt.config.Model

			thread, err := NewThread(tt.config)

			require.NoError(t, err, tt.description)
			require.NotNil(t, thread, "thread should not be nil")

			// Verify that the original config was NOT modified (passed by value)
			assert.Equal(t, originalModel, tt.config.Model, "original config should not be modified")
		})
	}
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
