package tools

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

type scriptCallKey struct{}

// ContextWithScriptCall marks a tool call made by a script in another process.
// Some tools report failures as ordinary results there; see isScriptCall.
func ContextWithScriptCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, scriptCallKey{}, true)
}

// isScriptCall reports whether a script made this call, here or in the daemon.
func isScriptCall(ctx context.Context) bool {
	if marked, _ := ctx.Value(scriptCallKey{}).(bool); marked {
		return true
	}
	_, local := ctx.Value(codeExecutionContextKey{}).(CodeExecutionContext)
	return local
}

// NewCodeToolReply builds the uniform script reply from an effective result.
// displayOutput is the text of tools whose metadata does not carry it.
func NewCodeToolReply(structured tooltypes.StructuredToolResult, modified bool, input json.RawMessage, displayOutput string) CodeToolReply {
	reply := CodeToolReply{
		Data:        structured.Data,
		Attachments: append([]tooltypes.ToolAttachment{}, structured.Attachments...),
		Input:       input,
		Result:      &structured,
	}
	if modified {
		// Legacy result hooks may redact display output without knowing machine data.
		reply.Data = nil
		// Do not restore arguments that a result hook may have removed from metadata.
		reply.Input = nil
	}
	for i := range reply.Attachments {
		// A failed upload must not expose a runner-local path as a usable artifact.
		reply.Attachments[i].Path = ""
	}
	var bash tooltypes.BashMetadata
	var file tooltypes.FileReadMetadata
	var extension tooltypes.ExtensionToolMetadata
	var web tooltypes.WebFetchMetadata
	var grep tooltypes.GrepMetadata
	var glob tooltypes.GlobMetadata
	switch {
	case tooltypes.ExtractMetadata(structured.Metadata, &bash):
		reply.Text = bash.Output
		reply.Truncated = bash.Truncation != nil && bash.Truncation.Truncated
	case tooltypes.ExtractMetadata(structured.Metadata, &file):
		// The canonical lines already carry file content. Retain effective text
		// only when machine data is unavailable, including hook redaction.
		if reply.Data == nil {
			reply.Text = strings.Join(file.Lines, "\n")
		}
		reply.Truncated = file.Truncated
	case tooltypes.ExtractMetadata(structured.Metadata, &extension):
		reply.Text = extension.Output
		reply.Truncated = extension.Truncated
	case tooltypes.ExtractMetadata(structured.Metadata, &web):
		reply.Text = web.Content
	default:
		if modified || structured.Metadata != nil {
			reply.Text = renderers.NewRendererRegistry().Render(structured)
		} else {
			reply.Text = displayOutput
		}
		if tooltypes.ExtractMetadata(structured.Metadata, &grep) {
			reply.Truncated = grep.Truncated
		} else if tooltypes.ExtractMetadata(structured.Metadata, &glob) {
			reply.Truncated = glob.Truncated
		}
	}
	return reply
}

// CodeToolFailure returns the script's error for an unsuccessful reply, or nil.
// kind and outcome are the host's own record; empty values mean the tool itself
// reported an error after it ran.
func CodeToolFailure(name, callID, kind, outcome string, reply CodeToolReply) error {
	message := ""
	if reply.Result != nil {
		if kind == "" && reply.Result.Success {
			return nil
		}
		message = reply.Result.Error
	}
	if kind == "" {
		kind = "tool_error"
	}
	if outcome == "" {
		outcome = "completed"
	}
	return &CodeToolError{
		Kind:    kind,
		Tool:    name,
		CallID:  callID,
		Outcome: outcome,
		Message: message,
		Result:  &reply,
	}
}

// CodeDetailText returns the reply text that display details already carry, so
// that a runner need not send it twice.
func CodeDetailText(structured tooltypes.StructuredToolResult) (string, bool) {
	var bash tooltypes.BashMetadata
	var extension tooltypes.ExtensionToolMetadata
	var web tooltypes.WebFetchMetadata
	switch {
	case tooltypes.ExtractMetadata(structured.Metadata, &bash):
		return bash.Output, true
	case tooltypes.ExtractMetadata(structured.Metadata, &extension):
		return extension.Output, true
	case tooltypes.ExtractMetadata(structured.Metadata, &web):
		return web.Content, true
	}
	return "", false
}
