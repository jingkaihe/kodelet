// Package tools defines interfaces and types for kodelet's tool system
// including tool execution, result structures, state management,
// and JSON schema generation for LLM tool integration.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/invopop/jsonschema"
	"go.opentelemetry.io/otel/attribute"
)

// Tool defines the interface for all kodelet tools
type Tool interface {
	GenerateSchema() *jsonschema.Schema
	Name() string
	Description() string
	ValidateInput(state State, parameters string) error
	Execute(ctx context.Context, state State, parameters string) ToolResult
	TracingKVs(parameters string) ([]attribute.KeyValue, error)
}

// ToolUpdateCallback receives the latest accumulated result snapshot while a
// streaming tool is still running.
type ToolUpdateCallback func(ToolResult)

// StreamingTool is optionally implemented by tools that can report transient
// result snapshots during execution. Only the final return value is persisted
// or sent back to the model.
type StreamingTool interface {
	Tool
	ExecuteStreaming(ctx context.Context, state State, parameters string, onUpdate ToolUpdateCallback) ToolResult
}

// RawInputSchemaProvider lets tools preserve JSON Schema constructs that the
// typed jsonschema representation cannot express.
type RawInputSchemaProvider interface {
	RawInputSchema() map[string]any
}

// FreeformInput lets a provider send the tool's single string field as raw
// text. The provider restores the JSON object before validation and execution.
type FreeformInput struct {
	Field string
	// LarkGrammar optionally constrains generation, not local validation.
	LarkGrammar string
}

// FreeformInputProvider opts a tool into raw input on supporting models.
type FreeformInputProvider interface {
	FreeformInput() FreeformInput
}

// FreeformInputForTool returns an empty field for ordinary JSON tools.
func FreeformInputForTool(tool Tool) FreeformInput {
	if provider, ok := tool.(FreeformInputProvider); ok {
		return provider.FreeformInput()
	}
	return FreeformInput{}
}

// RawOutputSchemaProvider describes the canonical StructuredToolResult.Data value.
// Tools without a machine-readable result need not implement this interface.
type RawOutputSchemaProvider interface {
	RawOutputSchema() map[string]any
}

// OutputSchemaForTool returns a tool's optional machine-result JSON Schema.
func OutputSchemaForTool(tool Tool) map[string]any {
	if provider, ok := tool.(RawOutputSchemaProvider); ok {
		return provider.RawOutputSchema()
	}
	return nil
}

// ToolGroupProvider supplies recorded provenance for tool catalog grouping.
type ToolGroupProvider interface {
	ToolGroup() string
}

// ShortDescriber supplies a one-line summary for compact tool listings, such as
// the code-mode tool index. Tools without one fall back to the first sentence of
// their description.
type ShortDescriber interface {
	Short() string
}

// CodeModeDescriber explains a tool's code-mode reply, such as which envelope
// field carries its output. Runners append it to the tool's description only
// when code mode is negotiated, so other sessions do not carry it.
type CodeModeDescriber interface {
	CodeModeDescription() string
}

// CodeModeDescriptionForTool returns a tool's code-mode notes, or "" when it has none.
func CodeModeDescriptionForTool(tool Tool) string {
	if describer, ok := tool.(CodeModeDescriber); ok {
		return describer.CodeModeDescription()
	}
	return ""
}

// ShortForTool returns a tool's explicit one-line summary, or "" when it has none.
func ShortForTool(tool Tool) string {
	if describer, ok := tool.(ShortDescriber); ok {
		return describer.Short()
	}
	return ""
}

// ModelOnlyTool marks a tool whose result is meant for the model's own context,
// such as skill instructions. Code mode declares such a tool to the model
// directly in every mode, and code-execution scripts can never call it.
type ModelOnlyTool interface {
	ModelOnly() bool
}

// IsModelOnly reports whether a tool is declared directly to the model and
// excluded from code-execution scripts.
func IsModelOnly(tool Tool) bool {
	modelOnly, ok := tool.(ModelOnlyTool)
	return ok && modelOnly.ModelOnly()
}

// JSONSchemaForTool returns the model-facing schema without narrowing raw
// extension schemas through the typed jsonschema representation.
func JSONSchemaForTool(tool Tool) map[string]any {
	if provider, ok := tool.(RawInputSchemaProvider); ok {
		if schema := provider.RawInputSchema(); schema != nil {
			return schema
		}
	}

	payload, err := json.Marshal(tool.GenerateSchema())
	if err != nil {
		return map[string]any{"type": "object"}
	}
	var schema map[string]any
	if err := json.Unmarshal(payload, &schema); err != nil || schema == nil {
		return map[string]any{"type": "object"}
	}
	return schema
}

// ToolResult represents the outcome of a tool execution
type ToolResult interface {
	AssistantFacing() string
	IsError() bool
	GetError() string  // xxx: to be removed
	GetResult() string // xxx: to be removed
	StructuredData() StructuredToolResult
}

// ToolFailureProvider records host-known execution failures independently of
// hook-editable display metadata. Empty fields mean no additional provenance.
type ToolFailureProvider interface {
	ToolFailure() (kind, outcome string)
}

// ToolResultContentPartType enumerates rich tool result content block types.
type ToolResultContentPartType string

const (
	// ToolResultContentPartTypeText represents plain text tool result content.
	ToolResultContentPartTypeText ToolResultContentPartType = "text"
	// ToolResultContentPartTypeImage represents image tool result content.
	ToolResultContentPartTypeImage ToolResultContentPartType = "image"
)

// ToolResultContentPart describes one rich content block attached to a tool result.
// Providers can translate these parts into their native multimodal message formats.
type ToolResultContentPart struct {
	Type       ToolResultContentPartType `json:"type"`
	Text       string                    `json:"text,omitempty"`
	ImageURL   string                    `json:"image_url,omitempty"`
	ArtifactID string                    `json:"artifactId,omitempty"`
	MimeType   string                    `json:"mime_type,omitempty"`
	Detail     string                    `json:"detail,omitempty"`
}

// MultiModalToolResult is implemented by tool results that can provide
// structured multimodal content beyond the plain AssistantFacing text representation.
type MultiModalToolResult interface {
	ContentParts() []ToolResultContentPart
}

// BaseToolResult provides a basic implementation of the ToolResult interface
type BaseToolResult struct {
	Result         string `json:"result"`
	Error          string `json:"error"`
	FailureKind    string `json:"-"`
	FailureOutcome string `json:"-"`
}

// ToolFailure returns execution provenance that result hooks cannot change.
func (t BaseToolResult) ToolFailure() (string, string) { return t.FailureKind, t.FailureOutcome }

// AssistantFacing returns a formatted string representation of the result for the LLM
func (t BaseToolResult) AssistantFacing() string {
	out := ""
	if t.Error != "" {
		// Retry guidance belongs in model history, not the displayed diagnostic.
		if t.FailureOutcome == "unknown" {
			t.Error += " Check for side effects before retrying."
		}
		out = fmt.Sprintf(`<error>
%s
</error>
`, t.Error)
	}
	if t.Result != "" {
		out += fmt.Sprintf(`<result>
%s
</result>
`, t.Result)
	}
	return out
}

// IsError returns true if the tool execution resulted in an error
func (t BaseToolResult) IsError() bool {
	return t.Error != ""
}

// GetError returns the error message if any
func (t BaseToolResult) GetError() string {
	return t.Error
}

// GetResult returns the result string
func (t BaseToolResult) GetResult() string {
	return t.Result
}

// StructuredData returns a structured representation of the tool result
func (t BaseToolResult) StructuredData() StructuredToolResult {
	return StructuredToolResult{
		ToolName:  "unknown", // This will be overridden by specific tool implementations
		Outcome:   FailureDisplayOutcome(t.FailureKind, t.FailureOutcome),
		Success:   !t.IsError(),
		Error:     t.Error,
		Timestamp: time.Now(),
		// Metadata will be nil for BaseToolResult
	}
}

// StringifyToolResult formats a tool result and optional error into a string representation
func StringifyToolResult(result, err string) string {
	out := ""
	if err != "" {
		out = fmt.Sprintf(`<error>
%s
</error>
`, err)
	}
	if result == "" {
		result = "(No output)"
	}
	out += fmt.Sprintf("<result>\n%s\n</result>\n", result)
	return out
}

// BlockedToolResult represents a tool denied before execution.
type BlockedToolResult struct {
	Outcome  ToolOutcome `json:"outcome,omitempty"`
	ToolName string      `json:"tool_name"`
	Reason   string      `json:"reason"`
}

// NewBlockedToolResult records a denial returned by a tool.call extension hook.
func NewBlockedToolResult(toolName, reason string) BlockedToolResult {
	return BlockedToolResult{ToolName: toolName, Reason: reason, Outcome: OutcomeBlockedByExtension}
}

// AssistantFacing returns a formatted string representation of the blocked result for the LLM
func (t BlockedToolResult) AssistantFacing() string {
	if t.Outcome != OutcomeBlockedByExtension {
		return fmt.Sprintf("<error>\n%s\n</error>\n", t.GetError())
	}
	return fmt.Sprintf(`<error>
Tool execution was blocked by extension policy: %s
</error>
`, t.Reason)
}

// IsError returns true as blocked tools are treated as errors
func (t BlockedToolResult) IsError() bool {
	return true
}

// GetError returns the blocked reason as an error message
func (t BlockedToolResult) GetError() string {
	switch t.Outcome {
	case OutcomeBlockedByExtension:
		return "blocked by extension: " + t.Reason
	case OutcomeBlockedByRecipe:
		return "blocked by recipe: " + t.Reason
	default:
		return t.Reason
	}
}

// GetResult returns an empty string as blocked tools have no result
func (t BlockedToolResult) GetResult() string {
	return ""
}

// StructuredData returns a structured representation of the blocked tool result
func (t BlockedToolResult) StructuredData() StructuredToolResult {
	return StructuredToolResult{
		ToolName:  t.ToolName,
		Success:   false,
		Error:     t.GetError(),
		Timestamp: time.Now(),
		Outcome:   t.Outcome,
		Metadata:  BlockedMetadata{ToolName: t.ToolName, Reason: t.Reason},
	}
}

// BlockedMetadata contains metadata about a blocked tool invocation
type BlockedMetadata struct {
	ToolName string `json:"tool_name"`
	Reason   string `json:"reason"`
}

// ToolType returns the tool type identifier for blocked tools
func (m BlockedMetadata) ToolType() string { return "blocked" }

// State defines the interface for managing tool execution state and context
type State interface {
	BasicTools() []Tool
	Tools() []Tool

	// Context discovery
	DiscoverContexts() map[string]string

	// LLM configuration access
	GetLLMConfig() any // Returns llmtypes.Config but using any to avoid circular import
	WorkingDirectory() string

	// File locking for atomic operations
	// LockFile acquires an exclusive lock for the given file path to prevent race conditions
	// during read-modify-write operations. Must be paired with UnlockFile.
	LockFile(path string)
	// UnlockFile releases the lock for the given file path
	UnlockFile(path string)
}
