package responses

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/telemetry"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/jingkaihe/kodelet/pkg/usage"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"

	openai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"
)

// readStream separates model generation from tool execution so their spans are siblings.
func (t *Thread) readStream(
	ctx context.Context,
	stream *ssestream.Stream[responses.ResponseStreamEventUnion],
	handler llmtypes.MessageHandler,
	model string,
	opt llmtypes.MessageOpt,
	bufferSearchText *bool,
) (processStreamResult, error) {
	telemetry.AddEvent(ctx, "stream_processing_started")
	log := logger.G(ctx)
	log.Debug("starting stream processing")
	apiStartTime := time.Now()
	stats := newResponsesStreamStats(apiStartTime)

	// Track current state
	var currentText strings.Builder
	var toolsUsed bool
	var contentBlockEnded bool // Track if we've signaled end of content block
	var thinkingStarted bool   // Track if thinking block has started
	var responseCompleted bool
	var responseIncompleteReason string
	var responseID string
	var serverKnownItems []responses.ResponseInputItemUnionParam
	var localInputTokens int

	// Track pending tool calls
	pendingToolCalls := make(map[string]*toolCallState)
	var functionCalls []functionCallInvocation
	var streamProcessingErr error

	// Track completed response
	var finalResponse *responses.Response

	// Check if handler supports streaming
	streamHandler, isStreaming := handler.(llmtypes.StreamingMessageHandler)
	var contentFinalized bool

	flushPendingReasoning := func() {
		if strings.TrimSpace(t.pendingReasoning.String()) == "" {
			t.pendingReasoning.Reset()
			return
		}

		t.appendHistoryItems(nil, []StoredInputItem{{
			Type:    "reasoning",
			Role:    "assistant",
			Content: t.pendingReasoning.String(),
		}})
		t.pendingReasoning.Reset()
	}

	result := func() processStreamResult {
		return processStreamResult{
			toolsUsed:         toolsUsed,
			responseCompleted: responseCompleted,
			responseID:        responseID,
			serverKnownItems:  cloneResponsesInputItems(serverKnownItems),
			response:          finalResponse,
			stats:             stats,
		}
	}

	finalizeContentBlocks := func() {
		if contentFinalized {
			return
		}

		// Signal end of thinking block for streaming handlers (if not already done)
		if isStreaming && thinkingStarted {
			streamHandler.HandleThinkingBlockEnd()
			thinkingStarted = false
		}

		// A stream may end before a buffered search answer's citations arrive.
		// Preserve its partial display text, but do not manufacture structured data.
		if isStreaming && *bufferSearchText && !contentBlockEnded && currentText.Len() > 0 {
			streamHandler.HandleTextDelta(currentText.String())
		}

		// Signal end of text content block for streaming handlers (if not already done)
		if isStreaming && !contentBlockEnded && currentText.Len() > 0 {
			streamHandler.HandleContentBlockEnd()
			contentBlockEnded = true
		}

		// For non-streaming handlers, send the complete text
		if !isStreaming && currentText.Len() > 0 {
			handler.HandleText(currentText.String())
		}

		contentFinalized = true
	}
	defer func() {
		if *bufferSearchText {
			finalizeContentBlocks()
		}
	}()

	// Process stream events
	log.Debug("waiting for stream events")
streamLoop:
	for stream.Next() {
		event := stream.Current()
		stats.observe(event, time.Now())

		switch event.Type {
		case "response.created":
			// Response created, store the response ID
			telemetry.AddEvent(ctx, "response_created",
				attribute.String("response_id", event.Response.ID),
			)

		case "response.output_text.delta":
			// Text content delta
			if event.Delta != "" {
				if isStreaming && thinkingStarted {
					streamHandler.HandleThinkingBlockEnd()
					thinkingStarted = false
				}
				if contentBlockEnded {
					currentText.Reset()
					contentBlockEnded = false
				}
				currentText.WriteString(event.Delta)
				if isStreaming && !*bufferSearchText {
					streamHandler.HandleTextDelta(event.Delta)
				}
			}

		case "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
			// Reasoning content delta - stored in thread to persist across API calls
			if event.Delta != "" {
				t.pendingReasoning.WriteString(event.Delta)
				if isStreaming {
					// Signal start of thinking block before first delta
					if !thinkingStarted {
						streamHandler.HandleThinkingStart()
						thinkingStarted = true
					}
					streamHandler.HandleThinkingDelta(event.Delta)
				}
			}

		case "response.reasoning_text.done", "response.reasoning_summary_text.done":
			// Reasoning content complete - end thinking block for streaming handlers
			if isStreaming && thinkingStarted {
				streamHandler.HandleThinkingBlockEnd()
				thinkingStarted = false
			}
			flushPendingReasoning()

		case "response.function_call_arguments.delta":
			// Function call arguments delta
			callID := event.ItemID
			if pendingToolCalls[callID] == nil {
				pendingToolCalls[callID] = &toolCallState{}
			}
			pendingToolCalls[callID].arguments.WriteString(event.Delta)

		case "response.function_call_arguments.done":
			// Function call arguments complete
			callID := event.ItemID
			if pendingToolCalls[callID] == nil {
				pendingToolCalls[callID] = &toolCallState{}
			}
			pendingToolCalls[callID].callID = callID
			pendingToolCalls[callID].arguments.Reset()
			pendingToolCalls[callID].arguments.WriteString(event.Arguments)

		case "response.output_item.added":
			// New output item added - check if it's a function call
			if item := event.Item; item.Type == "function_call" {
				toolsUsed = true
			} else if item.Type == "web_search_call" {
				*bufferSearchText = true
			}

		case "response.output_item.done":
			// Output item complete
			item := event.Item

			switch item.Type {
			case "web_search_call":
				if isStreaming && thinkingStarted {
					streamHandler.HandleThinkingBlockEnd()
					thinkingStarted = false
				}

				if isStreaming && !contentBlockEnded && currentText.Len() > 0 {
					streamHandler.HandleContentBlockEnd()
					contentBlockEnded = true
				}
				*bufferSearchText = true

				webSearch := item.AsWebSearchCall()
				callID := webSearch.ID
				if callID == "" {
					callID = item.ID
				}

				toolInput := webSearchInputJSON(webSearch.Action, string(webSearch.Status))
				handler.HandleToolUse(callID, openAISearchToolName, toolInput)

				rawItem := []byte(webSearch.RawJSON())
				if len(rawItem) == 0 {
					if marshaled, err := json.Marshal(webSearch); err == nil {
						rawItem = marshaled
					}
				}

				flushPendingReasoning()

				storedItem := StoredInputItem{
					Type:    "web_search_call",
					CallID:  callID,
					Status:  string(webSearch.Status),
					Action:  webSearch.Action.Type,
					RawItem: rawItem,
				}
				details := webSearchDetailsFromAction(webSearch.Action)
				switch webSearch.Action.Type {
				case "open_page":
					storedItem.Content = details.url
				case "find_in_page":
					storedItem.Content = details.url
					storedItem.Arguments = details.pattern
				default:
					storedItem.Content = strings.Join(details.queries, ", ")
				}
				inputItems := fromStoredItems([]StoredInputItem{storedItem})
				t.appendHistoryItems(inputItems, []StoredInputItem{storedItem})
				serverKnownItems = append(serverKnownItems, inputItems...)

				result := webSearchStructuredResult(callID, webSearch)
				if meta, ok := result.Metadata.(tooltypes.OpenAIWebSearchMetadata); ok {
					extendWebSearchMetadataFromRawItem(&meta, rawItem)
					result.Metadata = meta
				}
				t.SetStructuredToolResult(callID, result)
				handler.HandleToolResult(callID, openAISearchToolName, structuredToolResultToToolResult(result))

			case "function_call":
				// Complete function call
				toolsUsed = true

				// Signal end of thinking block before first tool use (adds line break)
				if isStreaming && thinkingStarted {
					streamHandler.HandleThinkingBlockEnd()
					thinkingStarted = false
				}

				// Signal end of text content block before first tool use (adds line break)
				if isStreaming && !contentBlockEnded && currentText.Len() > 0 {
					streamHandler.HandleContentBlockEnd()
					contentBlockEnded = true
				}

				funcCall := item.AsFunctionCall()

				// Flush pending reasoning before collecting the function call so replay
				// preserves the reasoning-before-tools boundary.
				flushPendingReasoning()

				functionCalls = append(functionCalls, functionCallInvocation{
					outputIndex: event.OutputIndex,
					callID:      funcCall.CallID,
					name:        funcCall.Name,
					arguments:   funcCall.Arguments,
				})

			case "message":
				// Complete message - add to input items if assistant
				msg := item.AsMessage()
				if msg.Role == "assistant" {
					// Extract text content
					var textContent string
					for _, content := range msg.Content {
						if content.Type == "output_text" {
							textPart := content.AsOutputText()
							textContent += textPart.Text
							if *bufferSearchText && textPart.Text != "" {
								handleWebSearchText(handler, textPart)
							}
						}
					}
					if textContent != "" {
						if isStreaming && !contentBlockEnded && (currentText.Len() > 0 || *bufferSearchText) {
							streamHandler.HandleContentBlockEnd()
							contentBlockEnded = true
						} else if !isStreaming && !*bufferSearchText {
							handler.HandleText(textContent)
						}

						// Flush pending reasoning to storedItems before adding message
						flushPendingReasoning()

						rawItem := json.RawMessage(item.RawJSON())
						if len(rawItem) == 0 {
							if marshaled, err := json.Marshal(item); err == nil {
								rawItem = marshaled
							}
						}
						storedItem := StoredInputItem{
							Type:    "message",
							Role:    "assistant",
							Content: textContent,
							RawItem: rawItem,
						}
						inputItems := fromStoredItems([]StoredInputItem{storedItem})
						t.appendHistoryItems(inputItems, []StoredInputItem{storedItem})
						serverKnownItems = append(serverKnownItems, inputItems...)

						currentText.Reset()
						contentBlockEnded = false
					}
				}
			}

		case "response.completed":
			// Response completed
			finalResponse = &event.Response
			responseCompleted = true
			responseID = event.Response.ID
			telemetry.AddEvent(ctx, "response_completed",
				attribute.String("response_id", event.Response.ID),
				attribute.String("status", string(event.Response.Status)),
			)

			finalizeContentBlocks()
			flushPendingReasoning()

		case "response.incomplete":
			// Response ended but is incomplete (e.g. max_output_tokens/content_filter)
			finalResponse = &event.Response
			responseIncompleteReason = event.Response.IncompleteDetails.Reason
			telemetry.AddEvent(ctx, "response_incomplete",
				attribute.String("response_id", event.Response.ID),
				attribute.String("reason", responseIncompleteReason),
			)

			finalizeContentBlocks()

		case "response.failed", "error":
			// Handle errors
			eventErr := newResponseStreamEventError(event)
			if !isRetryableResponseStreamEventError(event) {
				streamProcessingErr = retry.Unrecoverable(eventErr)
			} else {
				streamProcessingErr = eventErr
			}
			break streamLoop

		case "response.in_progress", "response.queued":
			// Status updates - no action needed
			continue
		}
	}

	// Check for stream errors
	if err := stream.Err(); streamProcessingErr == nil && err != nil {
		// Log detailed error information for debugging API failures
		var apiErr *openai.Error
		if errors.As(err, &apiErr) {
			log.WithField("status_code", apiErr.StatusCode).
				WithField("error_code", apiErr.Code).
				WithField("error_message", apiErr.Message).
				WithField("error_type", apiErr.Type).
				WithField("error_param", apiErr.Param).
				WithField("raw_json", apiErr.RawJSON()).
				Debug("API error details")
		}
		streamProcessingErr = errors.Wrap(err, "stream error")
	}
	if err := ctx.Err(); err != nil {
		streamProcessingErr = err
	}
	if errors.Is(streamProcessingErr, context.Canceled) || errors.Is(streamProcessingErr, context.DeadlineExceeded) {
		return result(), streamProcessingErr
	}

	complete := func(ctx context.Context) (processStreamResult, error) {
		sort.SliceStable(functionCalls, func(i, j int) bool {
			return functionCalls[i].outputIndex < functionCalls[j].outputIndex
		})
		inputs := make([]responses.ResponseInputItemUnionParam, 0, 2*len(functionCalls))
		stored := make([]StoredInputItem, 0, cap(inputs))
		for _, functionCall := range functionCalls {
			handler.HandleToolUse(functionCall.callID, functionCall.name, functionCall.arguments)

			// The function call itself is already present in the server's response
			// state; only its locally produced output is incremental input.
			functionCallItem := responses.ResponseInputItemUnionParam{
				OfFunctionCall: &responses.ResponseFunctionToolCallParam{
					CallID:    functionCall.callID,
					Name:      functionCall.name,
					Arguments: functionCall.arguments,
				},
			}
			serverKnownItems = append(serverKnownItems, functionCallItem)
			inputs = append(inputs, functionCallItem)
			stored = append(stored, StoredInputItem{
				Type:      "function_call",
				CallID:    functionCall.callID,
				Name:      functionCall.name,
				Arguments: functionCall.arguments,
			})
		}

		toolExecutions, executionErr := t.executeFunctionCallsParallel(ctx, functionCalls, handler)
		for i, toolExecution := range toolExecutions {
			functionCall := functionCalls[i]
			toolResult := toolExecution.Result

			outputUnion, storedOutput, rawOutput := buildStoredFunctionCallOutput(toolResult)
			inputItem := responses.ResponseInputItemUnionParam{
				OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
					CallID: param.NewOpt(functionCall.callID),
					Output: outputUnion,
				},
			}
			inputs = append(inputs, inputItem)
			stored = append(stored, StoredInputItem{
				Type:      "function_call_output",
				CallID:    functionCall.callID,
				Output:    storedOutput,
				RawOutput: rawOutput,
			})
			localInputTokens += approximateResponseInputItemTokens(inputItem)
		}
		// Publish the entire batch before propagating a failure. A concurrent save
		// or fork must never see calls without outputs or discard completed work.
		if len(functionCalls) > 0 {
			t.historyMu.Lock()
			t.appendHistoryItemsLocked(ctx, inputs, stored)
			for i, execution := range toolExecutions {
				t.SetStructuredToolResult(functionCalls[i].callID, execution.StructuredResult)
			}
			t.historyMu.Unlock()
		}
		if executionErr != nil {
			return result(), executionErr
		}
		if err := ctx.Err(); err != nil {
			return result(), err
		}

		if streamProcessingErr != nil {
			return result(), nil
		}

		// Update usage from final response
		if finalResponse != nil {
			t.updateUsageWithLocalInput(
				finalResponse.Usage,
				model,
				llmtypes.OpenAIServiceTier(finalResponse.ServiceTier),
				localInputTokens,
			)
			if !opt.DisableUsageLog {
				usage.LogLLMUsage(ctx, t.GetUsage(), model, apiStartTime, int(finalResponse.Usage.OutputTokens))
			}
		}

		return result(), nil
	}

	streamResult := result()
	streamResult.complete = complete
	if streamProcessingErr != nil {
		return streamResult, streamProcessingErr
	}
	if responseIncompleteReason != "" {
		return streamResult, &responseIncompleteError{reason: responseIncompleteReason}
	}
	if !responseCompleted {
		return streamResult, errors.New("response stream ended before response.completed event")
	}
	return streamResult, nil
}

type processStreamResult struct {
	toolsUsed         bool
	responseCompleted bool
	responseID        string
	serverKnownItems  []responses.ResponseInputItemUnionParam
	response          *responses.Response
	stats             responsesStreamStats
	// complete returns only tool/context errors; readStream owns stream errors.
	complete func(context.Context) (processStreamResult, error)
}

type responseStreamEventError struct {
	code       string
	message    string
	retryAfter *time.Time
}

func newResponseStreamEventError(event responses.ResponseStreamEventUnion) *responseStreamEventError {
	code := responseStreamEventErrorCode(event)
	message := responseStreamEventErrorMessage(event)
	return &responseStreamEventError{
		code:       code,
		message:    message,
		retryAfter: responseStreamEventRetryAfter(event.RawJSON(), code, message, time.Now()),
	}
}

func (e *responseStreamEventError) Error() string {
	if e == nil {
		return ""
	}
	return e.message
}

type functionCallInvocation struct {
	outputIndex int64
	callID      string
	name        string
	arguments   string
}

func (call functionCallInvocation) canSleep() bool {
	return call.name == tools.ClockSleepToolName || call.name == "code_execute"
}

func responseStreamEventErrorMessage(event responses.ResponseStreamEventUnion) string {
	if strings.TrimSpace(event.Message) != "" {
		return event.Message
	}
	if strings.TrimSpace(event.Response.Error.Message) != "" {
		return event.Response.Error.Message
	}
	if event.Response.Error.Code != "" {
		return string(event.Response.Error.Code)
	}
	return "Unknown error"
}

func responseStreamEventErrorCode(event responses.ResponseStreamEventUnion) string {
	return strings.ToLower(strings.TrimSpace(firstNonEmpty(
		event.Code,
		string(event.Response.Error.Code),
	)))
}

func isRetryableResponseStreamEventError(event responses.ResponseStreamEventUnion) bool {
	return !isPermanentResponsesErrorCode(responseStreamEventErrorCode(event))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// toolCallState tracks the state of a pending tool call during streaming.
type toolCallState struct {
	callID    string
	arguments strings.Builder
}

func buildStoredFunctionCallOutput(result tooltypes.ToolResult) (
	responses.ResponseInputItemFunctionCallOutputOutputUnionParam,
	string,
	json.RawMessage,
) {
	resultStr := result.AssistantFacing()
	outputUnion := responses.ResponseInputItemFunctionCallOutputOutputUnionParam{
		OfString: param.NewOpt(resultStr),
	}
	if rich, ok := result.(tooltypes.MultiModalToolResult); ok {
		if outputItems := responseFunctionCallOutputItems(rich.ContentParts()); len(outputItems) > 0 {
			outputUnion = responses.ResponseInputItemFunctionCallOutputOutputUnionParam{
				OfResponseFunctionCallOutputItemArray: outputItems,
			}
			if rawOutput, err := json.Marshal(outputItems); err == nil {
				return outputUnion, resultStr, rawOutput
			}
		}
	}

	return outputUnion, resultStr, nil
}

type structuredResultToolResult struct {
	result tooltypes.StructuredToolResult
}

func (r structuredResultToolResult) AssistantFacing() string {
	registry := renderers.NewRendererRegistry()
	return tooltypes.StringifyToolResult(registry.Render(r.result), r.result.Error)
}

func (r structuredResultToolResult) IsError() bool {
	return !r.result.Success
}

func (r structuredResultToolResult) GetError() string {
	return r.result.Error
}

func (r structuredResultToolResult) GetResult() string {
	registry := renderers.NewRendererRegistry()
	return registry.Render(r.result)
}

func (r structuredResultToolResult) StructuredData() tooltypes.StructuredToolResult {
	return r.result
}

func structuredToolResultToToolResult(result tooltypes.StructuredToolResult) tooltypes.ToolResult {
	return structuredResultToolResult{result: result}
}

func responseFunctionCallOutputItems(parts []tooltypes.ToolResultContentPart) responses.ResponseFunctionCallOutputItemListParam {
	result := make(responses.ResponseFunctionCallOutputItemListParam, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case tooltypes.ToolResultContentPartTypeText:
			if strings.TrimSpace(part.Text) == "" {
				continue
			}
			result = append(result, responses.ResponseFunctionCallOutputItemParamOfInputText(part.Text))
		case tooltypes.ToolResultContentPartTypeImage:
			if strings.TrimSpace(part.ImageURL) == "" {
				// Keep the result honest when surrounding text names an image
				// that was never materialized for the model.
				if notice := base.UndeliveredImageNotice(part); notice != "" {
					result = append(result, responses.ResponseFunctionCallOutputItemParamOfInputText(notice))
				}
				continue
			}
			detail := responses.ResponseInputImageContentDetailAuto
			if strings.TrimSpace(part.Detail) == "original" {
				detail = responses.ResponseInputImageContentDetailOriginal
			}
			result = append(result, responses.ResponseFunctionCallOutputItemUnionParam{
				OfInputImage: &responses.ResponseInputImageContentParam{
					Detail:   detail,
					ImageURL: param.NewOpt(part.ImageURL),
				},
			})
		}
	}
	return result
}

// executeFunctionCallsParallel executes a response's function calls concurrently,
// streams results as they complete, and returns them in response order.
func (t *Thread) executeFunctionCallsParallel(
	ctx context.Context,
	functionCalls []functionCallInvocation,
	handler llmtypes.MessageHandler,
) ([]base.ToolExecution, error) {
	toolExecutions := make([]base.ToolExecution, len(functionCalls))
	type completedToolExecution struct {
		index     int
		execution base.ToolExecution
	}
	completed := make(chan completedToolExecution, len(functionCalls))
	// One subscription covers every sleeper in this batch. Only clock_sleep
	// observes the signal; a code_execute parent and its other children keep going.
	var wake <-chan struct{}
	if t.persistentTurn != nil && t.Steering != nil && slices.ContainsFunc(functionCalls, functionCallInvocation.canSleep) {
		ready, stop, err := t.Steering.WatchPending(ctx, t.ConversationID)
		if err != nil {
			logger.G(ctx).WithError(err).Warn("failed to watch for steering during clock sleep")
		} else {
			defer stop()
			wake = ready
		}
	}
	failed := func(call functionCallInvocation, failure tooltypes.BaseToolResult, err error) base.ToolExecution {
		structured := failure.StructuredData()
		structured.ToolName = call.name
		return base.ToolExecution{
			Input:            call.arguments,
			Result:           failure,
			StructuredResult: structured,
			RenderedOutput:   t.RendererRegistry.Render(structured),
			Err:              err,
		}
	}

	for i, functionCall := range functionCalls {
		go func() {
			if err := ctx.Err(); err != nil {
				completed <- completedToolExecution{
					index: i,
					execution: failed(functionCall, tooltypes.BaseToolResult{
						Error:          "Tool not started: " + err.Error(),
						FailureKind:    "cancelled",
						FailureOutcome: "not_started",
					}, nil),
				}
				return
			}

			toolCtx := ctx
			if wake != nil && functionCall.canSleep() {
				toolCtx = tooltypes.ContextWithClockWake(ctx, wake)
			}
			completed <- completedToolExecution{
				index: i,
				execution: base.ExecuteEnvironmentToolWithHandler(
					toolCtx,
					t,
					t.RendererRegistry,
					functionCall.name,
					functionCall.arguments,
					functionCall.callID,
					handler,
				),
			}
		}()
	}

	for range functionCalls {
		result := <-completed
		functionCall := functionCalls[result.index]
		if result.execution.Err != nil {
			// The runner may have already performed side effects before the
			// transport failed. Keep the original error for the caller only.
			result.execution = failed(functionCall, tooltypes.BaseToolResult{
				Error:          "Tool outcome unknown. Check for side effects before retrying.",
				FailureKind:    "transport",
				FailureOutcome: "unknown",
			}, result.execution.Err)
		}
		toolExecutions[result.index] = result.execution
		handler.HandleToolResult(functionCall.callID, functionCall.name, result.execution.Result)
	}

	for i, execution := range toolExecutions {
		if execution.Err != nil {
			return toolExecutions, errors.Wrapf(execution.Err, "failed to execute tool %s", functionCalls[i].name)
		}
	}
	return toolExecutions, nil
}

// updateUsage updates the thread's usage statistics from a response.
func (t *Thread) updateUsage(usage responses.ResponseUsage, model string) {
	t.updateUsageAccounting(usage, model, "", true, 0)
}

// updateUsageWithLocalInput includes client-produced input items, such as
// function outputs, that were appended after the server calculated response usage.
func (t *Thread) updateUsageWithLocalInput(
	usage responses.ResponseUsage,
	model string,
	serviceTier llmtypes.OpenAIServiceTier,
	localInputTokens int,
) {
	t.updateUsageAccounting(usage, model, serviceTier, true, localInputTokens)
}

// updateUsageTotals records billable usage without replacing the live history's
// current-context estimate. Remote compaction installs that estimate atomically
// with its revision-checked replacement history.
func (t *Thread) updateUsageTotals(usage responses.ResponseUsage, model string, serviceTier llmtypes.OpenAIServiceTier) {
	t.updateUsageAccounting(usage, model, serviceTier, false, 0)
}

func (t *Thread) updateUsageAccounting(
	usage responses.ResponseUsage,
	model string,
	serviceTier llmtypes.OpenAIServiceTier,
	updateCurrentContext bool,
	localInputTokens int,
) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Usage == nil {
		t.Usage = &llmtypes.Usage{}
	}

	inputTokens := int(usage.InputTokens)
	outputTokens := int(usage.OutputTokens)
	cacheWriteTokens := int(usage.InputTokensDetails.CacheWriteTokens)

	// Cache-write tokens are included in the response's input token count, but
	// Usage.TotalTokens treats cache creation as a separate category.
	t.Usage.InputTokens += max(inputTokens-cacheWriteTokens, 0)
	t.Usage.OutputTokens += outputTokens

	// Update cached tokens if available
	if usage.InputTokensDetails.CachedTokens > 0 {
		t.Usage.CacheReadInputTokens += int(usage.InputTokensDetails.CachedTokens)
	}
	if cacheWriteTokens > 0 {
		t.Usage.CacheCreationInputTokens += cacheWriteTokens
	}

	// Calculate costs based on model pricing
	pricing := t.getPricingForServiceTier(model, serviceTier)

	// Calculate individual costs
	cachedTokens := int(usage.InputTokensDetails.CachedTokens)
	pricing = pricing.ForPromptTokens(inputTokens)

	// Non-cached input tokens
	nonCachedInput := inputTokens - cachedTokens - cacheWriteTokens
	inputCost := float64(max(nonCachedInput, 0)) * pricing.Input
	t.Usage.InputCost += inputCost

	// Cached input tokens (typically cheaper)
	cacheReadCost := float64(max(cachedTokens, 0)) * pricing.CachedInput
	t.Usage.CacheReadCost += cacheReadCost

	// Cache write tokens are billed separately from regular input when pricing
	// provides a cache-write rate.
	cacheWriteCost := float64(max(cacheWriteTokens, 0)) * pricing.CacheWriteInput
	t.Usage.CacheCreationCost += cacheWriteCost

	// Output tokens
	outputCost := float64(outputTokens) * pricing.Output
	t.Usage.OutputCost += outputCost

	// Accounting has no request context. Export disjoint per-response counts,
	// not the persisted input total (which includes cache reads) or local estimates.
	ctx := context.Background()
	telemetry.RecordTokenUsage(ctx, "openai", model, "input", int64(max(nonCachedInput, 0)))
	telemetry.RecordTokenUsage(ctx, "openai", model, "output", usage.OutputTokens)
	telemetry.RecordTokenUsage(ctx, "openai", model, "cache_read",
		usage.InputTokensDetails.CachedTokens,
	)
	telemetry.RecordTokenUsage(ctx, "openai", model, "cache_write",
		usage.InputTokensDetails.CacheWriteTokens,
	)
	telemetry.RecordCost(ctx, "openai", model, inputCost+cacheReadCost+cacheWriteCost+outputCost)

	if updateCurrentContext {
		t.Usage.CurrentContextWindow = inputTokens + outputTokens + max(localInputTokens, 0)
		t.Usage.MaxContextWindow = pricing.ContextWindow
	}
}
