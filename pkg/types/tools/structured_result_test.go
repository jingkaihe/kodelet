package tools

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolOutcomeRoundTripAndLegacyFallback(t *testing.T) {
	result := NewBlockedToolResult("bash", "restricted").StructuredData()
	data, err := json.Marshal(result)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"outcome":"blocked_by_extension"`)
	var restored StructuredToolResult
	require.NoError(t, json.Unmarshal(data, &restored))
	assert.Equal(t, OutcomeBlockedByExtension, restored.EffectiveOutcome())
	for _, legacy := range []string{
		`{"toolName":"bash","metadataType":"blocked","metadata":{},"error":"blocked by extension"}`,
		`{"toolName":"bash","metadataType":"blocked"}`,
	} {
		require.NoError(t, json.Unmarshal([]byte(legacy), &restored))
		assert.Equal(t, OutcomeBlocked, restored.EffectiveOutcome())
	}
	require.NoError(t, json.Unmarshal([]byte(`{"error":"cancelled"}`), &restored))
	assert.Empty(t, restored.EffectiveOutcome(), "do not infer a status from error text")
}

func TestStructuredToolResult_JSONMarshaling(t *testing.T) {
	tests := []struct {
		name   string
		result StructuredToolResult
	}{
		{
			name: "FileReadMetadata with value type",
			result: StructuredToolResult{
				ToolName:  "file_read",
				Success:   true,
				Timestamp: time.Now(),
				Metadata: FileReadMetadata{
					FilePath:  "/test/file.go",
					Offset:    0,
					Lines:     []string{"package main", "import \"fmt\""},
					Language:  "go",
					Truncated: false,
				},
			},
		},
		{
			name: "FileReadMetadata with pointer type",
			result: StructuredToolResult{
				ToolName:  "file_read",
				Success:   true,
				Timestamp: time.Now(),
				Metadata: &FileReadMetadata{
					FilePath:  "/test/file.go",
					Offset:    0,
					Lines:     []string{"package main", "import \"fmt\""},
					Language:  "go",
					Truncated: false,
				},
			},
		},
		{
			name: "BashMetadata",
			result: StructuredToolResult{
				ToolName:  "bash",
				Success:   true,
				Timestamp: time.Now(),
				Metadata: BashMetadata{
					Command:       "ls -la",
					ExitCode:      0,
					Output:        "total 8\ndrwxr-xr-x 2 user user 4096 Jan 1 00:00 .",
					ExecutionTime: 100 * time.Millisecond,
					WorkingDir:    "/home/user",
				},
			},
		},
		{
			name: "BrowserMetadata",
			result: StructuredToolResult{
				ToolName: "browser",
				Success:  true,
				Metadata: BrowserMetadata{
					Action: "evaluate", Expression: "(() => {\n  return document.title;\n})()", Output: `{"result":{"value":"Example"}}`,
				},
			},
		},
		{
			name: "GrepMetadata",
			result: StructuredToolResult{
				ToolName:  "grep_tool",
				Success:   true,
				Timestamp: time.Now(),
				Metadata: GrepMetadata{
					Pattern: "func.*Test",
					Path:    "/src",
					Include: "*.go",
					Results: []SearchResult{
						{
							FilePath: "test.go",
							Language: "go",
							Matches: []SearchMatch{
								{
									LineNumber: 10,
									Content:    "func TestExample(t *testing.T) {",
									MatchStart: 0,
									MatchEnd:   16,
								},
							},
						},
					},
					Truncated: false,
				},
			},
		},
		{
			name: "WebFetchMetadata with content",
			result: StructuredToolResult{
				ToolName:  "web_fetch",
				Success:   true,
				Timestamp: time.Now(),
				Metadata: &WebFetchMetadata{
					URL:           "https://example.com",
					ContentType:   "text/html",
					Size:          1024,
					SavedPath:     "/tmp/example.html",
					Prompt:        "Extract main content",
					ProcessedType: "saved",
					Content:       "<html>Example content</html>",
				},
			},
		},
		{
			name: "Image attachments",
			result: StructuredToolResult{
				ToolName:  "generate_image",
				Success:   true,
				Timestamp: time.Now(),
				Attachments: []ToolAttachment{{
					Type:       "image",
					ArtifactID: "art_internal",
					ShortCode:  "independent-code",
					ViewURL:    "/i/independent-code",
					Filename:   "generated.png",
					MimeType:   "image/png",
					Width:      32,
					Height:     24,
					Size:       200,
					Alt:        "A drawing",
				}},
			},
		},
		{
			name: "NoMetadata",
			result: StructuredToolResult{
				ToolName:  "unknown",
				Success:   false,
				Error:     "something went wrong",
				Timestamp: time.Now(),
				Metadata:  nil,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Marshal to JSON
			data, err := json.Marshal(tt.result)
			require.NoError(t, err, "Failed to marshal")

			t.Logf("Marshaled JSON: %s", string(data))

			// Verify metadataType field is included
			var jsonMap map[string]any
			json.Unmarshal(data, &jsonMap)
			if tt.result.Metadata != nil {
				_, hasType := jsonMap["metadataType"]
				assert.True(t, hasType, "Expected metadataType field in JSON")
			}

			// Unmarshal back
			var unmarshaled StructuredToolResult
			err = json.Unmarshal(data, &unmarshaled)
			require.NoError(t, err, "Failed to unmarshal")

			// Compare basic fields
			assert.Equal(t, tt.result.ToolName, unmarshaled.ToolName, "ToolName mismatch")
			assert.Equal(t, tt.result.Success, unmarshaled.Success, "Success mismatch")
			assert.Equal(t, tt.result.Error, unmarshaled.Error, "Error mismatch")
			assert.Equal(t, tt.result.Attachments, unmarshaled.Attachments, "Attachments mismatch")
			if len(tt.result.Attachments) == 0 {
				assert.NotContains(t, jsonMap, "attachments")
			}

			// Compare metadata
			if tt.result.Metadata == nil {
				assert.Nil(t, unmarshaled.Metadata, "Expected nil metadata")
			} else {
				assert.NotNil(t, unmarshaled.Metadata, "Expected metadata")
				// Check that ToolType matches
				assert.Equal(t, tt.result.Metadata.ToolType(), unmarshaled.Metadata.ToolType(), "Metadata type mismatch")
				if metadata, ok := tt.result.Metadata.(BrowserMetadata); ok {
					assert.Equal(t, metadata, unmarshaled.Metadata, "code and output must survive JSON serialization")
				}

				// IMPORTANT: After unmarshaling, metadata is always a value type, not a pointer
				metaType := reflect.TypeOf(unmarshaled.Metadata)
				assert.NotEqual(t, reflect.Pointer, metaType.Kind(), "Expected value type after unmarshal, got pointer type: %T", unmarshaled.Metadata)

				// Log the actual type for debugging
				t.Logf("Unmarshaled metadata type: %T", unmarshaled.Metadata)
			}
		})
	}
}

func TestStructuredToolResult_MachineDataRoundTrip(t *testing.T) {
	for _, payload := range []string{
		`{"items":[{"id":42}],"empty":null,"enabled":false}`,
		`[1,"value",null,false]`,
		`9007199254740993`,
		`false`,
		`0`,
		`""`,
		`{}`,
		`null`,
	} {
		t.Run(payload, func(t *testing.T) {
			var data any
			decoder := json.NewDecoder(strings.NewReader(payload))
			decoder.UseNumber()
			require.NoError(t, decoder.Decode(&data))
			original := StructuredToolResult{
				ToolName: "structured_tool",
				Success:  true,
				Data:     data,
				Metadata: ExtensionToolMetadata{Output: "Display text", Data: map[string]any{"presentation": "separate"}},
			}
			encoded, err := json.Marshal(original)
			require.NoError(t, err)
			var restored StructuredToolResult
			require.NoError(t, json.Unmarshal(encoded, &restored))
			assert.Equal(t, data, restored.Data)
			assert.Equal(t, original.Metadata, restored.Metadata)
			var fields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(encoded, &fields))
			if data != nil {
				assert.JSONEq(t, payload, string(fields["data"]))
			} else {
				assert.NotContains(t, fields, "data")
			}
		})
	}

	t.Run("decoding clears previous data and metadata", func(t *testing.T) {
		result := StructuredToolResult{Data: "secret", Metadata: BashMetadata{Output: "secret"}}
		require.NoError(t, json.Unmarshal([]byte(`{"toolName":"redacted","success":true}`), &result))
		assert.Nil(t, result.Data)
		assert.Nil(t, result.Metadata)
	})

	t.Run("unknown metadata does not discard machine data", func(t *testing.T) {
		var result StructuredToolResult
		require.NoError(t, json.Unmarshal([]byte(`{"toolName":"future","data":{"id":42},"metadataType":"future","metadata":{}}`), &result))
		assert.Equal(t, map[string]any{"id": json.Number("42")}, result.Data)
		assert.Nil(t, result.Metadata)
	})
}

func TestStructuredToolResult_CodeExecutionMetadataRoundTrip(t *testing.T) {
	result := StructuredToolResult{
		ToolName: "code_execute",
		Success:  true,
		Metadata: CodeExecutionMetadata{
			Status:     "completed",
			DurationMs: 25,
			Outputs:    []json.RawMessage{json.RawMessage(`{"count":2}`)},
			Calls: []CodeExecutionCall{{
				CallID: "child-1", ToolName: "bash", Status: "completed", DurationMs: 20,
			}},
		},
	}
	payload, err := json.Marshal(result)
	require.NoError(t, err)
	var decoded StructuredToolResult
	require.NoError(t, json.Unmarshal(payload, &decoded))
	assert.Equal(t, result.Metadata, decoded.Metadata)
}

func TestStructuredToolResultPreservesOnlyMatchingChildCards(t *testing.T) {
	child := func(id, html string) CodeExecutionCall {
		return CodeExecutionCall{
			CallID: id, ToolName: "weather",
			Result: &StructuredToolResult{
				ToolName: "weather",
				Metadata: ExtensionToolMetadata{ExtensionID: "source", ToolName: "weather", CardHTML: html},
			},
		}
	}
	original := StructuredToolResult{
		ToolName: "code_execute",
		Metadata: &CodeExecutionMetadata{Calls: []CodeExecutionCall{child("one", "first"), child("two", "second")}},
	}
	stripped, err := original.WithoutToolCards().MarshalJSON()
	require.NoError(t, err)
	assert.NotContains(t, string(stripped), "cardHtml")
	replacement := StructuredToolResult{
		ToolName: "code_execute",
		Metadata: CodeExecutionMetadata{Calls: []CodeExecutionCall{child("two", ""), child("new", "forged")}},
	}
	got := replacement.WithToolCardsFrom(original)
	assert.Equal(t, []CodeExecutionCall{child("two", "second"), child("new", "")}, got.Metadata.(CodeExecutionMetadata).Calls)
	assert.Equal(t, child("two", "second"), original.Metadata.(*CodeExecutionMetadata).Calls[1])
	assert.Equal(t, child("new", "forged"), replacement.Metadata.(CodeExecutionMetadata).Calls[1])
}

func TestStructuredToolResult_TypeAssertions(t *testing.T) {
	// Test that type assertions work correctly for both pointer and value types
	tests := []struct {
		name            string
		metadata        ToolMetadata
		expectedType    string
		shouldBeValue   bool
		shouldBePointer bool
	}{
		{
			name:            "FileReadMetadata value",
			metadata:        FileReadMetadata{FilePath: "/test.go"},
			expectedType:    "file_read",
			shouldBeValue:   true,
			shouldBePointer: false,
		},
		{
			name:            "FileReadMetadata pointer",
			metadata:        &FileReadMetadata{FilePath: "/test.go"},
			expectedType:    "file_read",
			shouldBeValue:   false,
			shouldBePointer: true,
		},
		{
			name:            "WebFetchMetadata value",
			metadata:        WebFetchMetadata{URL: "https://example.com", Content: "test"},
			expectedType:    "web_fetch",
			shouldBeValue:   true,
			shouldBePointer: false,
		},
		{
			name:            "WebFetchMetadata pointer",
			metadata:        &WebFetchMetadata{URL: "https://example.com", Content: "test"},
			expectedType:    "web_fetch",
			shouldBeValue:   false,
			shouldBePointer: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Check ToolType
			assert.Equal(t, tt.expectedType, tt.metadata.ToolType(), "ToolType mismatch")

			// Test value type assertion
			switch tt.expectedType {
			case "file_read":
				_, ok := tt.metadata.(FileReadMetadata)
				assert.Equal(t, tt.shouldBeValue, ok, "Value type assertion mismatch")
				_, ok = tt.metadata.(*FileReadMetadata)
				assert.Equal(t, tt.shouldBePointer, ok, "Pointer type assertion mismatch")
			case "web_fetch":
				_, ok := tt.metadata.(WebFetchMetadata)
				assert.Equal(t, tt.shouldBeValue, ok, "Value type assertion mismatch")
				_, ok = tt.metadata.(*WebFetchMetadata)
				assert.Equal(t, tt.shouldBePointer, ok, "Pointer type assertion mismatch")
			}
		})
	}
}

func TestStructuredToolResult_BackwardCompatibility(t *testing.T) {
	// Test unmarshaling old format without metadataType field
	oldFormat := `{
		"toolName": "file_read",
		"success": true,
		"timestamp": "2023-01-01T00:00:00Z",
		"metadata": {
			"filePath": "/test.go",
			"lines": ["package main"],
			"language": "go"
		}
	}`

	var result StructuredToolResult
	err := json.Unmarshal([]byte(oldFormat), &result)
	require.NoError(t, err, "Failed to unmarshal old format")

	// Should successfully unmarshal basic fields
	assert.Equal(t, "file_read", result.ToolName, "Expected tool name 'file_read'")
	assert.True(t, result.Success, "Expected success to be true")

	// Metadata will be nil since we can't determine the type
	assert.Nil(t, result.Metadata, "Expected nil metadata for old format")
}

func TestStructuredToolResult_ComplexMetadata(t *testing.T) {
	// Test complex metadata types that have nested structures
	tests := []struct {
		name   string
		result StructuredToolResult
	}{
		{
			name: "ExtensionToolMetadata with data map",
			result: StructuredToolResult{
				ToolName:  "extension_demo",
				Success:   true,
				Timestamp: time.Now(),
				Metadata: &ExtensionToolMetadata{
					ExtensionID:   "demo",
					ToolName:      "extension_demo",
					Output:        "function definition here\nfunc TestFunction() {}",
					Data:          map[string]any{"symbol": "TestFunction", "matches": []any{"one", "two"}},
					ExecutionTime: 50 * time.Millisecond,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Marshal to JSON
			data, err := json.Marshal(tt.result)
			require.NoError(t, err, "Failed to marshal")

			t.Logf("Marshaled JSON: %s", string(data))

			// Unmarshal back
			var unmarshaled StructuredToolResult
			err = json.Unmarshal(data, &unmarshaled)
			require.NoError(t, err, "Failed to unmarshal")

			// Verify the metadata type
			require.NotNil(t, unmarshaled.Metadata, "Expected metadata")
			assert.Equal(t, tt.result.Metadata.ToolType(), unmarshaled.Metadata.ToolType(), "Metadata type mismatch")
		})
	}
}

func TestConversationRecord_JSONRoundTrip(t *testing.T) {
	// Test that a map of StructuredToolResult can be marshaled and unmarshaled
	toolResults := map[string]StructuredToolResult{
		"call_1": {
			ToolName:  "file_read",
			Success:   true,
			Timestamp: time.Now(),
			Metadata: &FileReadMetadata{
				FilePath: "test.go",
				Lines:    []string{"package main"},
				Language: "go",
			},
		},
		"call_2": {
			ToolName:  "bash",
			Success:   true,
			Timestamp: time.Now(),
			Metadata: BashMetadata{
				Command:  "go test",
				ExitCode: 0,
				Output:   "PASS",
			},
		},
		"call_3": {
			ToolName:  "web_fetch",
			Success:   true,
			Timestamp: time.Now(),
			Metadata: &WebFetchMetadata{
				URL:           "https://example.com",
				SavedPath:     "/tmp/page.html",
				Content:       "Page content here",
				ProcessedType: "saved",
			},
		},
	}

	// Marshal the map
	data, err := json.Marshal(toolResults)
	require.NoError(t, err, "Failed to marshal tool results map")

	t.Logf("Marshaled map JSON: %s", string(data))

	// Unmarshal back
	var unmarshaled map[string]StructuredToolResult
	err = json.Unmarshal(data, &unmarshaled)
	require.NoError(t, err, "Failed to unmarshal tool results map")

	// Verify the results
	assert.Equal(t, len(toolResults), len(unmarshaled), "Expected same number of results")

	for key, original := range toolResults {
		result, exists := unmarshaled[key]
		require.True(t, exists, "Missing result for key %s", key)

		assert.Equal(t, original.ToolName, result.ToolName, "Tool name mismatch for %s", key)
		assert.Equal(t, original.Success, result.Success, "Success mismatch for %s", key)
		assert.NotNil(t, result.Metadata, "Expected metadata for %s", key)
		assert.Equal(t, original.Metadata.ToolType(), result.Metadata.ToolType(), "Metadata type mismatch for %s", key)
		// Log the actual type after unmarshal
		t.Logf("Result %s metadata type after unmarshal: %T", key, result.Metadata)
	}
}

func TestStructuredToolResult_RawJSONStrings(t *testing.T) {
	// Test unmarshaling from raw JSON strings that would be stored in files
	tests := []struct {
		name     string
		jsonStr  string
		expected ToolMetadata
		wantErr  bool
	}{
		{
			name: "WebFetch with all fields",
			jsonStr: `{
				"toolName": "web_fetch",
				"success": true,
				"timestamp": "2023-01-01T00:00:00Z",
				"metadataType": "web_fetch",
				"metadata": {
					"url": "https://example.com",
					"contentType": "text/html",
					"size": 1024,
					"savedPath": "/tmp/example.html",
					"prompt": "Extract content",
					"processedType": "saved",
					"content": "This is the fetched content"
				}
			}`,
			expected: WebFetchMetadata{
				URL:           "https://example.com",
				ContentType:   "text/html",
				Size:          1024,
				SavedPath:     "/tmp/example.html",
				Prompt:        "Extract content",
				ProcessedType: "saved",
				Content:       "This is the fetched content",
			},
			wantErr: false,
		},
		{
			name: "FileRead with lines",
			jsonStr: `{
				"toolName": "file_read",
				"success": true,
				"timestamp": "2023-01-01T00:00:00Z",
				"metadataType": "file_read",
				"metadata": {
					"filePath": "/src/main.go",
					"offset": 10,
					"lines": ["package main", "", "import \"fmt\""],
					"language": "go",
					"truncated": false
				}
			}`,
			expected: FileReadMetadata{
				FilePath:  "/src/main.go",
				Offset:    10,
				Lines:     []string{"package main", "", "import \"fmt\""},
				Language:  "go",
				Truncated: false,
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var result StructuredToolResult
			err := json.Unmarshal([]byte(tt.jsonStr), &result)

			if tt.wantErr {
				assert.Error(t, err, "Expected error but got none")
				return
			}
			assert.NoError(t, err, "Unexpected error during unmarshal")

			if err == nil && result.Metadata != nil {
				// Verify the metadata matches expected
				assert.Equal(t, tt.expected.ToolType(), result.Metadata.ToolType(), "ToolType mismatch")

				// Check it's a value type (not pointer) after unmarshal
				assert.NotEqual(t, reflect.Pointer, reflect.TypeOf(result.Metadata).Kind(), "Expected value type after unmarshal, got pointer")
			}
		})
	}
}

// ExtractMetadata tests (moved from renderers package)

func TestExtractMetadata(t *testing.T) {
	tests := []struct {
		name     string
		metadata ToolMetadata
		target   any
		want     bool
		validate func(t *testing.T, target any)
	}{
		{
			name:     "nil metadata returns false",
			metadata: nil,
			target:   &FileReadMetadata{},
			want:     false,
		},
		{
			name:     "nil target returns false",
			metadata: FileReadMetadata{FilePath: "/test.go"},
			target:   nil,
			want:     false,
		},
		{
			name:     "non-pointer target returns false",
			metadata: FileReadMetadata{FilePath: "/test.go"},
			target:   FileReadMetadata{},
			want:     false,
		},
		{
			name: "value type to matching pointer target",
			metadata: FileReadMetadata{
				FilePath: "/test.go",
				Lines:    []string{"line1", "line2"},
				Language: "go",
			},
			target: &FileReadMetadata{},
			want:   true,
			validate: func(t *testing.T, target any) {
				result := target.(*FileReadMetadata)
				assert.Equal(t, "/test.go", result.FilePath, "FilePath mismatch")
				assert.Equal(t, 2, len(result.Lines), "Lines length mismatch")
				assert.Equal(t, "go", result.Language, "Language mismatch")
			},
		},
		{
			name: "pointer type to matching pointer target",
			metadata: &WebFetchMetadata{
				URL:     "https://example.com",
				Content: "test content",
				Size:    100,
			},
			target: &WebFetchMetadata{},
			want:   true,
			validate: func(t *testing.T, target any) {
				result := target.(*WebFetchMetadata)
				assert.Equal(t, "https://example.com", result.URL, "URL mismatch")
				assert.Equal(t, "test content", result.Content, "Content mismatch")
				assert.Equal(t, int64(100), result.Size, "Size mismatch")
			},
		},
		{
			name:     "mismatched types returns false",
			metadata: FileReadMetadata{FilePath: "/test.go"},
			target:   &BashMetadata{},
			want:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractMetadata(tt.metadata, tt.target)
			assert.Equal(t, tt.want, got, "ExtractMetadata() return value mismatch")
			if got && tt.validate != nil {
				tt.validate(t, tt.target)
			}
		})
	}
}

func TestExtractMetadata_AllTypes(t *testing.T) {
	// Test that all metadata types work with the generic function
	metadataTypes := []struct {
		name     string
		metadata ToolMetadata
		target   any
	}{
		{"FileReadMetadata", FileReadMetadata{FilePath: "/test"}, &FileReadMetadata{}},
		{"FileWriteMetadata", FileWriteMetadata{FilePath: "/test"}, &FileWriteMetadata{}},
		{"FileEditMetadata", FileEditMetadata{FilePath: "/test"}, &FileEditMetadata{}},
		{"ApplyPatchMetadata", ApplyPatchMetadata{Changes: []ApplyPatchChange{{Path: "/test", Operation: ApplyPatchOperationUpdate}}}, &ApplyPatchMetadata{}},

		{"BashMetadata", BashMetadata{Command: "test"}, &BashMetadata{}},
		{"GrepMetadata", GrepMetadata{Pattern: "test"}, &GrepMetadata{}},
		{"GlobMetadata", GlobMetadata{Pattern: "*.go"}, &GlobMetadata{}},
		{"ViewImageMetadata", ViewImageMetadata{Path: "/test.png"}, &ViewImageMetadata{}},
		{"WebFetchMetadata", WebFetchMetadata{URL: "https://test"}, &WebFetchMetadata{}},
		{"ExtensionToolMetadata", ExtensionToolMetadata{ToolName: "test"}, &ExtensionToolMetadata{}},
	}

	for _, tt := range metadataTypes {
		t.Run(tt.name, func(t *testing.T) {
			// Test with value type
			assert.True(t, ExtractMetadata(tt.metadata, tt.target), "ExtractMetadata() failed for value type %s", tt.name)

			// Reset target for pointer test
			tt.target = reflect.New(reflect.TypeOf(tt.metadata)).Interface()

			// Test with pointer type - create a pointer to the metadata
			metadataValue := reflect.ValueOf(tt.metadata)
			metadataPtr := reflect.New(metadataValue.Type())
			metadataPtr.Elem().Set(metadataValue)

			assert.True(t, ExtractMetadata(metadataPtr.Interface().(ToolMetadata), tt.target), "ExtractMetadata() failed for pointer type %s", tt.name)
		})
	}
}
