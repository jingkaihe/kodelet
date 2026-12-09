// Package google implements the LLM Thread interface with the Google Gen AI SDK
// for the Gemini API, Vertex AI and compatible endpoints.
package google

import (
	"context"
	stderrors "errors"
	"iter"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/sync/errgroup"
	"google.golang.org/genai"

	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/steer"
	"github.com/jingkaihe/kodelet/pkg/sysprompt"
	"github.com/jingkaihe/kodelet/pkg/telemetry"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/jingkaihe/kodelet/pkg/usage"
)

// ProviderName is the provider identifier stored with conversations.
const ProviderName = "google"

type generateStreamFunc func(
	ctx context.Context,
	model string,
	contents []*genai.Content,
	config *genai.GenerateContentConfig,
) iter.Seq2[*genai.GenerateContentResponse, error]

// Thread implements the Thread interface using the Google Gen AI API.
type Thread struct {
	*base.Thread
	platform       string
	messages       []*genai.Content
	generateStream generateStreamFunc
}

// Provider returns the provider name for this thread.
func (t *Thread) Provider() string {
	return ProviderName
}

// NewThread creates a thread for the Gemini API, Vertex AI, or a compatible endpoint.
func NewThread(config llmtypes.Config) (*Thread, error) {
	config, err := normalizeConfig(config)
	if err != nil {
		return nil, err
	}
	cc, platform, err := clientConfig(config)
	if err != nil {
		return nil, err
	}
	client, err := genai.NewClient(context.Background(), cc)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create Google Gen AI client")
	}
	return newThread(config, platform, client.Models.GenerateContentStream), nil
}

func normalizeConfig(config llmtypes.Config) (llmtypes.Config, error) {
	if err := llmtypes.NormalizeReasoningConfig(&config); err != nil {
		return llmtypes.Config{}, err
	}
	if config.Provider == "" {
		config.Provider = ProviderName
	}
	if config.Model == "" {
		config.Model = defaultModel
	}
	if _, err := thinkingLevel(config.ReasoningEffort, config.Model); err != nil {
		return llmtypes.Config{}, err
	}
	return config, nil
}

func newThread(config llmtypes.Config, platform string, generate generateStreamFunc) *Thread {
	baseThread := base.NewThread(config, convtypes.GenerateID())
	thread := &Thread{
		Thread:         baseThread,
		platform:       platform,
		generateStream: generate,
	}
	baseThread.LoadConversation = thread.loadConversation
	return thread
}

// AddUserMessage adds a user message with optional images to the thread.
func (t *Thread) AddUserMessage(ctx context.Context, message string, imagePaths ...string) {
	t.SetContextBreakdown(nil)
	t.messages = append(t.messages, t.userContent(ctx, message, imagePaths))
	t.RecordUserMessageSource(ctx, llmtypes.UserMessageSource(ctx), t.messages)
}

// AddAssistantMessage appends a provider-native model message without calling the model.
func (t *Thread) AddAssistantMessage(_ context.Context, message string) {
	t.SetContextBreakdown(nil)
	t.messages = append(t.messages, genai.NewContentFromText(message, genai.RoleModel))
}

// userContent sends the images Gemini accepts, then the text, then a notice for
// each image it cannot take, so titles and previews start with the user's words.
func (t *Thread) userContent(ctx context.Context, text string, imagePaths []string) *genai.Content {
	parts, notices := t.userImageParts(ctx, imagePaths)
	parts = append(parts, &genai.Part{Text: text})
	return &genai.Content{Role: genai.RoleUser, Parts: append(parts, notices...)}
}

func (t *Thread) userImageParts(ctx context.Context, imagePaths []string) (parts, notices []*genai.Part) {
	if len(imagePaths) > base.MaxImageCount {
		logger.G(ctx).
			WithField("image_count", len(imagePaths)).
			WithField("max_image_count", base.MaxImageCount).
			Warn("too many images provided; truncating")
		imagePaths = imagePaths[:base.MaxImageCount]
	}
	for _, imagePath := range imagePaths {
		part, err := processImage(ctx, imagePath)
		if err != nil {
			logger.G(ctx).WithError(err).WithField("image_path", imagePath).Warn("failed to process image")
			notice := "An image could not be delivered to the model."
			if kind, path := base.ResolveImageInputPath(imagePath); kind != base.ImageInputDataURL {
				notice = "Image " + path + " could not be delivered to the model."
			}
			notices = append(notices, &genai.Part{Text: withReason(notice, err)})
			continue
		}
		parts = append(parts, part)
	}
	return parts, notices
}

// SendMessage sends a message to the model and runs tool calls until the turn ends.
func (t *Thread) SendMessage(
	ctx context.Context,
	message string,
	handler llmtypes.MessageHandler,
	opt llmtypes.MessageOpt,
) (finalOutput string, err error) {
	if opt.NoSaveConversation {
		defer t.BlockConversationFork()()
	}
	tracer := telemetry.Tracer("kodelet.llm")
	ctx, span := t.CreateMessageSpan(ctx, tracer, message, opt,
		attribute.String("reasoning_effort", t.Config.ReasoningEffort),
		attribute.String("platform", t.platform),
	)
	defer func() {
		usage := t.GetUsage()
		t.FinalizeMessageSpan(span, stderrors.Join(err, ctx.Err()),
			attribute.Int("tokens.cache_read", usage.CacheReadInputTokens),
		)
	}()
	if _, err = base.OpenEnvironment(ctx, t); err != nil {
		return "", errors.Wrap(err, "failed to open agent environment")
	}
	var finishReason llmtypes.AgentRunReason
	var stoppedErr error
	defer func() {
		runErr := err
		if runErr == nil {
			runErr = stoppedErr
		}
		if runErr == nil {
			runErr = ctx.Err()
		}
		outcome := llmtypes.NewAgentRunOutcome(runErr, finishReason)
		if closeErr := base.CloseEnvironmentWithOutcome(context.WithoutCancel(ctx), t, outcome); err == nil && closeErr != nil {
			err = errors.Wrap(closeErr, "failed to close agent environment")
		}
	}()

	var originalMessages []*genai.Content
	if opt.NoSaveConversation {
		originalMessages = append([]*genai.Content(nil), t.messages...)
		originalHistory := t.GetCompactionHistory()
		originalResults := t.GetStructuredToolResults()
		originalMetadata := t.GetMetadata()
		originalUsage := t.GetUsage()
		defer func() {
			t.messages = originalMessages
			t.SetCompactionHistory(originalHistory)
			t.SetStructuredToolResults(originalResults)
			t.RestoreMessageMetadata(originalMetadata)
			t.RestoreContextBreakdown(originalUsage)
		}()
	}

	message, err = base.ProcessUserMessage(ctx, t, message)
	if err != nil {
		return "", err
	}

	model := t.Config.Model
	if opt.UseWeakModel && t.Config.WeakModel != "" {
		model = t.Config.WeakModel
	}

	turnCount := 0
	incomingUserAppended := false
	maxTurns := max(opt.MaxTurns, 0)
	if err := base.DispatchAgentStart(ctx, t); err != nil {
		return "", errors.Wrap(err, "failed to dispatch agent start")
	}

OUTER:
	for {
		select {
		case <-ctx.Done():
			logger.G(ctx).Info("stopping kodelet.llm.google")
			break OUTER
		default:
			if err := base.HandlePendingEnvironmentReload(ctx, t, handler, opt.NoSaveConversation); err != nil {
				return "", err
			}
			if maxTurns > 0 && turnCount >= maxTurns {
				finishReason = llmtypes.AgentRunReasonTurnLimit
				logger.G(ctx).
					WithField("turn_count", turnCount).
					WithField("max_turns", maxTurns).
					Warn("reached maximum turn limit, stopping interaction")
				break OUTER
			}
			if err := base.DispatchTurnStart(ctx, t, turnCount+1); err != nil {
				return "", errors.Wrap(err, "failed to dispatch turn start")
			}

			// Regenerate the system prompt from the current environment snapshot.
			contexts := base.EnvironmentContexts(t)
			systemPrompt, err := base.ProcessSystemPrompt(ctx, t, sysprompt.SystemPrompt(model, t.Config, contexts))
			if err != nil {
				return "", errors.Wrap(err, "failed to process agent initialization")
			}

			// Pre-turn compaction excludes the incoming message, which is appended
			// once afterwards so the request keeps its text and images intact.
			previousMarkerID := t.CompactionMarkerID()
			beforeCurrentUser := !incomingUserAppended
			t.TryAutoCompact(ctx, t.CompactRatioOrDefault(opt.CompactRatio), t.CompactContext)
			if !incomingUserAppended {
				t.AddUserMessage(llmtypes.WithUserMessageSource(ctx, opt.UserMessageSource), message, opt.Images...)
				incomingUserAppended = true
			}
			if !opt.NoSaveConversation {
				t.PublishCompaction(ctx, t, handler, previousMarkerID, beforeCurrentUser)
			}

			exchangeOutput, toolsUsed, err := t.processMessageExchange(ctx, handler, model, systemPrompt, opt.WithTurnInitiator(turnCount))
			if err != nil {
				// Sessions reuse the thread, and later requests cannot replay calls without results.
				t.dropUnansweredCalls()
				if errors.Is(err, context.Canceled) {
					stoppedErr = err
					logger.G(ctx).Info("request to Google cancelled, stopping kodelet.llm.google")
					break OUTER
				}
				return "", err
			}

			turnCount++
			finalOutput = exchangeOutput

			canContinue := maxTurns == 0 || turnCount < maxTurns
			continued, err := base.TriggerTurnEnd(ctx, t, handler, finalOutput, turnCount, canContinue)
			if err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					stoppedErr = err
					break OUTER
				}
				return "", errors.Wrap(err, "failed to dispatch turn end")
			}
			if continued {
				if !opt.NoSaveConversation {
					if err := t.SaveConversation(context.WithoutCancel(ctx)); err != nil {
						return "", errors.Wrap(err, "failed to checkpoint extension follow-ups")
					}
				}
				continue OUTER
			}

			if !toolsUsed {
				continued, err := base.HandleAgentStopFollowUps(ctx, t, handler, canContinue)
				if err != nil {
					if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						stoppedErr = err
						break OUTER
					}
					return "", errors.Wrap(err, "failed to dispatch agent end")
				}
				if continued {
					if !opt.NoSaveConversation {
						if err := t.SaveConversation(context.WithoutCancel(ctx)); err != nil {
							return "", errors.Wrap(err, "failed to checkpoint extension follow-ups")
						}
					}
					continue OUTER
				}
				if canContinue && t.HasPendingSteer(ctx) {
					continue OUTER
				}
				break OUTER
			}
		}
	}

	if opt.NoSaveConversation {
		t.messages = originalMessages
	}
	// Input not yet appended survives only in the admission checkpoint; keep it.
	if incomingUserAppended && t.Persisted && t.Store != nil && !opt.NoSaveConversation {
		t.SaveConversation(context.Background())
	}

	handler.HandleDone()
	return finalOutput, nil
}

func (t *Thread) generateConfig(model, systemPrompt string, declarations []*genai.FunctionDeclaration) *genai.GenerateContentConfig {
	// normalizeConfig validated the effort when the thread was created.
	level, _ := thinkingLevel(t.Config.ReasoningEffort, model)
	// max_output_tokens is not sent: Gemini counts thinking against it.
	config := &genai.GenerateContentConfig{
		ThinkingConfig: &genai.ThinkingConfig{IncludeThoughts: true, ThinkingLevel: level},
	}
	if strings.TrimSpace(systemPrompt) != "" {
		config.SystemInstruction = &genai.Content{Parts: []*genai.Part{{Text: systemPrompt}}}
	}
	if len(declarations) > 0 {
		config.Tools = []*genai.Tool{{FunctionDeclarations: declarations}}
	}
	return config
}

// processMessageExchange sends one request and executes any function calls.
func (t *Thread) processMessageExchange(
	ctx context.Context,
	handler llmtypes.MessageHandler,
	model string,
	systemPrompt string,
	opt llmtypes.MessageOpt,
) (string, bool, error) {
	var declarations []*genai.FunctionDeclaration
	if !opt.NoToolUse {
		declarations = toFunctionDeclarations(t.tools(opt))
	}
	if err := t.processPendingSteer(ctx, handler); err != nil {
		return "", false, errors.Wrap(err, "failed to process pending steer")
	}
	config := t.generateConfig(model, systemPrompt, declarations)
	refreshContext := func(response *modelResponse) {
		breakdown := base.EstimateContextBreakdown(systemPrompt, declarations, contextHistory(t.messages), t.Config.EffectiveCodeMode())
		if response != nil && response.usage != nil {
			// Keyed by response ID, so refreshing after tool results does not double count.
			t.RecordContextThinking(response.responseID, int(response.usage.ThoughtsTokenCount))
		}
		t.SetContextBreakdown(breakdown)
	}
	refreshContext(nil)

	telemetry.AddEvent(ctx, "api_call_start", attribute.String("model", model))
	apiStartTime := time.Now()
	streamHandler, isStreamingHandler := handler.(llmtypes.StreamingMessageHandler)
	if !isStreamingHandler {
		streamHandler = nil
	}

	response, err := t.generateWithRetry(ctx, model, config, streamHandler)
	if err != nil {
		if t.Persisted && t.Store != nil && !opt.NoSaveConversation {
			t.SaveConversation(ctx)
		}
		return "", false, errors.Wrap(err, "error sending message to Google")
	}
	outputTokens := 0
	if response.usage != nil {
		outputTokens = int(response.usage.CandidatesTokenCount + response.usage.ThoughtsTokenCount)
	}
	telemetry.AddEvent(ctx, "api_call_complete",
		attribute.Int("output_tokens", outputTokens),
		attribute.String("finish_reason", string(response.finishReason)),
	)

	t.updateUsage(response.usage, model)
	calls := toolCallsFromContent(response.content)
	// A rejected turn stays out of history, so its text and calls are never replayed.
	finishErr := finishError(response, hasAnswerText(response.content), len(calls) > 0)
	if finishErr == nil {
		if len(response.content.Parts) > 0 {
			t.messages = append(t.messages, response.content)
		}
		refreshContext(response)
	}
	if usageHandler, ok := handler.(llmtypes.UsageMessageHandler); ok {
		usageHandler.HandleUsage(t.GetUsage())
	}
	if finishErr != nil {
		return "", false, finishErr
	}

	var finalOutput strings.Builder
	for _, part := range response.content.Parts {
		if part.Text == "" || part.FunctionCall != nil {
			continue
		}
		if part.Thought {
			if !isStreamingHandler {
				handler.HandleThinking(part.Text)
			}
			continue
		}
		if !isStreamingHandler {
			handler.HandleText(part.Text)
		}
		finalOutput.WriteString(part.Text)
	}

	if len(calls) == 0 {
		if !opt.DisableUsageLog {
			usage.LogLLMUsage(ctx, t.GetUsage(), model, apiStartTime, outputTokens)
		}
		return finalOutput.String(), false, nil
	}

	results, err := t.executeToolsParallel(ctx, handler, calls)
	if err != nil {
		return "", false, errors.Wrap(err, "failed to execute tools in parallel")
	}
	responseParts := make([]*genai.Part, 0, len(results))
	for _, result := range results {
		t.SetStructuredToolResult(result.call.id, result.structured)
		logger.G(ctx).
			WithField("tool_name", result.call.name).
			WithField("result", result.output.AssistantFacing()).
			Debug("adding tool result to messages")
		responseParts = append(responseParts, functionResponsePart(result.call, result.output))
	}
	// All results for a model turn belong in one user content, in call order.
	t.messages = append(t.messages, &genai.Content{Role: genai.RoleUser, Parts: responseParts})
	refreshContext(response)
	if usageHandler, ok := handler.(llmtypes.UsageMessageHandler); ok {
		usageHandler.HandleUsage(t.GetUsage())
	}

	if !opt.DisableUsageLog {
		usage.LogLLMUsage(ctx, t.GetUsage(), model, apiStartTime, outputTokens)
	}
	if t.Persisted && t.Store != nil && !opt.NoSaveConversation {
		t.SaveConversation(ctx)
	}
	return finalOutput.String(), true, nil
}

func hasAnswerText(content *genai.Content) bool {
	return slices.ContainsFunc(content.Parts, func(part *genai.Part) bool {
		return part.Text != "" && !part.Thought && part.FunctionCall == nil
	})
}

// finishError rejects turns Gemini did not finish normally, so their function
// calls never run. Only a text answer cut short by the token limit is kept.
func finishError(response *modelResponse, hasText, hasCalls bool) error {
	switch response.finishReason {
	case genai.FinishReasonStop:
		return nil
	case genai.FinishReasonMaxTokens:
		if hasText && !hasCalls {
			return nil
		}
		return errors.New("Gemini reached its output token limit before finishing its response")
	}
	if message := strings.TrimSpace(response.finishMessage); message != "" {
		return errors.Errorf("Gemini stopped with finish reason %s: %s", response.finishReason, message)
	}
	return errors.Errorf("Gemini stopped with finish reason %s", response.finishReason)
}

func (t *Thread) generateWithRetry(
	ctx context.Context,
	model string,
	config *genai.GenerateContentConfig,
	handler llmtypes.StreamingMessageHandler,
) (response *modelResponse, err error) {
	ctx, span := t.StartModelSpan(ctx, ProviderName, model,
		attribute.Bool("gen_ai.request.stream", handler != nil))
	defer func() {
		if response != nil {
			span.SetAttributes(
				attribute.String("gen_ai.response.id", response.responseID),
				attribute.String("gen_ai.response.model", response.modelVersion),
			)
			if usage := response.usage; usage != nil {
				span.SetAttributes(
					attribute.Int("gen_ai.usage.input_tokens", int(usage.PromptTokenCount)),
					attribute.Int("gen_ai.usage.output_tokens", int(usage.CandidatesTokenCount+usage.ThoughtsTokenCount)),
					attribute.Int("gen_ai.usage.cache_read.input_tokens", int(usage.CachedContentTokenCount)),
					attribute.Int("gen_ai.usage.reasoning.output_tokens", int(usage.ThoughtsTokenCount)),
				)
			}
		}
		base.FinishModelSpan(span, stderrors.Join(err, ctx.Err()))
	}()

	retryConfig := t.Config.Retry
	delayType := retry.BackOffDelay
	if retryConfig.BackoffType == "fixed" {
		delayType = retry.FixedDelay
	}
	contents := requestContents(t.messages)
	var attempts []error
	err = retry.Do(
		func() error {
			accumulator := newStreamAccumulator(handler)
			streamErr := t.consumeStream(ctx, model, contents, config, accumulator)
			if streamErr != nil {
				attempts = append(attempts, streamErr)
				if accumulator.emitted {
					// Output already reached the user; replaying would duplicate it.
					return retry.Unrecoverable(streamErr)
				}
				return streamErr
			}
			response = accumulator.finish()
			return nil
		},
		// A custom RetryIf replaces retry-go's own check for Unrecoverable errors.
		retry.RetryIf(func(err error) bool {
			return retry.IsRecoverable(err) && isRetryableError(err)
		}),
		retry.Attempts(uint(max(retryConfig.Attempts, 1))),
		retry.Delay(time.Duration(retryConfig.InitialDelay)*time.Millisecond),
		retry.MaxDelay(time.Duration(retryConfig.MaxDelay)*time.Millisecond),
		retry.DelayType(delayType),
		retry.Context(ctx),
		retry.LastErrorOnly(true),
		retry.OnRetry(func(n uint, err error) {
			telemetry.AddEvent(ctx, "kodelet.model.retry", attribute.Int("retry.attempt", int(n)+1))
			logger.G(ctx).WithError(err).
				WithField("attempt", n+1).
				WithField("max_attempts", retryConfig.Attempts).
				Warn("retrying Google API call")
		}),
	)
	if err != nil {
		if len(attempts) > 1 {
			return nil, errors.Wrapf(err, "all %d attempts failed", len(attempts))
		}
		return nil, err
	}
	return response, nil
}

func (t *Thread) consumeStream(
	ctx context.Context,
	model string,
	contents []*genai.Content,
	config *genai.GenerateContentConfig,
	accumulator *streamAccumulator,
) error {
	for chunk, err := range t.generateStream(ctx, model, contents, config) {
		if err != nil {
			accumulator.finish()
			return err
		}
		if err := accumulator.add(chunk); err != nil {
			accumulator.finish()
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if reason := accumulator.response.finishReason; reason == "" || reason == genai.FinishReasonUnspecified {
		accumulator.finish()
		return errIncompleteStream
	}
	return nil
}

// errIncompleteStream reports a stream that closed before the turn finished.
var errIncompleteStream = errors.New("Gemini stream ended before a finish reason")

func isRetryableError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, errIncompleteStream) {
		return true
	}
	var apiErr genai.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case 408, 429, 500, 502, 503, 504:
			return true
		}
		return false
	}
	var urlErr *url.Error
	var netErr net.Error
	return errors.As(err, &urlErr) || errors.As(err, &netErr)
}

// toolExecResult holds the result of a single tool execution.
type toolExecResult struct {
	index      int
	call       toolCall
	output     tooltypes.ToolResult
	structured tooltypes.StructuredToolResult
}

// executeToolsParallel streams results as calls complete and returns them in call order.
func (t *Thread) executeToolsParallel(ctx context.Context, handler llmtypes.MessageHandler, calls []toolCall) ([]toolExecResult, error) {
	for _, call := range calls {
		handler.HandleToolUse(call.id, call.name, call.input)
	}

	results := make([]toolExecResult, len(calls))
	resultCh := make(chan toolExecResult, len(calls))
	g, gctx := errgroup.WithContext(ctx)
	for i, call := range calls {
		g.Go(func() error {
			if err := gctx.Err(); err != nil {
				return err
			}
			telemetry.AddEvent(gctx, "tool_execution_start",
				attribute.String("tool_name", call.name),
				attribute.Int("tool_index", i),
			)
			execution := base.ExecuteEnvironmentToolWithHandler(gctx, t, t.RendererRegistry, call.name, call.input, call.id, handler)
			if execution.Err != nil {
				return errors.Wrapf(execution.Err, "failed to execute tool %s", call.name)
			}
			if err := gctx.Err(); err != nil {
				return err
			}
			telemetry.AddEvent(gctx, "tool_execution_complete",
				attribute.String("tool_name", call.name),
				attribute.Int("tool_index", i),
			)
			result := toolExecResult{index: i, call: call, output: execution.Result, structured: execution.StructuredResult}
			select {
			case resultCh <- result:
			case <-gctx.Done():
				return gctx.Err()
			}
			return nil
		})
	}

	var consumer sync.WaitGroup
	consumer.Add(1)
	go func() {
		defer consumer.Done()
		for result := range resultCh {
			handler.HandleToolResult(result.call.id, result.call.name, result.output)
			results[result.index] = result
		}
	}()

	err := g.Wait()
	close(resultCh)
	consumer.Wait()
	if err != nil {
		return nil, err
	}
	return results, nil
}

func (t *Thread) processPendingSteer(ctx context.Context, handler llmtypes.MessageHandler) error {
	if t.Steering == nil {
		return nil
	}
	pendingSteer, err := t.Steering.Consume(ctx, t.ConversationID)
	if err != nil {
		return errors.Wrap(err, "failed to consume pending steer")
	}
	if len(pendingSteer) > 0 {
		logger.G(ctx).WithField("steer_count", len(pendingSteer)).Info("processing pending steer messages")
	}
	for i, steerMsg := range pendingSteer {
		if steerMsg.Content == "" {
			logger.G(ctx).WithField("message_index", i).Warn("skipping empty steer message")
			continue
		}
		t.messages = append(t.messages, t.pendingSteerContent(ctx, steerMsg))
		t.RecordUserMessageSource(ctx, steerMsg.SourceID, t.messages)
		if userHandler, ok := handler.(llmtypes.SourcedUserMessageHandler); ok {
			userHandler.HandleSourcedUserMessage(steerMsg.Content, steerMsg.Images, steerMsg.SourceID)
		} else if userHandler, ok := handler.(llmtypes.UserMessageHandler); ok {
			userHandler.HandleUserMessage(steerMsg.Content, steerMsg.Images)
		} else {
			handler.HandleText(steer.FormatPendingNotice(steerMsg.Content, len(steerMsg.Images)))
		}
	}
	return nil
}

func (t *Thread) pendingSteerContent(ctx context.Context, steerMsg steer.Message) *genai.Content {
	return t.userContent(ctx, steerMsg.Content, steerMsg.Images)
}

func (t *Thread) tools(opt llmtypes.MessageOpt) []tooltypes.Tool {
	return base.AvailableEnvironmentToolsForThread(t, opt.NoToolUse)
}

func (t *Thread) updateUsage(metadata *genai.GenerateContentResponseUsageMetadata, model string) {
	if metadata == nil {
		return
	}
	promptTokens := int(metadata.PromptTokenCount + metadata.ToolUsePromptTokenCount)
	cachedTokens := min(max(int(metadata.CachedContentTokenCount), 0), promptTokens)
	inputTokens := promptTokens - cachedTokens
	// Thinking is billed as output.
	outputTokens := int(metadata.CandidatesTokenCount + metadata.ThoughtsTokenCount)
	pricing := modelPricing(t.Config, model, time.Now()).ForPromptTokens(promptTokens)
	inputCost := float64(inputTokens) * pricing.Input
	cacheReadCost := float64(cachedTokens) * pricing.CachedInput
	outputCost := float64(outputTokens) * pricing.Output

	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.Usage.InputTokens += inputTokens
	t.Usage.OutputTokens += outputTokens
	t.Usage.CacheReadInputTokens += cachedTokens
	t.Usage.InputCost += inputCost
	t.Usage.CacheReadCost += cacheReadCost
	t.Usage.OutputCost += outputCost

	// Per-response increments; cached input is reported separately.
	ctx := context.Background()
	telemetry.RecordTokenUsage(ctx, ProviderName, model, "input", int64(inputTokens))
	telemetry.RecordTokenUsage(ctx, ProviderName, model, "output", int64(outputTokens))
	telemetry.RecordTokenUsage(ctx, ProviderName, model, "cache_read", int64(cachedTokens))
	telemetry.RecordCost(ctx, ProviderName, model, inputCost+cacheReadCost+outputCost)

	// Gemini input and output share one context budget.
	t.Usage.CurrentContextWindow = promptTokens + outputTokens
	t.Usage.MaxContextWindow = pricing.ContextWindow
}

func (t *Thread) runUtilityPrompt(ctx context.Context, prompt string, useWeakModel bool) (string, error) {
	return base.RunUtilityPrompt(ctx,
		func() (*Thread, error) {
			return newThread(t.GetConfig(), t.platform, t.generateStream), nil
		},
		func(helper *Thread) {
			helper.messages = append([]*genai.Content(nil), t.messages...)
		},
		prompt,
		useWeakModel,
	)
}

// SwapContext replaces the conversation history with a summary message.
func (t *Thread) SwapContext(_ context.Context, summary string) error {
	t.Mu.Lock()
	defer t.Mu.Unlock()

	raw, err := marshalMessages(t.messages)
	if err != nil {
		return errors.Wrap(err, "failed to archive context")
	}
	if err := t.ArchiveCompactionLocked(raw, 1, "summary", summary); err != nil {
		return err
	}
	t.messages = []*genai.Content{genai.NewContentFromText(summary, genai.RoleUser)}
	t.FinalizeSwapContextLocked(summary)
	return nil
}

// CompactContext summarizes the conversation and replaces its history.
func (t *Thread) CompactContext(ctx context.Context) error {
	if len(t.messages) == 0 {
		return nil
	}
	return base.CompactContextWithSummary(ctx, t.runUtilityPrompt, t.SwapContext)
}

// GetMessages returns the current messages in the thread.
func (t *Thread) GetMessages() ([]llmtypes.Message, error) {
	result := make([]llmtypes.Message, 0, len(t.messages))
	for _, content := range t.messages {
		if content == nil {
			continue
		}
		role := displayRole(content.Role)
		for _, part := range content.Parts {
			switch {
			case part == nil || part.Thought:
			case part.FunctionCall != nil:
				result = append(result, llmtypes.Message{
					Role:    role,
					Content: functionCallArguments(part.FunctionCall),
				})
			case part.FunctionResponse != nil:
				result = append(result, llmtypes.Message{
					Role:    "assistant",
					Content: functionResponseText(part.FunctionResponse),
				})
			case part.Text != "":
				result = append(result, llmtypes.Message{Role: role, Content: part.Text})
			}
		}
	}
	return result, nil
}

func displayRole(role string) string {
	if role == genai.RoleModel {
		return "assistant"
	}
	return "user"
}
