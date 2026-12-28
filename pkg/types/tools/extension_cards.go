package tools

import "slices"

// WithoutToolCards removes UI documents from a result and its code-mode children
// without changing the snapshot used for display and persistence.
func (s StructuredToolResult) WithoutToolCards() StructuredToolResult {
	return s.WithToolCardsFrom(StructuredToolResult{})
}

// WithToolCardsFrom replaces any hook-supplied HTML with the original snapshot
// only where the same extension tool (and, for children, call) is still present.
func (s StructuredToolResult) WithToolCardsFrom(original StructuredToolResult) StructuredToolResult {
	var extension, before ExtensionToolMetadata
	if ExtractMetadata(s.Metadata, &extension) {
		card := ""
		if s.ToolName == original.ToolName && ExtractMetadata(original.Metadata, &before) &&
			extension.ExtensionID == before.ExtensionID && extension.ToolName == before.ToolName {
			card = before.CardHTML
		}
		if extension.CardHTML != card {
			extension.CardHTML = card
			s.Metadata = extension
		}
		return s
	}

	var code, previous CodeExecutionMetadata
	if !ExtractMetadata(s.Metadata, &code) || len(code.Calls) == 0 {
		return s
	}
	var calls map[string]CodeExecutionCall
	if s.ToolName == original.ToolName && ExtractMetadata(original.Metadata, &previous) {
		calls = make(map[string]CodeExecutionCall, len(previous.Calls))
		for _, call := range previous.Calls {
			calls[call.CallID] = call
		}
	}
	code.Calls = slices.Clone(code.Calls)
	for i, call := range code.Calls {
		if call.Result == nil {
			continue
		}
		var source StructuredToolResult
		if prior := calls[call.CallID]; prior.ToolName == call.ToolName && prior.Result != nil {
			source = *prior.Result
		}
		code.Calls[i].Result = new(call.Result.WithToolCardsFrom(source))
	}
	s.Metadata = code
	return s
}
