package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/invopop/jsonschema"
	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/db/migrations"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/steer"
	"github.com/jingkaihe/kodelet/pkg/telemetry/telemetrytest"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/sashabaranov/go-openai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// skipIfNoOpenAIAPIKey skips the test if OPENAI_API_KEY is not set
func skipIfNoOpenAIAPIKey(t *testing.T) {
	if os.Getenv("OPENAI_API_KEY") == "" {
		t.Skip("OPENAI_API_KEY environment variable not set")
	}
}

func TestChatCompletionsRejectsPersistentReasoning(t *testing.T) {
	_, err := NewOpenAIThread(llm.Config{
		Provider:        "openai",
		Model:           "gpt-6.3-astra",
		OpenAI:          &llm.OpenAIConfig{Platform: "codex"},
		ReasoningEffort: llm.ReasoningEffortPersistent,
	})
	require.ErrorContains(t, err, "not Chat Completions")
}

func TestNewOpenAIThread(t *testing.T) {
	skipIfNoOpenAIAPIKey(t)

	// Test with default values
	config := llm.Config{}
	thread, err := NewOpenAIThread(config)
	require.NoError(t, err)

	assert.Equal(t, "gpt-5.5", thread.Config.Model)
	assert.Equal(t, 8192, thread.Config.MaxTokens)
	assert.Equal(t, "medium", thread.reasoningEffort)

	// Test with custom values
	config = llm.Config{
		Model:           "gpt-4o",
		MaxTokens:       4096,
		ReasoningEffort: "high",
	}
	thread, err = NewOpenAIThread(config)
	require.NoError(t, err)

	assert.Equal(t, "gpt-4o", thread.Config.Model)
	assert.Equal(t, 4096, thread.Config.MaxTokens)
	assert.Equal(t, "high", thread.reasoningEffort)
}

func TestOpenAIModelHelpersUsePresetModels(t *testing.T) {
	assert.True(t, IsReasoningModel("gpt-5.5"))
	assert.True(t, IsOpenAIModel("gpt-5.5"))
	assert.True(t, IsOpenAIModel("gpt-4o"))
}

func TestExtractMessages(t *testing.T) {
	// Simple test case with a few messages
	messagesJSON := `[
		{"role": "system", "content": "You are a helpful AI assistant."},
		{"role": "user", "content": "Hello!"},
		{"role": "assistant", "content": "Hi there! How can I help you today?"},
		{"role": "user", "content": "Can you help me with a project?"},
		{"role": "assistant", "content": "Of course! What kind of project are you working on?"}
	]`

	messages, err := ExtractMessages([]byte(messagesJSON), nil)
	assert.NoError(t, err)
	assert.Len(t, messages, 4) // System message should be filtered out

	// Check first user message
	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "Hello!", messages[0].Content)

	// Check first assistant message
	assert.Equal(t, "assistant", messages[1].Role)
	assert.Equal(t, "Hi there! How can I help you today?", messages[1].Content)

	// Test with tool calls
	messagesWithToolsJSON := `[
		{"role": "system", "content": "You are a helpful AI assistant."},
		{"role": "user", "content": "What time is it?"},
		{"role": "assistant", "content": "", "tool_calls": [{"id": "call_123", "function": {"name": "get_time", "arguments": "{}"}}]},
		{"role": "tool", "content": "10:30 AM", "tool_call_id": "call_123"},
		{"role": "assistant", "content": "The current time is 10:30 AM."}
	]`

	messages, err = ExtractMessages([]byte(messagesWithToolsJSON), nil)
	assert.NoError(t, err)
	assert.Len(t, messages, 4) // System message should be filtered out, tool message processed

	// Check that tool calls are properly serialized
	toolCallMessage := messages[1]
	assert.Equal(t, "assistant", toolCallMessage.Role)
	assert.Contains(t, toolCallMessage.Content, "get_time") // The content should contain the serialized tool call
}

func TestExtractMessagesWithReasoningContent(t *testing.T) {
	messagesJSON := `[
		{"role": "system", "content": "You are a helpful AI assistant."},
		{"role": "user", "content": "hello"},
		{"role": "assistant", "reasoning_content": "\nstep 1", "content": "done"}
	]`

	messages, err := ExtractMessages([]byte(messagesJSON), nil)
	assert.NoError(t, err)
	require.Len(t, messages, 3)

	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "hello", messages[0].Content)
	assert.Equal(t, "assistant", messages[1].Role)
	assert.Equal(t, "💭 Thinking: step 1", messages[1].Content)
	assert.Equal(t, "assistant", messages[2].Role)
	assert.Equal(t, "done", messages[2].Content)
}

func TestExtractMessagesWithImageOnlyMultiContent(t *testing.T) {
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

	messages, err := ExtractMessages(rawMessages, nil)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "Inline image input (image/png).", messages[0].Content)
}

func TestOpenAIChatToolResultMessages_AppendsFollowupAfterAllToolResults(t *testing.T) {
	const descriptor = "Artifact ID: art_test"
	const imageURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	toolResults := []openai.ChatCompletionMessage{
		{
			Role:       openai.ChatMessageRoleTool,
			Content:    tooltypes.StringifyToolResult(descriptor, ""),
			ToolCallID: "call_view_image",
		},
		{
			Role:       openai.ChatMessageRoleTool,
			Content:    "<result>file contents</result>",
			ToolCallID: "call_file_read",
		},
	}

	followupParts := openAIChatFollowupImageParts([]tooltypes.ToolResultContentPart{
		{Type: tooltypes.ToolResultContentPartTypeText, Text: descriptor},
		{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: imageURL, MimeType: "image/png", Detail: "original"},
	})

	messages := openAIChatToolResultMessages(toolResults, followupParts)
	require.Len(t, messages, 3)
	assert.Equal(t, toolResults, messages[:2])
	assert.Equal(t, openai.ChatCompletionMessage{
		Role: openai.ChatMessageRoleUser,
		MultiContent: []openai.ChatMessagePart{{
			Type: openai.ChatMessagePartTypeImageURL,
			ImageURL: &openai.ChatMessageImageURL{
				URL:    imageURL,
				Detail: openai.ImageURLDetailHigh,
			},
		}},
	}, messages[2], "the image follow-up must not duplicate the artifact descriptor")
}

func TestOpenAIChatUndeliveredImageNotes(t *testing.T) {
	notes := openAIChatUndeliveredImageNotes([]tooltypes.ToolResultContentPart{
		{Type: tooltypes.ToolResultContentPartTypeText, Text: "Image artifact: art_local"},
		{Type: tooltypes.ToolResultContentPartTypeImage, ArtifactID: "art_local", MimeType: "image/png"},
		{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: "data:image/png;base64,ZmFrZQ==", MimeType: "image/png"},
	})
	assert.Equal(t, "\n\nImage art_local could not be delivered to the model.", notes)
	assert.Empty(t, openAIChatUndeliveredImageNotes([]tooltypes.ToolResultContentPart{
		{Type: tooltypes.ToolResultContentPartTypeImage, ImageURL: "data:image/png;base64,ZmFrZQ=="},
		{Type: tooltypes.ToolResultContentPartTypeImage},
	}), "delivered and empty image parts have nothing to report")
}

func TestExtractMessagesWithMultipleToolResults(t *testing.T) {
	// Test with multiple tool calls and results
	messagesWithMultipleToolsJSON := `[
		{"role": "system", "content": "You are a helpful AI assistant."},
		{"role": "user", "content": "Get weather and time"},
		{"role": "assistant", "content": "", "tool_calls": [
			{"id": "call_time", "function": {"name": "get_time", "arguments": "{}"}},
			{"id": "call_weather", "function": {"name": "get_weather", "arguments": "{\"location\": \"NYC\"}"}}
		]},
		{"role": "tool", "content": "Current time: 10:30 AM", "tool_call_id": "call_time"},
		{"role": "tool", "content": "Weather: 72°F, sunny", "tool_call_id": "call_weather"},
		{"role": "assistant", "content": "Here's the info you requested."}
	]`

	toolResults := map[string]tooltypes.StructuredToolResult{
		"call_time": {
			ToolName:  "get_time",
			Success:   true,
			Timestamp: time.Now(),
			Metadata:  nil,
		},
		"call_weather": {
			ToolName:  "get_weather",
			Success:   true,
			Timestamp: time.Now(),
			Metadata:  nil,
		},
	}

	messages, err := ExtractMessages([]byte(messagesWithMultipleToolsJSON), toolResults)
	assert.NoError(t, err)
	assert.Len(t, messages, 6) // user + 2 tool calls + 2 tool results + assistant final

	// Check first tool call
	firstToolCall := messages[1]
	assert.Equal(t, "assistant", firstToolCall.Role)
	assert.Contains(t, firstToolCall.Content, "get_time")

	// Check second tool call
	secondToolCall := messages[2]
	assert.Equal(t, "assistant", secondToolCall.Role)
	assert.Contains(t, secondToolCall.Content, "get_weather")

	// Check first tool result uses CLI rendering
	firstToolResult := messages[3]
	assert.Equal(t, "assistant", firstToolResult.Role)
	assert.Contains(t, firstToolResult.Content, "get_time")

	// Check second tool result uses CLI rendering
	secondToolResult := messages[4]
	assert.Equal(t, "assistant", secondToolResult.Role)
	assert.Contains(t, secondToolResult.Content, "get_weather")
}

// Image Processing Tests

func TestGetImageMediaType(t *testing.T) {
	tests := []struct {
		ext      string
		expected string
		hasError bool
	}{
		{".jpg", "image/jpeg", false},
		{".jpeg", "image/jpeg", false},
		{".JPG", "image/jpeg", false},
		{".JPEG", "image/jpeg", false},
		{".png", "image/png", false},
		{".PNG", "image/png", false},
		{".gif", "image/gif", false},
		{".GIF", "image/gif", false},
		{".webp", "image/webp", false},
		{".WEBP", "image/webp", false},
		{".txt", "", true},
		{".doc", "", true},
		{".pdf", "", true},
		{"", "", true},
	}

	for _, test := range tests {
		t.Run(test.ext, func(t *testing.T) {
			mediaType, err := getImageMediaType(test.ext)
			if test.hasError {
				assert.Error(t, err)
				assert.Empty(t, mediaType)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, test.expected, mediaType)
			}
		})
	}
}

func TestProcessImageURL(t *testing.T) {
	skipIfNoOpenAIAPIKey(t)

	thread, err := NewOpenAIThread(llm.Config{})
	require.NoError(t, err)

	tests := []struct {
		name        string
		url         string
		expectError bool
		errorMsg    string
	}{
		{
			name:        "Valid HTTPS URL",
			url:         "https://example.com/image.jpg",
			expectError: false,
		},
		{
			name:        "Valid HTTPS URL with query params",
			url:         "https://cdn.example.com/images/photo.png?size=large",
			expectError: false,
		},
		{
			name:        "Invalid HTTP URL",
			url:         "http://example.com/image.jpg",
			expectError: true,
			errorMsg:    "only HTTPS URLs are supported for security",
		},
		{
			name:        "Invalid FTP URL",
			url:         "ftp://example.com/image.jpg",
			expectError: true,
			errorMsg:    "only HTTPS URLs are supported for security",
		},
		{
			name:        "Malformed URL",
			url:         "not-a-url",
			expectError: true,
			errorMsg:    "only HTTPS URLs are supported for security",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			part, err := thread.processImageURL(test.url)

			if test.expectError {
				assert.Error(t, err)
				assert.Nil(t, part)
				if test.errorMsg != "" {
					assert.Contains(t, err.Error(), test.errorMsg)
				}
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, part)
				assert.Equal(t, openai.ChatMessagePartTypeImageURL, part.Type)
				assert.NotNil(t, part.ImageURL)
				assert.Equal(t, test.url, part.ImageURL.URL)
				assert.Equal(t, openai.ImageURLDetailAuto, part.ImageURL.Detail)
			}
		})
	}
}

func TestProcessImageDataURL(t *testing.T) {
	skipIfNoOpenAIAPIKey(t)

	thread, err := NewOpenAIThread(llm.Config{})
	require.NoError(t, err)

	// A minimal valid 1x1 PNG image encoded in base64
	validPNGBase64 := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

	tests := []struct {
		name        string
		dataURL     string
		expectError bool
		errorMsg    string
	}{
		{
			name:        "Valid PNG data URL",
			dataURL:     "data:image/png;base64," + validPNGBase64,
			expectError: false,
		},
		{
			name:        "Valid JPEG data URL",
			dataURL:     "data:image/jpeg;base64," + validPNGBase64,
			expectError: false,
		},
		{
			name:        "Valid GIF data URL",
			dataURL:     "data:image/gif;base64," + validPNGBase64,
			expectError: false,
		},
		{
			name:        "Valid WebP data URL",
			dataURL:     "data:image/webp;base64," + validPNGBase64,
			expectError: false,
		},
		{
			name:        "Missing data: prefix",
			dataURL:     "image/png;base64," + validPNGBase64,
			expectError: true,
			errorMsg:    "invalid data URL",
		},
		{
			name:        "Empty data URL",
			dataURL:     "",
			expectError: true,
			errorMsg:    "invalid data URL",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			part, err := thread.processImageDataURL(test.dataURL)

			if test.expectError {
				assert.Error(t, err)
				assert.Nil(t, part)
				if test.errorMsg != "" {
					assert.Contains(t, err.Error(), test.errorMsg)
				}
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, part)
				assert.Equal(t, openai.ChatMessagePartTypeImageURL, part.Type)
				assert.NotNil(t, part.ImageURL)
				assert.Equal(t, test.dataURL, part.ImageURL.URL)
				assert.Equal(t, openai.ImageURLDetailAuto, part.ImageURL.Detail)
			}
		})
	}
}

func TestProcessImage_DataURLRouting(t *testing.T) {
	skipIfNoOpenAIAPIKey(t)

	thread, err := NewOpenAIThread(llm.Config{})
	require.NoError(t, err)

	validPNGBase64 := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

	tests := []struct {
		name        string
		imagePath   string
		expectError bool
	}{
		{
			name:        "Data URL is routed correctly",
			imagePath:   "data:image/png;base64," + validPNGBase64,
			expectError: false,
		},
		{
			name:        "HTTPS URL is routed correctly",
			imagePath:   "https://example.com/image.jpg",
			expectError: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			part, err := thread.processImage(test.imagePath)

			if test.expectError {
				assert.Error(t, err)
				assert.Nil(t, part)
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, part)
				assert.Equal(t, openai.ChatMessagePartTypeImageURL, part.Type)
			}
		})
	}
}

func TestProcessImageFile(t *testing.T) {
	skipIfNoOpenAIAPIKey(t)

	thread, err := NewOpenAIThread(llm.Config{})
	require.NoError(t, err)

	// Create temporary test directory
	tempDir := t.TempDir()

	// Create test files
	smallImagePath := filepath.Join(tempDir, "small.jpg")
	largeImagePath := filepath.Join(tempDir, "large.jpg")
	unsupportedPath := filepath.Join(tempDir, "document.txt")

	// Create a small valid JPEG-like file (just some bytes for testing)
	smallImageData := []byte("fake-jpeg-data-for-testing")
	err = os.WriteFile(smallImagePath, smallImageData, 0o644)
	require.NoError(t, err)

	// Create a large file (exceeding base.MaxImageFileSize)
	largeImageData := make([]byte, base.MaxImageFileSize+1)
	err = os.WriteFile(largeImagePath, largeImageData, 0o644)
	require.NoError(t, err)

	// Create an unsupported file
	textData := []byte("This is not an image")
	err = os.WriteFile(unsupportedPath, textData, 0o644)
	require.NoError(t, err)

	tests := []struct {
		name        string
		filePath    string
		expectError bool
		errorMsg    string
	}{
		{
			name:        "Valid small image file",
			filePath:    smallImagePath,
			expectError: false,
		},
		{
			name:        "File too large",
			filePath:    largeImagePath,
			expectError: true,
			errorMsg:    "image file too large",
		},
		{
			name:        "Unsupported file format",
			filePath:    unsupportedPath,
			expectError: true,
			errorMsg:    "unsupported image format",
		},
		{
			name:        "Non-existent file",
			filePath:    filepath.Join(tempDir, "nonexistent.jpg"),
			expectError: true,
			errorMsg:    "image file not found",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			part, err := thread.processImageFile(test.filePath)

			if test.expectError {
				assert.Error(t, err)
				assert.Nil(t, part)
				if test.errorMsg != "" {
					assert.Contains(t, err.Error(), test.errorMsg)
				}
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, part)
				assert.Equal(t, openai.ChatMessagePartTypeImageURL, part.Type)
				assert.NotNil(t, part.ImageURL)
				assert.Contains(t, part.ImageURL.URL, "data:image/jpeg;base64,")
				assert.Equal(t, openai.ImageURLDetailAuto, part.ImageURL.Detail)
			}
		})
	}
}

func TestProcessImage(t *testing.T) {
	skipIfNoOpenAIAPIKey(t)

	thread, err := NewOpenAIThread(llm.Config{})
	require.NoError(t, err)

	// Create temporary test file
	tempDir := t.TempDir()
	testImagePath := filepath.Join(tempDir, "test.png")
	imageData := []byte("fake-png-data-for-testing")
	err = os.WriteFile(testImagePath, imageData, 0o644)
	require.NoError(t, err)

	tests := []struct {
		name        string
		imagePath   string
		expectError bool
		errorMsg    string
	}{
		{
			name:        "HTTPS URL",
			imagePath:   "https://example.com/image.jpg",
			expectError: false,
		},
		{
			name:        "File URL",
			imagePath:   "file://" + testImagePath,
			expectError: false,
		},
		{
			name:        "Local file path",
			imagePath:   testImagePath,
			expectError: false,
		},
		{
			name:        "HTTP URL (should fail)",
			imagePath:   "http://example.com/image.jpg",
			expectError: true,
			errorMsg:    "only HTTPS URLs are supported for security",
		},
		{
			name:        "Non-existent local file",
			imagePath:   filepath.Join(tempDir, "nonexistent.jpg"),
			expectError: true,
			errorMsg:    "image file not found",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			part, err := thread.processImage(test.imagePath)

			if test.expectError {
				assert.Error(t, err)
				assert.Nil(t, part)
				if test.errorMsg != "" {
					assert.Contains(t, err.Error(), test.errorMsg)
				}
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, part)
				assert.Equal(t, openai.ChatMessagePartTypeImageURL, part.Type)
				assert.NotNil(t, part.ImageURL)
			}
		})
	}
}

func TestAddUserMessageWithImages(t *testing.T) {
	skipIfNoOpenAIAPIKey(t)

	thread, err := NewOpenAIThread(llm.Config{})
	require.NoError(t, err)

	// Create temporary test files
	tempDir := t.TempDir()
	validImagePath := filepath.Join(tempDir, "valid.jpg")
	invalidImagePath := filepath.Join(tempDir, "invalid.txt")

	// Create a valid image file
	imageData := []byte("fake-jpeg-data-for-testing")
	err = os.WriteFile(validImagePath, imageData, 0o644)
	require.NoError(t, err)

	// Create an invalid file
	textData := []byte("This is not an image")
	err = os.WriteFile(invalidImagePath, textData, 0o644)
	require.NoError(t, err)

	tests := []struct {
		name              string
		message           string
		imagePaths        []string
		expectedPartCount int
		expectedLastType  openai.ChatMessagePartType
		expectedLastText  string
	}{
		{
			name:              "Text only message",
			message:           "Hello, world!",
			imagePaths:        []string{},
			expectedPartCount: 1,
			expectedLastType:  openai.ChatMessagePartTypeText,
			expectedLastText:  "Hello, world!",
		},
		{
			name:              "Text with valid image",
			message:           "Analyze this image",
			imagePaths:        []string{validImagePath},
			expectedPartCount: 2,
			expectedLastType:  openai.ChatMessagePartTypeText,
			expectedLastText:  "Analyze this image",
		},
		{
			name:              "Text with HTTPS URL",
			message:           "Look at this",
			imagePaths:        []string{"https://example.com/image.jpg"},
			expectedPartCount: 2,
			expectedLastType:  openai.ChatMessagePartTypeText,
			expectedLastText:  "Look at this",
		},
		{
			name:              "Text with multiple valid images",
			message:           "Compare these",
			imagePaths:        []string{validImagePath, "https://example.com/image.jpg"},
			expectedPartCount: 3,
			expectedLastType:  openai.ChatMessagePartTypeText,
			expectedLastText:  "Compare these",
		},
		{
			name:              "Text with invalid image (should only have text)",
			message:           "This should work",
			imagePaths:        []string{invalidImagePath},
			expectedPartCount: 1, // Invalid image should be skipped
			expectedLastType:  openai.ChatMessagePartTypeText,
			expectedLastText:  "This should work",
		},
		{
			name:              "Text with mix of valid and invalid images",
			message:           "Mixed content",
			imagePaths:        []string{invalidImagePath, validImagePath, "https://example.com/image.jpg"},
			expectedPartCount: 3, // Text + 2 valid images (invalid one skipped)
			expectedLastType:  openai.ChatMessagePartTypeText,
			expectedLastText:  "Mixed content",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			initialMessageCount := len(thread.messages)

			thread.AddUserMessage(context.Background(), test.message, test.imagePaths...)

			// Check that a message was added
			assert.Equal(t, initialMessageCount+1, len(thread.messages))

			// Get the last message (the one we just added)
			lastMessage := thread.messages[len(thread.messages)-1]

			// Check message properties
			assert.Equal(t, openai.ChatMessageRoleUser, lastMessage.Role)
			assert.Len(t, lastMessage.MultiContent, test.expectedPartCount)

			// Check last part (should always be text)
			if len(lastMessage.MultiContent) > 0 {
				lastPart := lastMessage.MultiContent[len(lastMessage.MultiContent)-1]
				assert.Equal(t, test.expectedLastType, lastPart.Type)
				assert.Equal(t, test.expectedLastText, lastPart.Text)
			}

			// Check that preceding parts are images if expected
			for i := 0; i < len(lastMessage.MultiContent)-1; i++ {
				part := lastMessage.MultiContent[i]
				assert.Equal(t, openai.ChatMessagePartTypeImageURL, part.Type)
				assert.NotNil(t, part.ImageURL)
			}
		})
	}
}

func TestAddAssistantMessage(t *testing.T) {
	thread := &Thread{Thread: base.NewThread(llm.Config{}, "test")}
	thread.SetContextBreakdown(&llm.ContextBreakdown{OutputTextTokens: 10})
	thread.AddAssistantMessage(t.Context(), "Direct response")
	assert.Nil(t, thread.GetUsage().ContextBreakdown)

	require.Len(t, thread.messages, 1)
	assert.Equal(t, openai.ChatMessageRoleAssistant, thread.messages[0].Role)
	assert.Equal(t, "Direct response", thread.messages[0].Content)
}

func TestAddUserMessageWithTooManyImages(t *testing.T) {
	skipIfNoOpenAIAPIKey(t)

	thread, err := NewOpenAIThread(llm.Config{})
	require.NoError(t, err)

	// Create more image paths than the maximum allowed
	imagePaths := make([]string, base.MaxImageCount+5)
	for i := 0; i < len(imagePaths); i++ {
		imagePaths[i] = "https://example.com/image" + string(rune('0'+i)) + ".jpg"
	}

	initialMessageCount := len(thread.messages)
	thread.AddUserMessage(context.Background(), "Too many images", imagePaths...)

	// Check that a message was added
	assert.Equal(t, initialMessageCount+1, len(thread.messages))

	// Get the last message
	lastMessage := thread.messages[len(thread.messages)-1]

	// Should have text + base.MaxImageCount images
	expectedPartCount := 1 + base.MaxImageCount
	assert.Equal(t, expectedPartCount, len(lastMessage.MultiContent))

	// Last part should be text
	lastPartIndex := len(lastMessage.MultiContent) - 1
	assert.Equal(t, openai.ChatMessagePartTypeText, lastMessage.MultiContent[lastPartIndex].Type)
	assert.Equal(t, "Too many images", lastMessage.MultiContent[lastPartIndex].Text)

	// Preceding parts should be images
	for i := 0; i < len(lastMessage.MultiContent)-1; i++ {
		assert.Equal(t, openai.ChatMessagePartTypeImageURL, lastMessage.MultiContent[i].Type)
	}
}

func TestProcessPendingSteerWithImages(t *testing.T) {
	steerStore := steer.NewStore(dbtest.OpenTemp(t))
	_, err := steerStore.Enqueue(context.Background(), "conv-test", "Use this image", []string{"data:image/png;base64,aGVsbG8="})
	require.NoError(t, err)

	thread := &Thread{
		Thread: base.NewThread(llm.Config{Provider: "openai", Model: "gpt-4.1"}, "conv-test"),
	}
	thread.SetStorage(base.Storage{Steering: steerStore})
	requestParams := &openai.ChatCompletionRequest{}
	handler := &llm.StringCollectorHandler{Silent: true}

	err = thread.processPendingSteer(context.Background(), requestParams, handler)
	require.NoError(t, err)

	require.Len(t, requestParams.Messages, 1)
	message := requestParams.Messages[0]
	require.Len(t, message.MultiContent, 2)
	assert.Equal(t, openai.ChatMessagePartTypeImageURL, message.MultiContent[0].Type)
	require.NotNil(t, message.MultiContent[0].ImageURL)
	assert.Equal(t, "data:image/png;base64,aGVsbG8=", message.MultiContent[0].ImageURL.URL)
	assert.Equal(t, openai.ChatMessagePartTypeText, message.MultiContent[1].Type)
	assert.Equal(t, "Use this image", message.MultiContent[1].Text)
	assert.Contains(t, handler.CollectedText(), "🗣️ User steering: Use this image (1 image)")
	hasPending, err := steerStore.HasPending(context.Background(), "conv-test")
	require.NoError(t, err)
	assert.False(t, hasPending)
}

func TestConstants(t *testing.T) {
	// Test that constants are set to expected values (now in base package)
	assert.Equal(t, 5*1024*1024, base.MaxImageFileSize)
	assert.Equal(t, 10, base.MaxImageCount)
}

func TestShouldAutoCompactOpenAI(t *testing.T) {
	tests := []struct {
		name                 string
		compactRatio         float64
		currentContextWindow int
		maxContextWindow     int
		expectedResult       bool
	}{
		{
			name:                 "should compact when ratio exceeded",
			compactRatio:         0.8,
			currentContextWindow: 80,
			maxContextWindow:     100,
			expectedResult:       true,
		},
		{
			name:                 "should not compact when ratio not exceeded",
			compactRatio:         0.8,
			currentContextWindow: 70,
			maxContextWindow:     100,
			expectedResult:       false,
		},
		{
			name:                 "should not compact when ratio is zero",
			compactRatio:         0.0,
			currentContextWindow: 90,
			maxContextWindow:     100,
			expectedResult:       false,
		},
		{
			name:                 "should not compact when ratio is negative",
			compactRatio:         -0.5,
			currentContextWindow: 90,
			maxContextWindow:     100,
			expectedResult:       false,
		},
		{
			name:                 "should not compact when ratio is greater than 1",
			compactRatio:         1.5,
			currentContextWindow: 90,
			maxContextWindow:     100,
			expectedResult:       false,
		},
		{
			name:                 "should not compact when max context window is zero",
			compactRatio:         0.8,
			currentContextWindow: 80,
			maxContextWindow:     0,
			expectedResult:       false,
		},
		{
			name:                 "should compact when ratio is exactly at threshold",
			compactRatio:         0.8,
			currentContextWindow: 80,
			maxContextWindow:     100,
			expectedResult:       true,
		},
		{
			name:                 "should compact when ratio is 1.0 and context is full",
			compactRatio:         1.0,
			currentContextWindow: 100,
			maxContextWindow:     100,
			expectedResult:       true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			skipIfNoOpenAIAPIKey(t)

			thread, err := NewOpenAIThread(llm.Config{})
			require.NoError(t, err)

			// Mock the usage stats
			thread.Usage.CurrentContextWindow = test.currentContextWindow
			thread.Usage.MaxContextWindow = test.maxContextWindow

			result := thread.ShouldAutoCompact(test.compactRatio)
			assert.Equal(t, test.expectedResult, result)
		})
	}
}

func TestCompactContextIntegrationOpenAI(t *testing.T) {
	// Skip if no API key is available
	if os.Getenv("OPENAI_API_KEY") == "" {
		t.Skip("OPENAI_API_KEY not set, skipping integration test")
	}

	t.Run("real compact context with API call", func(t *testing.T) {
		thread, err := NewOpenAIThread(llm.Config{
			Model:     "gpt-4o-mini", // Use faster/cheaper model for testing
			MaxTokens: 1000,          // Limit tokens for test
		})
		require.NoError(t, err)

		// Set up some realistic conversation history
		thread.AddUserMessage(context.Background(), "Help me understand JavaScript closures", []string{}...)
		thread.messages = append(thread.messages, openai.ChatCompletionMessage{
			Role:    openai.ChatMessageRoleAssistant,
			Content: "Closures are a fundamental concept in JavaScript. A closure is created when a function is defined inside another function and has access to the outer function's variables.",
		})
		thread.AddUserMessage(context.Background(), "Can you give me a simple example?", []string{}...)
		thread.messages = append(thread.messages, openai.ChatCompletionMessage{
			Role:    openai.ChatMessageRoleAssistant,
			Content: "Sure! Here's a simple example: function outer() { let x = 10; return function inner() { return x; }; } const closure = outer(); console.log(closure()); // outputs 10",
		})

		// Add some tool results to verify they get cleared
		thread.ToolResults = map[string]tooltypes.StructuredToolResult{
			"tool1": {ToolName: "test_tool", Success: true, Timestamp: time.Now()},
			"tool2": {ToolName: "another_tool", Success: false, Error: "test error", Timestamp: time.Now()},
		}

		// Record initial state
		initialMessageCount := len(thread.messages)
		initialToolResultCount := len(thread.ToolResults)

		// Verify we have multiple messages and tool results
		assert.Greater(t, initialMessageCount, 2, "Should have multiple messages for meaningful test")
		assert.Greater(t, initialToolResultCount, 0, "Should have tool results to verify clearing")

		// Call the real CompactContext method
		err = thread.CompactContext(context.Background())
		require.NoError(t, err, "CompactContext should succeed with real API")

		// Verify the compacting worked
		assert.Equal(t, 1, len(thread.messages), "Should be compacted to single user message")
		assert.Equal(t, initialToolResultCount, len(thread.ToolResults), "Historical tool results should be preserved")

		// Verify the single remaining message is a user message containing a summary
		if len(thread.messages) > 0 {
			assert.Equal(t, openai.ChatMessageRoleUser, thread.messages[0].Role)
			assert.Greater(t, len(thread.messages[0].Content), 50, "Compact summary should be substantial")
			assert.Contains(t, thread.messages[0].Content, "JavaScript", "Summary should mention the context discussed")
		}
	})

	t.Run("compact context preserves thread functionality", func(t *testing.T) {
		// Skip if no API key is available
		if os.Getenv("OPENAI_API_KEY") == "" {
			t.Skip("OPENAI_API_KEY not set, skipping integration test")
		}

		thread, err := NewOpenAIThread(llm.Config{
			Model:     "gpt-4o-mini",
			MaxTokens: 500,
		})
		require.NoError(t, err)

		// Add some conversation history
		thread.AddUserMessage(context.Background(), "What is the capital of France?", []string{}...)
		thread.messages = append(thread.messages, openai.ChatCompletionMessage{
			Role:    openai.ChatMessageRoleAssistant,
			Content: "The capital of France is Paris.",
		})

		// Compact the context
		err = thread.CompactContext(context.Background())
		require.NoError(t, err)

		// Verify thread is still functional by sending a new message
		thread.AddUserMessage(context.Background(), "What about Germany?", []string{}...)

		// Should now have 2 messages: the compact summary + new user message
		assert.Equal(t, 2, len(thread.messages))
		assert.Equal(t, openai.ChatMessageRoleUser, thread.messages[1].Role)
	})
}

func TestIsRetryableError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "nil error should not be retryable",
			err:      nil,
			expected: false,
		},
		{
			name: "4xx API error should be retryable",
			err: &openai.APIError{
				HTTPStatusCode: 400,
				Message:        "Bad Request",
			},
			expected: true,
		},
		{
			name: "5xx API error should be retryable",
			err: &openai.APIError{
				HTTPStatusCode: 500,
				Message:        "Internal Server Error",
			},
			expected: true,
		},
		{
			name: "429 rate limit should be retryable",
			err: &openai.APIError{
				HTTPStatusCode: 429,
				Message:        "Rate limit exceeded",
			},
			expected: true,
		},
		{
			name: "3xx API error should not be retryable",
			err: &openai.APIError{
				HTTPStatusCode: 301,
				Message:        "Moved Permanently",
			},
			expected: false,
		},
		{
			name: "2xx API error should not be retryable",
			err: &openai.APIError{
				HTTPStatusCode: 200,
				Message:        "OK",
			},
			expected: false,
		},
		{
			name:     "request error should be retryable",
			err:      &openai.RequestError{Err: errors.New("connection failed")},
			expected: true,
		},
		{
			name:     "context canceled should not be retryable",
			err:      context.Canceled,
			expected: false,
		},
		{
			name:     "context deadline exceeded should not be retryable",
			err:      context.DeadlineExceeded,
			expected: false,
		},
		{
			name:     "generic error should not be retryable",
			err:      errors.New("some other error"),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isRetryableError(tt.err)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestIsRetryableError_EdgeCases(t *testing.T) {
	t.Run("API error at boundary values", func(t *testing.T) {
		// Test edge cases for status code boundaries
		tests := []struct {
			statusCode int
			expected   bool
		}{
			{399, false}, // Just below 4xx
			{400, true},  // Start of 4xx
			{404, true},  // Common 4xx
			{499, true},  // End of 4xx
			{500, true},  // Start of 5xx
			{599, true},  // End of 5xx
			{600, false}, // Just above 5xx
		}

		for _, tt := range tests {
			err := &openai.APIError{
				HTTPStatusCode: tt.statusCode,
				Message:        "Test error",
			}
			result := isRetryableError(err)
			assert.Equal(t, tt.expected, result, "Status code %d should return %v", tt.statusCode, tt.expected)
		}
	})

	t.Run("wrapped context errors", func(t *testing.T) {
		// Test wrapped context errors
		wrappedCanceled := errors.New("operation failed: context canceled")
		assert.False(t, isRetryableError(wrappedCanceled), "Wrapped context errors should not be retryable based on error content")

		// But context errors should be detected properly when unwrapped
		assert.False(t, isRetryableError(context.Canceled))
		assert.False(t, isRetryableError(context.DeadlineExceeded))
	})
}

func TestGetPromptCacheHeaders(t *testing.T) {
	configWithManualCache := llm.Config{OpenAI: &llm.OpenAIConfig{ManualCache: true}}
	thread := &Thread{Thread: base.NewThread(configWithManualCache, "conv-test")}

	headers := thread.getPromptCacheHeaders(llm.MessageOpt{PromptCache: true})
	require.NotNil(t, headers)
	assert.Equal(t, "conv-test", headers["x-session-affinity"])

	thread.SetConversationID("")
	headersWithoutConversation := thread.getPromptCacheHeaders(llm.MessageOpt{PromptCache: true})
	assert.Nil(t, headersWithoutConversation)

	thread.SetConversationID("conv-test")
	noCacheHeaders := thread.getPromptCacheHeaders(llm.MessageOpt{PromptCache: false})
	assert.Nil(t, noCacheHeaders)

	thread.Config.OpenAI.ManualCache = false
	headersWithManualCacheDisabled := thread.getPromptCacheHeaders(llm.MessageOpt{PromptCache: true})
	assert.Nil(t, headersWithManualCacheDisabled)

	thread.Config.OpenAI = nil
	headersWithoutOpenAIConfig := thread.getPromptCacheHeaders(llm.MessageOpt{PromptCache: true})
	assert.Nil(t, headersWithoutOpenAIConfig)
}

func TestChatCompletionTracing(t *testing.T) {
	for _, tc := range []struct {
		name      string
		streaming bool
		retry     bool
		partial   bool
		cancel    bool
	}{
		{name: "nonstreaming retry", retry: true},
		{name: "streaming", streaming: true},
		{name: "incomplete stream", streaming: true, partial: true},
		{name: "cancellation", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, provider := telemetrytest.NewRecorder(t, false)
			collectMetrics := telemetrytest.NewMetricsRecorder(t)
			attempts := 0
			client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(req *http.Request) (*http.Response, error) {
				attempts++
				if tc.cancel {
					return nil, context.Canceled
				}
				if tc.retry && attempts == 1 {
					return jsonOpenAIResponse(http.StatusServiceUnavailable, `{"error":{"message":"retry","type":"server_error"}}`), nil
				}
				const usage = `"usage":{"prompt_tokens":20,"completion_tokens":8,"prompt_tokens_details":{"cached_tokens":7},"completion_tokens_details":{"reasoning_tokens":3}}`
				if tc.streaming {
					if tc.partial {
						return sseOpenAIResponse("data: {\"id\":\"response\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n"), nil
					}
					return sseOpenAIResponse(`data: {"id":"response","model":"actual","choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":"stop"}],` + usage + "}\n\ndata: [DONE]\n\n"), nil
				}
				return jsonOpenAIResponse(http.StatusOK, `{"id":"response","model":"actual","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],`+usage+`}`), nil
			}))
			thread := newTestOpenAIExchangeThread(client, llm.Config{
				Model: "primary", Retry: llm.RetryConfig{Attempts: 2, InitialDelay: 1, MaxDelay: 1},
			})
			thread.Usage.InputTokens = 999
			ctx, invocation := thread.CreateMessageSpan(t.Context(), provider.Tracer("test"), "private", llm.MessageOpt{})
			_, err := thread.createChatCompletionWithRetry(ctx, openai.ChatCompletionRequest{Model: "weak"}, &captureOpenAIStreamingHandler{}, tc.streaming, nil)
			thread.FinalizeMessageSpan(invocation, err)
			spans := recorder.Ended()
			require.Len(t, spans, 2, "retries must share one logical model span")
			model := spans[0]
			assert.Equal(t, "chat weak", model.Name())
			assert.Equal(t, invocation.SpanContext().SpanID(), model.Parent().SpanID())
			if tc.partial || tc.cancel {
				require.Error(t, err)
				assert.Equal(t, codes.Error, model.Status().Code)
			} else {
				require.NoError(t, err)
				assert.Equal(t, codes.Ok, model.Status().Code)
				assert.Contains(t, model.Attributes(), attribute.Int("gen_ai.usage.input_tokens", 20))
				assert.Contains(t, model.Attributes(), attribute.Int("gen_ai.usage.output_tokens", 8))
				assert.Contains(t, model.Attributes(), attribute.Int("gen_ai.usage.cache_read.input_tokens", 7))
				assert.Contains(t, model.Attributes(), attribute.Int("gen_ai.usage.reasoning.output_tokens", 3))
				assert.Contains(t, model.Attributes(), attribute.String("gen_ai.response.model", "actual"))
			}
			if tc.retry {
				assert.Equal(t, 2, attempts)
			}
			metrics := collectMetrics()
			require.Contains(t, metrics, "kodelet.model.calls")
			calls := metrics["kodelet.model.calls"].Data.(metricdata.Sum[int64])
			require.Len(t, calls.DataPoints, 1)
			assert.EqualValues(t, 1, calls.DataPoints[0].Value, "HTTP retries share one logical call")
		})
	}
}

type privacyOpenAITool struct{ testOpenAITool }

func (*privacyOpenAITool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{Result: "private-tool-output"}
}

func TestOpenAIToolLoopTracingPrivacy(t *testing.T) {
	for _, capture := range []bool{false, true} {
		t.Run("capture="+strconv.FormatBool(capture), func(t *testing.T) {
			recorder, provider := telemetrytest.NewRecorder(t, capture)
			client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(*http.Request) (*http.Response, error) {
				return jsonOpenAIResponse(http.StatusOK, `{
  "id":"response", "model":"model",
  "choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call-1","type":"function","function":{"name":"privacy_tool","arguments":"{\"value\":\"private-tool-input\"}"}}]},"finish_reason":"tool_calls"}],
  "usage":{"prompt_tokens":1,"completion_tokens":1}
}`), nil
			}))
			thread := newTestOpenAIExchangeThread(client, llm.Config{Model: "model"})
			thread.SetState(tools.NewBasicState(t.Context(), tools.WithExtensionTools([]tooltypes.Tool{
				&privacyOpenAITool{testOpenAITool{name: "privacy_tool"}},
			})))
			ctx, invocation := thread.CreateMessageSpan(t.Context(), provider.Tracer("test"), "", llm.MessageOpt{})
			_, toolsUsed, err := thread.processMessageExchange(ctx, &captureOpenAIMessageHandler{}, "model", 100, llm.MessageOpt{DisableUsageLog: true})
			require.NoError(t, err)
			require.True(t, toolsUsed)
			assert.Contains(t, thread.messages[len(thread.messages)-1].Content, "private-tool-output")
			thread.FinalizeMessageSpan(invocation, nil)
			telemetrytest.AssertToolTracePrivacy(t, recorder.Ended(), "privacy_tool", "private-tool-input", "private-tool-output", capture)
		})
	}
}

func TestGetExtraHeadersAddsCopilotInitiatorAndManualCache(t *testing.T) {
	config := llm.Config{OpenAI: &llm.OpenAIConfig{ManualCache: true}}
	thread := &Thread{
		Thread:     base.NewThread(config, "conv-test"),
		useCopilot: true,
	}

	headers := thread.getExtraHeaders(llm.MessageOpt{PromptCache: true, Initiator: "agent"})
	require.NotNil(t, headers)
	assert.Equal(t, "agent", headers["X-Initiator"])
	assert.Equal(t, "conv-test", headers["x-session-affinity"])

	headers = thread.getExtraHeaders(llm.MessageOpt{})
	require.NotNil(t, headers)
	assert.Equal(t, "user", headers["X-Initiator"])
}

func TestUsageMetricsRecordPerResponseIncrements(t *testing.T) {
	collectMetrics := telemetrytest.NewMetricsRecorder(t)
	thread := &Thread{
		Thread: base.NewThread(llm.Config{Model: "primary"}, "private-conversation"),
	}
	thread.customPricing = llm.CustomPricing{
		"call-model": {
			Input:                  1,
			CachedInput:            0.1,
			Output:                 2,
			LongContextInput:       3,
			LongContextCachedInput: 0.3,
			LongContextOutput:      4,
			LongContextThreshold:   80,
		},
	}
	thread.Usage.InputTokens = 10000
	thread.Usage.InputCost = 1000
	for range 2 {
		thread.updateUsage(openai.Usage{
			PromptTokens:     100,
			CompletionTokens: 40,
			PromptTokensDetails: &openai.PromptTokensDetails{
				CachedTokens: 60,
			},
		}, "call-model")
	}
	thread.AggregateSubagentUsage(llm.Usage{
		InputTokens: 5000,
		InputCost:   500,
	})

	metrics := collectMetrics()
	require.Contains(t, metrics, "kodelet.model.tokens")
	usage := metrics["kodelet.model.tokens"].Data.(metricdata.Sum[int64])
	tokens := map[string]int64{}
	for _, point := range usage.DataPoints {
		tokenType, _ := point.Attributes.Value("token.type")
		provider, _ := point.Attributes.Value("gen_ai.provider.name")
		model, _ := point.Attributes.Value("gen_ai.request.model")
		assert.Equal(t, "openai", provider.AsString())
		assert.Equal(t, "call-model", model.AsString())
		tokens[tokenType.AsString()] += point.Value
	}
	assert.Equal(t, map[string]int64{
		"input":      80,
		"output":     80,
		"cache_read": 120,
	}, tokens)
	require.Contains(t, metrics, "kodelet.model.cost")
	cost := metrics["kodelet.model.cost"].Data.(metricdata.Sum[float64])
	require.Len(t, cost.DataPoints, 1)
	assert.InDelta(t, 2*(40*3+60*0.3+40*4), cost.DataPoints[0].Value, 1e-12)
}

func TestUpdateUsageWithCachedTokens(t *testing.T) {
	thread := &Thread{Thread: base.NewThread(llm.Config{}, "conv-test")}
	thread.customPricing = llm.CustomPricing{
		"test-model": {
			Input:         0.000001,
			CachedInput:   0.00000025,
			Output:        0.000002,
			ContextWindow: 128000,
		},
	}

	thread.updateUsage(openai.Usage{
		PromptTokens:     100,
		CompletionTokens: 40,
		PromptTokensDetails: &openai.PromptTokensDetails{
			CachedTokens: 60,
		},
	}, "test-model")

	usage := thread.GetUsage()
	assert.Equal(t, 40, usage.InputTokens)
	assert.Equal(t, 60, usage.CacheReadInputTokens)
	assert.Equal(t, 40, usage.OutputTokens)
	assert.InDelta(t, 0.00004, usage.InputCost, 1e-12)
	assert.InDelta(t, 0.000015, usage.CacheReadCost, 1e-12)
	assert.InDelta(t, 0.00008, usage.OutputCost, 1e-12)
}

func TestUpdateUsageUsesLongContextPricing(t *testing.T) {
	thread := &Thread{Thread: base.NewThread(llm.Config{}, "conv-test")}
	thread.customPricing = llm.CustomPricing{
		"test-model": {
			Input:                  1,
			CachedInput:            0.1,
			Output:                 2,
			LongContextInput:       3,
			LongContextCachedInput: 0.3,
			LongContextOutput:      4,
			LongContextThreshold:   272_000,
			ContextWindow:          1_050_000,
		},
	}

	thread.updateUsage(openai.Usage{
		PromptTokens:     272_001,
		CompletionTokens: 10,
		PromptTokensDetails: &openai.PromptTokensDetails{
			CachedTokens: 1,
		},
	}, "test-model")

	usage := thread.GetUsage()
	assert.Equal(t, 272000, usage.InputTokens)
	assert.Equal(t, 1, usage.CacheReadInputTokens)
	assert.Equal(t, 10, usage.OutputTokens)
	assert.Equal(t, float64(272000)*3, usage.InputCost)
	assert.Equal(t, 0.3, usage.CacheReadCost)
	assert.Equal(t, 40.0, usage.OutputCost)
	assert.Equal(t, 1_050_000, usage.MaxContextWindow)
}

func TestOpenAIThreadDeterministicHelperBranches(t *testing.T) {
	cfg := llm.Config{Model: "custom-reasoning", OpenAI: &llm.OpenAIConfig{ManualCache: true}}
	thread := &Thread{
		Thread:       base.NewThread(cfg, "conv-helper"),
		customModels: &llm.CustomModels{Reasoning: []string{"custom-reasoning"}},
		customPricing: llm.CustomPricing{
			"priced-model": {Input: 1, Output: 2, ContextWindow: 3},
		},
	}

	assert.True(t, thread.isReasoningModelDynamic("custom-reasoning"))
	assert.False(t, thread.isReasoningModelDynamic("gpt-5.5"), "custom model list should override built-in reasoning list")
	pricing, ok := thread.getPricing("priced-model")
	require.True(t, ok)
	assert.Equal(t, 3, pricing.ContextWindow)
	_, ok = thread.getPricing("missing-model")
	assert.False(t, ok)

	assert.False(t, isToolResultMessage(openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant}))
	assert.True(t, isToolResultMessage(openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool}))

	thread.messages = []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleSystem, Content: "system"},
		{Role: openai.ChatMessageRoleUser, Content: "hello"},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "call-1", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "bash", Arguments: `{"command":"pwd"}`}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call-1", Content: "ok"},
	}
	messages, err := thread.GetMessages()
	require.NoError(t, err)
	require.Len(t, messages, 3)
	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "hello", messages[0].Content)
	assert.Equal(t, "assistant", messages[1].Role)
	assert.Contains(t, messages[1].Content, "call-1")
	assert.Equal(t, "tool", messages[2].Role)
	assert.Equal(t, "ok", messages[2].Content)

	state := tools.NewBasicState(context.Background(), tools.WithExtensionTools([]tooltypes.Tool{&testOpenAITool{name: "extra"}}))
	thread.SetState(state)
	assert.Contains(t, toolNamesForOpenAITest(thread.tools(llm.MessageOpt{})), "extra")
	assert.Empty(t, thread.tools(llm.MessageOpt{NoToolUse: true}))

	followup := openAIChatFollowupImageMessage(nil)
	assert.Nil(t, followup)
}

func TestOpenAIProcessImageAndClientHelpers(t *testing.T) {
	thread := &Thread{}

	urlPart, err := thread.processImageURL("https://example.com/image.png")
	require.NoError(t, err)
	require.NotNil(t, urlPart.ImageURL)
	assert.Equal(t, "https://example.com/image.png", urlPart.ImageURL.URL)
	assert.Equal(t, openai.ChatMessagePartTypeImageURL, urlPart.Type)

	_, err = thread.processImageURL("http://example.com/insecure.png")
	require.Error(t, err)

	dataPart, err := thread.processImageDataURL("data:image/png;base64,aGVsbG8=")
	require.NoError(t, err)
	assert.Equal(t, "data:image/png;base64,aGVsbG8=", dataPart.ImageURL.URL)

	tmpDir := t.TempDir()
	imagePath := filepath.Join(tmpDir, "pixel.png")
	require.NoError(t, os.WriteFile(imagePath, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, 0o644))
	filePart, err := thread.processImageFile(imagePath)
	require.NoError(t, err)
	require.NotNil(t, filePart.ImageURL)
	assert.True(t, strings.HasPrefix(filePart.ImageURL.URL, "data:image/png;base64,"))
	_, err = thread.processImageFile(filepath.Join(tmpDir, "missing.png"))
	require.Error(t, err)

	injecting := &headerInjectingHTTPClient{
		base: roundTripHTTPDoer(func(req *http.Request) (*http.Response, error) {
			assert.Equal(t, "original", req.Header.Get("X-Original"))
			assert.Equal(t, "injected", req.Header.Get("X-Test"))
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)}, nil
		}),
		headers: map[string]string{"X-Test": "injected"},
	}
	req := httptest.NewRequest(http.MethodGet, "https://example.com", nil)
	req.Header.Set("X-Original", "original")
	resp, err := injecting.Do(req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, req.Header.Get("X-Test"), "original request should not be mutated")

	t.Setenv("OPENAI_API_KEY", "test-key")
	cfg := llm.Config{OpenAI: &llm.OpenAIConfig{BaseURL: "https://openai.example/v1"}}
	thread = &Thread{Thread: base.NewThread(cfg, "conv-helper")}
	clientConfig := thread.buildClientConfig()
	assert.Equal(t, "https://openai.example/v1", clientConfig.BaseURL)
	require.NotNil(t, clientConfig.HTTPClient)
	assert.Same(t, thread.client, thread.chatClientWithHeaders(nil))
	assert.Same(t, thread.client, thread.chatClientWithHeaders(map[string]string{}))

	thread.client = openai.NewClientWithConfig(clientConfig)
	withHeaders := thread.chatClientWithHeaders(map[string]string{"X-Session-Affinity": "conv-helper"})
	assert.NotSame(t, thread.client, withHeaders)
}

func TestOpenAIProcessMessageExchangeTextResponse(t *testing.T) {
	var capturedRequest openai.ChatCompletionRequest
	client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(req *http.Request) (*http.Response, error) {
		capturedRequest = decodeOpenAIChatRequest(t, req)
		return jsonOpenAIResponse(http.StatusOK, `{
			"id":"chatcmpl-test",
			"model":"gpt-4o",
			"choices":[{"index":0,"message":{"role":"assistant","content":"hello","reasoning_content":"thinking"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}
		}`), nil
	}))
	thread := newTestOpenAIExchangeThread(client, llm.Config{
		Model:     "gpt-4o",
		MaxTokens: 64,
		OpenAI:    &llm.OpenAIConfig{ServiceTier: llm.OpenAIServiceTierFast},
	})
	thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}
	handler := &captureOpenAIMessageHandler{}

	output, toolsUsed, err := thread.processMessageExchange(context.Background(), handler, "gpt-4o", 64, llm.MessageOpt{DisableUsageLog: true})

	require.NoError(t, err)
	assert.False(t, toolsUsed)
	assert.Equal(t, "hello", output)
	assert.Equal(t, []string{"hello"}, handler.texts)
	assert.Equal(t, []string{"thinking"}, handler.thinking)
	assert.Equal(t, openai.ServiceTierPriority, capturedRequest.ServiceTier)
	assert.Empty(t, capturedRequest.Verbosity)
	assert.Equal(t, 64, capturedRequest.MaxTokens)
	require.Len(t, capturedRequest.Messages, 1)
	assert.Equal(t, "hi", capturedRequest.Messages[0].Content)
	assert.Equal(t, 7, thread.GetUsage().InputTokens)
	assert.Equal(t, 3, thread.GetUsage().OutputTokens)
	breakdown := thread.GetUsage().ContextBreakdown
	require.NotNil(t, breakdown)
	assert.Equal(t, 1, breakdown.InputTextTokens)
	assert.Equal(t, 2, breakdown.OutputTextTokens)
	assert.Zero(t, breakdown.OtherTokens)
	require.NotNil(t, breakdown.ThinkingTokens)
	assert.Equal(t, 2, *breakdown.ThinkingTokens, "replayed reasoning text provides a fallback estimate")
	assert.Empty(t, thread.GetUsage().ContextThinkingByResponse, "fallback is not reported token usage")
	assert.Equal(t, "off", breakdown.CodeMode)
	require.Len(t, handler.usage, 1)
	assert.Equal(t, breakdown, handler.usage[0].ContextBreakdown)
	require.Len(t, thread.messages, 2)
	assert.Equal(t, openai.ChatMessageRoleAssistant, thread.messages[1].Role)
}

func TestOpenAIProcessMessageExchangeThinking(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		for _, test := range []struct {
			name, details, reasoning string
			tokens                   int
			reported                 bool
		}{
			{name: "reported", details: `,"completion_tokens_details":{"reasoning_tokens":7}`, reasoning: "thinking", tokens: 7, reported: true},
			{name: "reported zero", details: `,"completion_tokens_details":{"reasoning_tokens":0}`, reasoning: "thinking", reported: true},
			{name: "absent details with replayed reasoning", reasoning: "thinking", tokens: 2},
			{name: "null details with replayed reasoning", details: `,"completion_tokens_details":null`, reasoning: "thinking", tokens: 2},
			{name: "unavailable"},
			// The SDK cannot distinguish an empty details object from an explicit zero.
			{name: "empty details follow SDK zero semantics", details: `,"completion_tokens_details":{}`, reasoning: "thinking", reported: true},
		} {
			t.Run(fmt.Sprintf("stream=%t/%s", streaming, test.name), func(t *testing.T) {
				calls := 0
				client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(req *http.Request) (*http.Response, error) {
					request := decodeOpenAIChatRequest(t, req)
					if calls > 0 {
						assert.Equal(t, test.reasoning, request.Messages[len(request.Messages)-1].ReasoningContent, "fallback measures reasoning actually replayed")
					}
					calls++
					usage := fmt.Sprintf(`{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30%s}`, test.details)
					if streaming {
						return sseOpenAIResponse(fmt.Sprintf(`data: {"id":"response-%d","model":"gpt-4o","choices":[{"index":0,"delta":{"content":"text","reasoning_content":%q},"finish_reason":"stop"}]}

data: {"id":"response-%d","model":"gpt-4o","choices":[],"usage":%s}

data: [DONE]

`, calls, test.reasoning, calls, usage)), nil
					}
					return jsonOpenAIResponse(http.StatusOK, fmt.Sprintf(`{
						"id":"response-%d",
						"model":"gpt-4o",
						"choices":[{"index":0,"message":{"role":"assistant","content":"text","reasoning_content":%q},"finish_reason":"stop"}],
						"usage":%s
					}`, calls, test.reasoning, usage)), nil
				}))
				thread := newTestOpenAIExchangeThread(client, llm.Config{Model: "gpt-4o"})
				thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "user"}}
				var handler llm.MessageHandler = &captureOpenAIMessageHandler{}
				if streaming {
					handler = &captureOpenAIStreamingHandler{}
				}
				for turn := 1; turn <= 2; turn++ {
					_, _, err := thread.processMessageExchange(t.Context(), handler, "gpt-4o", 64, llm.MessageOpt{DisableUsageLog: true})
					require.NoError(t, err)
					usage := thread.GetUsage()
					breakdown := usage.ContextBreakdown
					require.NotNil(t, breakdown)
					if test.reported || test.reasoning != "" {
						require.NotNil(t, breakdown.ThinkingTokens)
						assert.Equal(t, turn*test.tokens, *breakdown.ThinkingTokens)
					} else {
						assert.Nil(t, breakdown.ThinkingTokens)
					}
					if test.reported {
						assert.Len(t, usage.ContextThinkingByResponse, turn)
						assert.Equal(t, test.tokens, usage.ContextThinkingByResponse[fmt.Sprintf("response-%d", turn)])
					} else {
						assert.Empty(t, usage.ContextThinkingByResponse)
					}
					assert.Equal(t, 1+turn+turn*test.tokens, breakdown.TotalTokens, "thinking is included once")
					assert.Equal(t, turn*20, usage.OutputTokens, "thinking is already included in billed output")
				}
			})
		}
	}
}

func TestOpenAIProcessMessageExchangeIgnoresConfiguredTextVerbosity(t *testing.T) {
	var capturedRequest openai.ChatCompletionRequest
	var capturedBody string
	client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(req *http.Request) (*http.Response, error) {
		capturedRequest, capturedBody = decodeOpenAIChatRequestWithBody(t, req)
		return jsonOpenAIResponse(http.StatusOK, `{
			"id":"chatcmpl-test",
			"model":"gpt-5",
			"choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}
		}`), nil
	}))
	thread := newTestOpenAIExchangeThread(client, llm.Config{
		Model: "gpt-5",
		OpenAI: &llm.OpenAIConfig{
			TextVerbosity: llm.OpenAITextVerbosityHigh,
		},
	})
	thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}

	_, _, err := thread.processMessageExchange(context.Background(), &captureOpenAIMessageHandler{}, "gpt-5", 64, llm.MessageOpt{DisableUsageLog: true})

	require.NoError(t, err)
	assert.Empty(t, capturedRequest.Verbosity)
	assert.NotContains(t, capturedBody, `"verbosity"`)
}

func TestOpenAIProcessMessageExchangeStreamingHandlerSkipsFullTextCallbacks(t *testing.T) {
	client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(_ *http.Request) (*http.Response, error) {
		return sseOpenAIResponse("data: {\"id\":\"chatcmpl-stream\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"stream thinking\"}}]}\n\n" +
			"data: {\"id\":\"chatcmpl-stream\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"streamed\"},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"id\":\"chatcmpl-stream\",\"model\":\"gpt-4o\",\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\n\n" +
			"data: [DONE]\n\n"), nil
	}))
	thread := newTestOpenAIExchangeThread(client, llm.Config{Model: "gpt-4o"})
	thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}
	handler := &captureOpenAIStreamingHandler{}

	output, toolsUsed, err := thread.processMessageExchange(context.Background(), handler, "gpt-4o", 32, llm.MessageOpt{DisableUsageLog: true})

	require.NoError(t, err)
	assert.False(t, toolsUsed)
	assert.Equal(t, "streamed", output)
	assert.Empty(t, handler.texts)
	assert.Empty(t, handler.thinking)
	assert.Equal(t, []string{"streamed"}, handler.textDeltas)
	assert.Equal(t, []string{"stream thinking"}, handler.thinkingDeltas)
	assert.Equal(t, 1, handler.thinkingStarts)
	assert.Equal(t, 1, handler.thinkingBlockEnds)
	assert.Equal(t, 1, handler.contentBlockEnds)
}

func TestRecipeRestrictsAdvertisedTools(t *testing.T) {
	var request openai.ChatCompletionRequest
	client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(req *http.Request) (*http.Response, error) {
		request = decodeOpenAIChatRequest(t, req)
		return jsonOpenAIResponse(http.StatusOK, `{
			"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]
		}`), nil
	}))
	config := llm.Config{Model: "gpt-4o", AllowedTools: []string{"bash", "file_read"}}
	thread := newTestOpenAIExchangeThread(client, config)
	thread.SetState(tools.NewBasicState(t.Context(), tools.WithLLMConfig(config), tools.WithMainTools()))
	thread.SetCommandConfig(llm.Config{RecipeName: "limited", AllowedTools: []string{"bash"}, RecipeToolRestriction: true})
	_, _, err := thread.processMessageExchange(t.Context(), &captureOpenAIMessageHandler{}, config.Model, 32, llm.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)
	require.Len(t, request.Tools, 1)
	assert.Equal(t, "bash", request.Tools[0].Function.Name)
}

func TestOpenAIProcessMessageExchangeToolCall(t *testing.T) {
	client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(_ *http.Request) (*http.Response, error) {
		return jsonOpenAIResponse(http.StatusOK, `{
			"id":"chatcmpl-tool",
			"model":"gpt-4o",
			"choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call-1","type":"function","function":{"name":"missing_tool","arguments":"{}"}}]},"finish_reason":"tool_calls"}],
			"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}
		}`), nil
	}))
	thread := newTestOpenAIExchangeThread(client, llm.Config{Model: "gpt-4o"})
	thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "use tool"}}
	handler := &captureOpenAIMessageHandler{}

	output, toolsUsed, err := thread.processMessageExchange(context.Background(), handler, "gpt-4o", 32, llm.MessageOpt{DisableUsageLog: true})

	require.NoError(t, err)
	assert.True(t, toolsUsed)
	assert.Empty(t, output)
	assert.Equal(t, []string{"call-1:missing_tool:{}"}, handler.toolUses)
	require.Len(t, handler.toolResults, 1)
	assert.Contains(t, handler.toolResults[0].GetError(), "failed to find tool")
	results := thread.GetStructuredToolResults()
	assert.Contains(t, results, "call-1")
	require.Len(t, thread.messages, 3)
	assert.Equal(t, openai.ChatMessageRoleTool, thread.messages[2].Role)
	assert.Equal(t, "call-1", thread.messages[2].ToolCallID)
	breakdown := thread.GetUsage().ContextBreakdown
	require.NotNil(t, breakdown)
	require.Len(t, breakdown.Tools, 1)
	assert.Equal(t, "missing_tool", breakdown.Tools[0].Name)
	assert.Equal(t, 1, breakdown.Tools[0].Calls)
	assert.Equal(t, 1, breakdown.Tools[0].InputTokens)
	assert.Greater(t, breakdown.Tools[0].OutputTokens, 0)
	require.Len(t, handler.usage, 2)
	assert.Zero(t, handler.usage[0].ContextBreakdown.Tools[0].OutputTokens)
	assert.Equal(t, breakdown, handler.usage[1].ContextBreakdown)
}

func TestOpenAIProcessMessageExchangeErrorBranches(t *testing.T) {
	t.Run("api error is wrapped", func(t *testing.T) {
		client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(_ *http.Request) (*http.Response, error) {
			return jsonOpenAIResponse(http.StatusBadRequest, `{"error":{"message":"bad request","type":"invalid_request_error"}}`), nil
		}))
		thread := newTestOpenAIExchangeThread(client, llm.Config{Model: "gpt-4o", Retry: llm.RetryConfig{Attempts: 1}})
		thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}

		_, _, err := thread.processMessageExchange(context.Background(), &captureOpenAIMessageHandler{}, "gpt-4o", 32, llm.MessageOpt{DisableUsageLog: true})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "error sending message to OpenAI")
	})

	t.Run("empty choices", func(t *testing.T) {
		client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(_ *http.Request) (*http.Response, error) {
			return jsonOpenAIResponse(http.StatusOK, `{"id":"chatcmpl-empty","model":"gpt-4o","choices":[],"usage":{}}`), nil
		}))
		thread := newTestOpenAIExchangeThread(client, llm.Config{Model: "gpt-4o"})
		thread.messages = []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}

		_, _, err := thread.processMessageExchange(context.Background(), &captureOpenAIMessageHandler{}, "gpt-4o", 32, llm.MessageOpt{DisableUsageLog: true})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "no response choices")
	})
}

func TestOpenAISendMessageTextResponse(t *testing.T) {
	var capturedRequest openai.ChatCompletionRequest
	client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(req *http.Request) (*http.Response, error) {
		capturedRequest = decodeOpenAIChatRequest(t, req)
		return jsonOpenAIResponse(http.StatusOK, `{
			"id":"chatcmpl-send",
			"model":"gpt-4o",
			"choices":[{"index":0,"message":{"role":"assistant","content":"send response"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":11,"completion_tokens":5,"total_tokens":16}
		}`), nil
	}))
	config := llm.Config{
		Model:        "gpt-4o",
		MaxTokens:    128,
		WeakModel:    "gpt-4o-mini",
		AllowedTools: []string{tools.NoToolsMarker},
	}
	thread := newTestOpenAIExchangeThread(client, config)
	handler := &captureOpenAIMessageHandler{}

	output, err := thread.SendMessage(context.Background(), "hello", handler, llm.MessageOpt{
		MaxTurns:        1,
		DisableUsageLog: true,
		UseWeakModel:    true,
	})

	require.NoError(t, err)
	assert.Equal(t, "send response", output)
	assert.Equal(t, []string{"send response"}, handler.texts)
	assert.Equal(t, 1, handler.done)
	assert.Equal(t, "gpt-4o-mini", capturedRequest.Model)
	assert.Equal(t, 128, capturedRequest.MaxTokens)
	require.Len(t, capturedRequest.Messages, 2)
	assert.Equal(t, openai.ChatMessageRoleSystem, capturedRequest.Messages[0].Role)
	assert.Equal(t, openai.ChatMessageRoleUser, capturedRequest.Messages[1].Role)
	assert.Equal(t, 11, thread.GetUsage().InputTokens)
	assert.Equal(t, 5, thread.GetUsage().OutputTokens)
	require.Len(t, thread.messages, 3)
	assert.Equal(t, openai.ChatMessageRoleSystem, thread.messages[0].Role)
	assert.Equal(t, openai.ChatMessageRoleUser, thread.messages[1].Role)
	assert.Equal(t, openai.ChatMessageRoleAssistant, thread.messages[2].Role)
}

func TestOpenAISendMessageRestoresMessagesWhenNoSaveConversation(t *testing.T) {
	var thread *Thread
	client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(req *http.Request) (*http.Response, error) {
		assert.True(t, thread.ConversationForkBlocked())
		forkedID, forkErr := thread.ForkConversation(req.Context())
		require.ErrorIs(t, forkErr, llm.ErrConversationForkUnavailable)
		assert.Empty(t, forkedID)
		return jsonOpenAIResponse(http.StatusOK, `{
			"id":"chatcmpl-nosave",
			"model":"gpt-4o",
			"choices":[{"index":0,"message":{"role":"assistant","content":"temporary response"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":1,"completion_tokens":10,"total_tokens":11,"completion_tokens_details":{"reasoning_tokens":9}}
		}`), nil
	}))
	thread = newTestOpenAIExchangeThread(client, llm.Config{
		Model:        "gpt-4o",
		AllowedTools: []string{tools.NoToolsMarker},
	})
	store := &MockConversationStore{}
	thread.Store = store
	thread.Persisted = true
	originalMessages := []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "previous"}}
	thread.messages = append([]openai.ChatCompletionMessage(nil), originalMessages...)
	thread.SetContextBreakdown(base.EstimateContextBreakdown(nil, nil, thread.messages, "off"))
	thread.RecordContextThinking("previous", 17)
	originalUsage := thread.GetUsage()
	handler := &captureOpenAIMessageHandler{}

	output, err := thread.SendMessage(context.Background(), "transient", handler, llm.MessageOpt{
		MaxTurns:           1,
		NoSaveConversation: true,
		DisableUsageLog:    true,
	})

	require.NoError(t, err)
	assert.Equal(t, "temporary response", output)
	assert.Equal(t, 1, handler.done)
	assert.Equal(t, originalMessages, thread.messages)
	assert.Empty(t, store.SavedRecords)
	assert.False(t, thread.ConversationForkBlocked())
	usage := thread.GetUsage()
	assert.Equal(t, originalUsage.ContextBreakdown, usage.ContextBreakdown)
	assert.Equal(t, originalUsage.ContextThinkingByResponse, usage.ContextThinkingByResponse)
	assert.Equal(t, 10, usage.OutputTokens, "no-save still bills the temporary response")
	require.NotEmpty(t, handler.usage)
	assert.Equal(t, 26, *handler.usage[0].ContextBreakdown.ThinkingTokens, "temporary thinking is counted while running")
}

type terminationOutcomeEnvironment struct {
	agentenv.UtilityEnvironment
	outcomes      []llm.AgentRunOutcome
	turnFollowUps bool
	followUps     []extensions.FollowUpMessage
	turnEnds      int
	agentEnds     int
	cancelAt      string
	cancel        context.CancelFunc
}

func (e *terminationOutcomeEnvironment) DispatchTurnEnd(ctx context.Context, _ string, turn int) ([]extensions.FollowUpMessage, error) {
	e.turnEnds++
	if e.cancelAt == "turn.end" {
		e.cancel()
		return nil, ctx.Err()
	}
	if !e.turnFollowUps {
		return nil, nil
	}
	if e.followUps != nil {
		return e.followUps, nil
	}
	return []extensions.FollowUpMessage{{FollowUp: extensions.FollowUp{Text: "continue", Visibility: "hidden", Key: "mailbox", Revision: int64(turn)}, ExtensionID: "test"}}, nil
}

func (e *terminationOutcomeEnvironment) DispatchAgentEnd(ctx context.Context, _ []llm.Message) ([]extensions.FollowUpMessage, error) {
	e.agentEnds++
	if e.cancelAt == "agent.end" {
		e.cancel()
		return nil, ctx.Err()
	}
	if e.turnFollowUps {
		return nil, nil
	}
	if e.followUps != nil {
		return e.followUps, nil
	}
	// Keep requesting follow-ups so successful exchanges reach the turn limit.
	return []extensions.FollowUpMessage{{FollowUp: extensions.FollowUp{Text: "continue"}, ExtensionID: "test"}}, nil
}

func (e *terminationOutcomeEnvironment) CloseWithOutcome(ctx context.Context, outcome llm.AgentRunOutcome) error {
	e.outcomes = append(e.outcomes, outcome)
	return e.Close(ctx)
}

func newFollowUpTestThread(onRequest func()) *Thread {
	client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(_ *http.Request) (*http.Response, error) {
		onRequest()
		return jsonOpenAIResponse(http.StatusOK, `{
			"id":"chatcmpl-review","model":"gpt-4o",
			"choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}]
		}`), nil
	}))
	return newTestOpenAIExchangeThread(client, llm.Config{Provider: "openai", Model: "gpt-4o"})
}

func TestOpenAIEndHookTurnBudgetPersistsRevisions(t *testing.T) {
	for _, hook := range []string{"turn.end", "agent.end"} {
		t.Run(hook, func(t *testing.T) {
			t.Setenv("KODELET_BASE_PATH", t.TempDir())
			require.NoError(t, db.RunMigrations(t.Context(), migrations.All()))
			store := conversations.NewConversationStore(dbtest.OpenDefault(t))

			for run, phase := range []struct {
				revision  int64
				maxTurns  int
				requests  int
				watermark string
			}{
				{revision: 41, maxTurns: 3, requests: 2, watermark: "41"},
				{revision: 42, maxTurns: 1, requests: 1, watermark: "41"},
				{revision: 42, maxTurns: 0, requests: 2, watermark: "42"},
			} {
				followUps := []extensions.FollowUpMessage{{
					ExtensionID: "review",
					FollowUp: extensions.FollowUp{
						Text: fmt.Sprintf("review revision %d", phase.revision),
						Key:  "review", Revision: phase.revision, Visibility: "hidden",
					},
				}}
				environment := &terminationOutcomeEnvironment{turnFollowUps: hook == "turn.end", followUps: followUps}
				requests := 0
				thread := newFollowUpTestThread(func() { requests++ })
				thread.Store, thread.Persisted = store, true
				if run > 0 {
					require.NoError(t, thread.loadConversation(t.Context()))
				}
				thread.SetEnvironment(environment)
				handler := &captureOpenAIMessageHandler{}
				_, err := thread.SendMessage(t.Context(), "hello", handler, llm.MessageOpt{
					MaxTurns: phase.maxTurns, DisableUsageLog: true,
				})
				require.NoError(t, err)
				assert.Equal(t, phase.requests, requests, "run %d", run)
				assert.Equal(t, requests, environment.turnEnds, "turn.end observes every completed iteration")
				assert.Positive(t, environment.agentEnds, "agent.end still observes the final iteration")
				require.Len(t, environment.outcomes, 1)
				assert.Equal(t, llm.AgentRunStatusSucceeded, environment.outcomes[0].Status)
				assert.False(t, environment.IsOpen())
				assert.Equal(t, 1, handler.done)
				assert.Equal(t, llm.AgentRunReasonCompleted, environment.outcomes[0].Reason)

				record, err := store.Load(t.Context(), thread.ConversationID)
				require.NoError(t, err)
				wantRevisions := fmt.Sprintf(`{"review":{"review":%q}}`, phase.watermark)
				for _, metadata := range []map[string]any{thread.GetMetadata(), record.Metadata} {
					revisions, err := json.Marshal(metadata[base.FollowUpRevisionsMetadataKey])
					require.NoError(t, err)
					assert.JSONEq(t, wantRevisions, string(revisions), "run %d", run)
				}
				assert.Equal(t, 1, strings.Count(string(record.RawMessages), "review revision 41"))
				if run < 2 {
					assert.NotContains(t, string(record.RawMessages), "review revision 42", "the rejected revision must not enter persisted history")
				} else {
					assert.Equal(t, 1, strings.Count(string(record.RawMessages), "review revision 42"), "the same revision is accepted after reloading with budget")
				}
			}
		})
	}
}

func TestOpenAIEndHookCheckpointFailureStopsBeforeNextRequest(t *testing.T) {
	for _, hook := range []string{"turn.end", "agent.end"} {
		t.Run(hook, func(t *testing.T) {
			t.Setenv("KODELET_BASE_PATH", t.TempDir())
			sentinel := errors.New("checkpoint unavailable")
			require.NoError(t, db.RunMigrations(t.Context(), migrations.All()))
			followUps := []extensions.FollowUpMessage{{
				ExtensionID: "review",
				FollowUp:    extensions.FollowUp{Text: "review notification", Key: "review", Revision: 42, Visibility: "hidden"},
			}}
			environment := &terminationOutcomeEnvironment{turnFollowUps: hook == "turn.end", followUps: followUps}
			store := &MockConversationStore{SaveErr: sentinel}
			requests := 0
			thread := newFollowUpTestThread(func() { requests++ })
			thread.Store, thread.Persisted = store, true
			thread.SetEnvironment(environment)
			_, err := thread.SendMessage(t.Context(), "hello", &captureOpenAIMessageHandler{}, llm.MessageOpt{
				MaxTurns: 3, DisableUsageLog: true,
			})
			require.ErrorIs(t, err, sentinel)
			require.ErrorContains(t, err, "failed to checkpoint extension follow-ups")
			assert.Equal(t, 1, requests, "an uncheckpointed follow-up must never reach another provider request")
			require.NotEmpty(t, store.SavedRecords)
			record := store.SavedRecords[len(store.SavedRecords)-1]
			assert.Contains(t, string(record.RawMessages), "review notification", "the failed save must be the follow-up checkpoint")
			assert.Equal(t, map[string]map[string]string{"review": {"review": "42"}}, record.Metadata[base.FollowUpRevisionsMetadataKey])
			require.Len(t, environment.outcomes, 1)
			assert.Equal(t, llm.AgentRunStatusFailed, environment.outcomes[0].Status)
			assert.Equal(t, llm.AgentRunReasonError, environment.outcomes[0].Reason)
			assert.False(t, environment.IsOpen())
		})
	}
}

func TestOpenAIReportsTerminationOutcome(t *testing.T) {
	for _, test := range []struct {
		name          string
		providerErr   error
		status        llm.AgentRunStatus
		reason        llm.AgentRunReason
		requests      int
		turnFollowUps bool
	}{
		{
			name:     "turn limit",
			status:   llm.AgentRunStatusSucceeded,
			reason:   llm.AgentRunReasonCompleted,
			requests: 2,
		},
		{
			name:          "turn.end followups respect turn limit",
			turnFollowUps: true,
			status:        llm.AgentRunStatusSucceeded,
			reason:        llm.AgentRunReasonCompleted,
			requests:      2,
		},
		{
			name:        "provider cancellation without canceled parent",
			providerErr: context.Canceled,
			status:      llm.AgentRunStatusCanceled,
			reason:      llm.AgentRunReasonCanceled,
			requests:    1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			environment := &terminationOutcomeEnvironment{turnFollowUps: test.turnFollowUps}
			requests := 0
			client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(req *http.Request) (*http.Response, error) {
				requests++
				assert.NoError(t, req.Context().Err())
				assert.Empty(t, environment.outcomes, "follow-ups are not terminal")
				if test.providerErr != nil {
					return nil, test.providerErr
				}
				return jsonOpenAIResponse(http.StatusOK, `{
					"id":"chatcmpl-outcome",
					"model":"gpt-4o",
					"choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]
				}`), nil
			}))
			thread := newTestOpenAIExchangeThread(client, llm.Config{Provider: "openai", Model: "gpt-4o"})
			thread.SetEnvironment(environment)

			_, err := thread.SendMessage(ctx, "hello", &captureOpenAIMessageHandler{}, llm.MessageOpt{
				MaxTurns:           2,
				NoSaveConversation: true,
				DisableUsageLog:    true,
			})

			require.NoError(t, err)
			assert.NoError(t, ctx.Err(), "the parent context must remain live")
			assert.Equal(t, test.requests, requests)
			require.Len(t, environment.outcomes, 1)
			assert.Equal(t, test.status, environment.outcomes[0].Status)
			assert.Equal(t, test.reason, environment.outcomes[0].Reason)
			assert.False(t, environment.IsOpen())
			assert.NotContains(t, thread.GetMetadata(), base.ExtensionMessagesMetadataKey)
			assert.NotContains(t, thread.GetMetadata(), base.FollowUpRevisionsMetadataKey)
		})
	}
}

func TestOpenAIEndHooksCheckpointBeforeErrorsAndFinalizeCancellation(t *testing.T) {
	for _, hook := range []string{"turn.end", "agent.end"} {
		for _, cancelHook := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cancel=%t", hook, cancelHook), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				environment := &terminationOutcomeEnvironment{turnFollowUps: hook == "turn.end", cancel: cancel}
				if cancelHook {
					environment.cancelAt = hook
				}
				requests := 0
				client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(_ *http.Request) (*http.Response, error) {
					requests++
					if requests > 1 {
						return nil, errors.New("provider unavailable after notification")
					}
					return jsonOpenAIResponse(http.StatusOK, `{
						"id":"chatcmpl-checkpoint","model":"gpt-4o",
						"choices":[{"index":0,"message":{"role":"assistant","content":"completed answer"},"finish_reason":"stop"}]
					}`), nil
				}))
				thread := newTestOpenAIExchangeThread(client, llm.Config{Provider: "openai", Model: "gpt-4o"})
				store := &MockConversationStore{}
				thread.Store, thread.Persisted = store, true
				thread.SetEnvironment(environment)
				handler := &captureOpenAIMessageHandler{}
				maxTurns := 3
				if cancelHook {
					maxTurns = 1 // Observational end hooks must still finalize cancellation at the limit.
				}
				output, err := thread.SendMessage(ctx, "hello", handler, llm.MessageOpt{MaxTurns: maxTurns, DisableUsageLog: true})
				if cancelHook {
					require.NoError(t, err)
					assert.Equal(t, "completed answer", output)
					assert.Equal(t, 1, handler.done)
					assert.Equal(t, 1, requests)
					require.Len(t, environment.outcomes, 1)
					assert.Equal(t, llm.AgentRunStatusCanceled, environment.outcomes[0].Status)
					assert.Equal(t, llm.AgentRunReasonCanceled, environment.outcomes[0].Reason)
					assert.False(t, environment.IsOpen())
				} else {
					require.ErrorContains(t, err, "provider unavailable")
				}
				require.NotEmpty(t, store.SavedRecords)
				record := store.SavedRecords[len(store.SavedRecords)-1]
				assert.Contains(t, string(record.RawMessages), "completed answer")
				if cancelHook {
					assert.NotContains(t, record.Metadata, base.ExtensionMessagesMetadataKey)
				} else {
					assert.Contains(t, string(record.RawMessages), "continue")
					assert.Contains(t, record.Metadata, base.ExtensionMessagesMetadataKey)
					if hook == "turn.end" {
						assert.Equal(t, map[string]map[string]string{"test": {"mailbox": "1"}}, record.Metadata[base.FollowUpRevisionsMetadataKey])
					}
				}
			})
		}
	}
}

func TestOpenAISendMessageStopsWhenContextCancelled(t *testing.T) {
	client := openai.NewClientWithConfig(openAIHTTPClientConfig(func(_ *http.Request) (*http.Response, error) {
		t.Fatal("cancelled send should not call OpenAI")
		return nil, errors.New("unexpected OpenAI call")
	}))
	thread := newTestOpenAIExchangeThread(client, llm.Config{
		Model:        "gpt-4o",
		AllowedTools: []string{tools.NoToolsMarker},
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	output, err := thread.SendMessage(ctx, "hello", &captureOpenAIMessageHandler{}, llm.MessageOpt{MaxTurns: 1, DisableUsageLog: true})

	require.NoError(t, err)
	assert.Empty(t, output)
	require.Len(t, thread.messages, 2)
	assert.Equal(t, openai.ChatMessageRoleSystem, thread.messages[0].Role)
	assert.Equal(t, openai.ChatMessageRoleUser, thread.messages[1].Role)
}

func TestOpenAIConfigPlatformBranches(t *testing.T) {
	assert.False(t, isCopilotPlatform(llm.Config{Provider: "anthropic"}))
	assert.False(t, isCopilotPlatform(llm.Config{Provider: "anthropic", Anthropic: nil}))
	assert.True(t, isCopilotPlatform(llm.Config{Provider: "anthropic", Anthropic: &llm.AnthropicConfig{Platform: " CoPilot "}}))
	assert.True(t, isCopilotPlatform(llm.Config{OpenAI: &llm.OpenAIConfig{Platform: "copilot"}}))
	assert.False(t, isCopilotPlatform(llm.Config{OpenAI: &llm.OpenAIConfig{Platform: "openai"}}))

	thread := &Thread{}
	assert.True(t, thread.isReasoningModelDynamic("gpt-5.5"))
	assert.False(t, thread.isReasoningModelDynamic("gpt-4o"))
}

type roundTripHTTPDoer func(*http.Request) (*http.Response, error)

func (f roundTripHTTPDoer) Do(req *http.Request) (*http.Response, error) { return f(req) }

type captureOpenAIMessageHandler struct {
	texts       []string
	thinking    []string
	toolUses    []string
	toolResults []tooltypes.ToolResult
	done        int
	usage       []llm.Usage
}

func (h *captureOpenAIMessageHandler) HandleText(text string) {
	h.texts = append(h.texts, text)
}

func (h *captureOpenAIMessageHandler) HandleToolUse(toolCallID string, toolName string, input string) {
	h.toolUses = append(h.toolUses, toolCallID+":"+toolName+":"+input)
}

func (h *captureOpenAIMessageHandler) HandleToolResult(_ string, _ string, result tooltypes.ToolResult) {
	h.toolResults = append(h.toolResults, result)
}

func (h *captureOpenAIMessageHandler) HandleThinking(thinking string) {
	h.thinking = append(h.thinking, thinking)
}

func (h *captureOpenAIMessageHandler) HandleDone() {
	h.done++
}

func (h *captureOpenAIMessageHandler) HandleUsage(usage llm.Usage) {
	h.usage = append(h.usage, usage)
}

type captureOpenAIStreamingHandler struct {
	captureOpenAIMessageHandler
	textDeltas        []string
	thinkingDeltas    []string
	thinkingStarts    int
	thinkingBlockEnds int
	contentBlockEnds  int
}

func (h *captureOpenAIStreamingHandler) HandleTextDelta(delta string) {
	h.textDeltas = append(h.textDeltas, delta)
}

func (h *captureOpenAIStreamingHandler) HandleThinkingStart() {
	h.thinkingStarts++
}

func (h *captureOpenAIStreamingHandler) HandleThinkingDelta(delta string) {
	h.thinkingDeltas = append(h.thinkingDeltas, delta)
}

func (h *captureOpenAIStreamingHandler) HandleThinkingBlockEnd() {
	h.thinkingBlockEnds++
}

func (h *captureOpenAIStreamingHandler) HandleContentBlockEnd() {
	h.contentBlockEnds++
}

func openAIHTTPClientConfig(do func(*http.Request) (*http.Response, error)) openai.ClientConfig {
	config := openai.DefaultConfig("test-key")
	config.HTTPClient = roundTripHTTPDoer(do)
	return config
}

func jsonOpenAIResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func sseOpenAIResponse(body string) *http.Response {
	resp := jsonOpenAIResponse(http.StatusOK, body)
	resp.Header.Set("Content-Type", "text/event-stream")
	return resp
}

func decodeOpenAIChatRequest(t *testing.T, req *http.Request) openai.ChatCompletionRequest {
	request, _ := decodeOpenAIChatRequestWithBody(t, req)
	return request
}

func decodeOpenAIChatRequestWithBody(t *testing.T, req *http.Request) (openai.ChatCompletionRequest, string) {
	t.Helper()

	data, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.NoError(t, req.Body.Close())
	req.Body = io.NopCloser(bytes.NewReader(data))

	var request openai.ChatCompletionRequest
	require.NoError(t, json.Unmarshal(data, &request))
	return request, string(data)
}

func newTestOpenAIExchangeThread(client *openai.Client, config llm.Config) *Thread {
	if config.Retry.Attempts == 0 {
		config.Retry.Attempts = 1
	}
	if config.MaxTokens == 0 {
		config.MaxTokens = 8192
	}
	thread := &Thread{
		Thread:          base.NewThread(config, "conv-test"),
		client:          client,
		reasoningEffort: "medium",
	}
	thread.State = tools.NewBasicState(context.Background(), tools.WithLLMConfig(llm.Config{AllowedTools: []string{tools.NoToolsMarker}}))
	return thread
}

type testOpenAITool struct{ name string }

func (t *testOpenAITool) GenerateSchema() *jsonschema.Schema {
	return jsonschema.Reflect(map[string]any{})
}
func (t *testOpenAITool) Name() string                                { return t.name }
func (t *testOpenAITool) Description() string                         { return "test tool" }
func (t *testOpenAITool) ValidateInput(tooltypes.State, string) error { return nil }
func (t *testOpenAITool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{Result: "ok"}
}
func (t *testOpenAITool) TracingKVs(string) ([]attribute.KeyValue, error) { return nil, nil }

func toolNamesForOpenAITest(tools []tooltypes.Tool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name())
	}
	return names
}
