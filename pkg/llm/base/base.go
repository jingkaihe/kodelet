// Package base provides shared functionality for LLM thread implementations.
// It contains common fields, methods, and constants used across all LLM providers
// (Anthropic, OpenAI, and Google) to reduce code duplication.
package base

import (
	"context"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/steer"
	"github.com/jingkaihe/kodelet/pkg/telemetry"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// errConversationStorageUnavailable reports a thread created without a
// conversation store, which therefore cannot be persisted.
var errConversationStorageUnavailable = errors.New("conversation storage is unavailable")

// Constants for image processing (shared across all providers)
const (
	MaxImageFileSize = 5 * 1024 * 1024 // 5MB limit
	MaxImageCount    = 10              // Maximum 10 images per message
)

// ConversationStore is an alias for the conversations.ConversationStore interface
// to avoid direct dependency on the conversations package in provider implementations.
type ConversationStore = conversations.ConversationStore

// Storage is the persistence a thread uses. Its stores share the process's
// database handle, which the caller owns. A thread without Conversations
// cannot be persisted, and one without Steering ignores queued steering.
type Storage struct {
	Conversations ConversationStore
	Steering      *steer.Store
}

// LoadConversationFunc is a callback function type for provider-specific conversation loading.
// This is called by EnablePersistence when persistence is enabled and a store is available.
type LoadConversationFunc func(ctx context.Context) error

// Thread contains shared fields that are common across all LLM provider implementations.
// Provider-specific Thread structs should embed this struct to inherit common functionality.
type Thread struct {
	Config            llmtypes.Config                           // LLM configuration
	State             tooltypes.State                           // Tool execution state
	Environment       agentenv.Environment                      // Run-scoped agent environment
	Usage             *llmtypes.Usage                           // Token usage tracking
	ConversationID    string                                    // Unique conversation identifier
	Persisted         bool                                      // Whether conversation is being persisted
	Metadata          map[string]any                            // Additional provider-neutral conversation metadata
	Store             ConversationStore                         // Conversation persistence store
	Steering          *steer.Store                              // Steering queue for this conversation
	ToolResults       map[string]tooltypes.StructuredToolResult // Maps tool_call_id to structured result
	CompactionHistory *convtypes.CompactionHistory              // Display archive; never included in inference input
	RendererRegistry  *renderers.RendererRegistry               // CLI renderer registry for structured tool results
	LoadConversation  LoadConversationFunc                      // Provider-specific callback for loading conversations

	Mu             sync.Mutex // Mutex for thread-safe operations on usage and tool results
	ConversationMu sync.Mutex // Mutex for conversation-related operations

	// Unsaved tool result changes by version; guarded by Mu.
	toolResultChanges map[string]uint64
	toolResultVersion uint64

	conversationForkBlocks atomic.Int32
	codeModeHiddenWarned   atomic.Bool
}

// claimCodeModeHiddenWarning reports whether this thread has yet to warn that
// code_mode only hid every tool, and records that it now has.
func (t *Thread) claimCodeModeHiddenWarning() bool {
	return t.codeModeHiddenWarned.CompareAndSwap(false, true)
}

// BlockConversationFork prevents live conversation forks until the returned
// release function is called. Nested callers are reference-counted.
func (t *Thread) BlockConversationFork() func() {
	t.conversationForkBlocks.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			t.conversationForkBlocks.Add(-1)
		})
	}
}

// ConversationForkBlocked reports whether the current operation forbids
// persisting an isolated conversation fork.
func (t *Thread) ConversationForkBlocked() bool {
	return t.conversationForkBlocks.Load() > 0
}

// NewThread creates a new Thread with initialized fields.
// This constructor should be called by provider-specific constructors.
func NewThread(
	config llmtypes.Config,
	conversationID string,
) *Thread {
	return &Thread{
		Config:           config,
		ConversationID:   conversationID,
		Persisted:        false,
		Metadata:         make(map[string]any),
		Usage:            &llmtypes.Usage{},
		ToolResults:      make(map[string]tooltypes.StructuredToolResult),
		RendererRegistry: renderers.NewRendererRegistry(),
	}
}

// SetMetadataValue stores a provider-neutral conversation metadata value.
// This method is thread-safe and uses mutex locking.
func (t *Thread) SetMetadataValue(key string, value any) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Metadata == nil {
		t.Metadata = make(map[string]any)
	}
	t.Metadata[key] = value
}

// GetMetadata returns a copy of provider-neutral conversation metadata.
// This method is thread-safe and uses mutex locking.
func (t *Thread) GetMetadata() map[string]any {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Metadata == nil {
		return make(map[string]any)
	}
	return maps.Clone(t.Metadata)
}

// SetMetadata replaces provider-neutral conversation metadata with a copy of metadata.
// This method is thread-safe and uses mutex locking.
func (t *Thread) SetMetadata(metadata map[string]any) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if metadata == nil {
		t.Metadata = make(map[string]any)
		return
	}
	t.Metadata = maps.Clone(metadata)
}

// SetState sets the state for the thread
func (t *Thread) SetState(s tooltypes.State) {
	t.State = s
	runtime, _ := t.Config.Extensions.(*extensions.Runtime)
	t.Environment = agentenv.NewLocalEnvironmentFromState(s, runtime)
}

// GetState returns the current state of the thread
func (t *Thread) GetState() tooltypes.State {
	return t.State
}

// SetEnvironment replaces the run-scoped agent environment used by provider loops.
func (t *Thread) SetEnvironment(environment agentenv.Environment) {
	t.Environment = environment
	t.State = nil
}

// GetEnvironment returns the run-scoped agent environment used by provider loops.
func (t *Thread) GetEnvironment() agentenv.Environment {
	return t.Environment
}

// SetEnvironmentState updates the compatibility state without replacing the environment.
func (t *Thread) SetEnvironmentState(state tooltypes.State) {
	t.State = state
}

// GetConfig returns the configuration of the thread
func (t *Thread) GetConfig() llmtypes.Config {
	return t.Config
}

// SetCommandConfig applies command routing results without replacing provider
// clients or changing the admitted model policy.
func (t *Thread) SetCommandConfig(config llmtypes.Config) {
	t.Config.RecipeName = config.RecipeName
	t.Config.AllowedTools = append([]string(nil), config.AllowedTools...)
	t.Config.RecipeToolRestriction = config.RecipeToolRestriction
}

// ApplyEnvironmentConfig applies runner-owned, non-secret configuration pinned at run.open.
func (t *Thread) ApplyEnvironmentConfig(config agentenv.EnvironmentConfig) {
	if config.Options != nil {
		t.Config.ExecutionOptions = config.Options.Clone()
	}
	t.Config.WorkingDirectory = t.Environment.Manifest().WorkingDirectory
	t.Config.ToolMode = config.ToolMode
	t.Config.CodeMode = config.CodeMode
	t.Config.EnableFSSearchTools = config.EnableFSSearchTools
	t.Config.Sysprompt = config.SystemPromptPath
	t.Config.SyspromptContent = config.SystemPromptContent
	t.Config.SyspromptInline = config.SystemPromptPath != "" || config.SystemPromptContent != ""
	t.Config.SyspromptArgs = maps.Clone(config.SystemPromptArgs)
	t.Config.SystemInformation = config.SystemInformation.Clone()
}

// GetConversationID returns the current conversation ID
func (t *Thread) GetConversationID() string {
	return t.ConversationID
}

// SetConversationID sets the conversation ID.
func (t *Thread) SetConversationID(id string) {
	t.ConversationID = id
}

// IsPersisted returns whether this thread is being persisted
func (t *Thread) IsPersisted() bool {
	return t.Persisted
}

// SetStorage sets the stores the thread persists to and reads steering from.
// Callers set it once, before enabling persistence.
func (t *Thread) SetStorage(storage Storage) {
	t.ConversationMu.Lock()
	defer t.ConversationMu.Unlock()
	t.Store = storage.Conversations
	t.Steering = storage.Steering
}

// EnablePersistence enables or disables conversation persistence.
// When enabling persistence, it calls the LoadConversation callback to load
// any existing conversation from the store set by SetStorage.
//
// If the thread has no conversation store or loading fails, persistence is disabled and the error is returned.
// A missing conversation is normal for a new thread. Disabling persistence cannot fail.
// The LoadConversation callback must be set by the provider before calling this method
// if provider-specific conversation loading is needed.
// This method is thread-safe and uses mutex locking.
func (t *Thread) EnablePersistence(ctx context.Context, enabled bool) error {
	t.ConversationMu.Lock()
	defer t.ConversationMu.Unlock()

	t.Persisted = enabled

	if enabled && t.Store == nil {
		t.Persisted = false
		return errConversationStorageUnavailable
	}

	// If enabling persistence and there's an existing conversation ID,
	// try to load it from the store using the provider-specific callback
	if enabled && t.Store != nil && t.LoadConversation != nil {
		if err := t.LoadConversation(ctx); err != nil && !errors.Is(err, convtypes.ErrConversationNotFound) {
			t.Persisted = false
			return errors.Wrapf(err, "failed to load conversation %s", t.ConversationID)
		}
		// Local consumers can load a saved thread without going through chat
		// admission. Enforce its ceiling before opening their environment too.
		session, err := convtypes.SessionFromMetadata(t.GetMetadata())
		if err != nil {
			t.Persisted = false
			return err
		}
		if tools := session.ToolRestrictions(); tools != nil {
			restricted, err := llmtypes.ApplyEnvironmentOptions(t.Config, tools)
			if err != nil {
				t.Persisted = false
				return err
			}
			// Leave model, turn and other execution options untouched.
			options := t.Config.ExecutionOptions.Clone()
			if options == nil {
				options = &llmtypes.ExecutionOptions{}
			}
			options.NoTools = restricted.ExecutionOptions.NoTools
			options.AllowedTools = restricted.ExecutionOptions.AllowedTools
			t.Config.ExecutionOptions = options
		}
	}
	return nil
}

// SavePendingUserMessage checkpoints admitted input using provider-specific state isolation.
// snapshot must prepare isolated state and return the append context and a restore function.
// The caller owns the thread and any provider-specific operation lock throughout the call.
func (t *Thread) SavePendingUserMessage(
	ctx context.Context,
	provider llmtypes.Thread,
	snapshot func(context.Context) (context.Context, func()),
	message string,
	images ...string,
) error {
	if !t.Persisted || t.Store == nil {
		return errors.New("conversation persistence is unavailable")
	}
	ctx, restore := snapshot(ctx)
	defer restore()
	provider.AddUserMessage(ctx, message, images...)
	return provider.SaveConversation(ctx)
}

// ForkConversation persists a provider's live snapshot with shared fork lineage options.
// The provider snapshot retains responsibility for availability checks and locking.
func (t *Thread) ForkConversation(ctx context.Context, snapshot func(context.Context) (convtypes.ConversationRecord, error)) (string, error) {
	record, err := snapshot(ctx)
	if err != nil {
		return "", err
	}
	forkOptions := convtypes.ConversationForkOptions{
		Mode:    convtypes.ConversationForkModeLiveSnapshot,
		AsChild: convtypes.ConversationForkAsChildFromContext(ctx),
	}
	if initiator, ok := convtypes.ConversationForkInitiatorFromContext(ctx); ok {
		forkOptions.Initiator = &initiator
	}
	forked, err := conversations.PersistConversationFork(ctx, t.Store, record, forkOptions)
	if err != nil {
		return "", err
	}
	return forked.ID, nil
}

// PrepareUtilityMode configures a thread for internal utility calls such as summary generation.
// Utility mode disables persistence and uses an explicit workspace-free environment.
func (t *Thread) PrepareUtilityMode(ctx context.Context) {
	_ = t.EnablePersistence(ctx, false)
	t.Config.Extensions = nil
	// A seeded helper may reference its parent's environment or state. Neither
	// mutate nor close those resources: only the parent owns their lifetime.
	t.SetEnvironment(&agentenv.UtilityEnvironment{})
}

// SetExtensions updates the turn-scoped extension runtime used by tool execution.
func (t *Thread) SetExtensions(runtime any) {
	t.ConversationMu.Lock()
	defer t.ConversationMu.Unlock()
	t.Config.Extensions = runtime
	if setter, ok := t.Environment.(agentenv.ExtensionSetter); ok {
		setter.SetExtensions(runtime)
	}
}

// ResetContextStateLocked resets inference-only shared state after compaction.
// Caller must hold t.Mu.
func (t *Thread) ResetContextStateLocked() {
	// Structured results belong to the complete transcript. Keep them available
	// for archived tool calls, attachment references, and conversation forks.
	if t.Usage != nil {
		t.Usage.ContextBreakdown = nil
		t.Usage.ContextThinkingByResponse = nil
	}
}

// FinalizeSwapContextLocked resets shared state after provider-specific context replacement.
// Caller must hold t.Mu.
func (t *Thread) FinalizeSwapContextLocked(summary string) {
	t.ResetContextStateLocked()

	// Heuristic estimation of context window size based on summary length.
	t.EstimateContextWindowFromMessage(summary)
}

// GetUsage returns the current token usage for the thread.
// This method is thread-safe and uses mutex locking.
func (t *Thread) GetUsage() llmtypes.Usage {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Usage == nil {
		return llmtypes.Usage{}
	}
	usage := *t.Usage
	usage.ContextBreakdown = cloneContextBreakdown(usage.ContextBreakdown)
	usage.ContextThinkingByResponse = maps.Clone(usage.ContextThinkingByResponse)
	return usage
}

// AggregateSubagentUsage aggregates usage from a subagent into this thread's usage.
// This aggregates token counts and costs but NOT context window metrics
// (CurrentContextWindow and MaxContextWindow remain unchanged to avoid premature auto-compact).
// This method is thread-safe and uses mutex locking.
func (t *Thread) AggregateSubagentUsage(usage llmtypes.Usage) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Usage == nil {
		t.Usage = &llmtypes.Usage{}
	}
	t.Usage.InputTokens += usage.InputTokens
	t.Usage.OutputTokens += usage.OutputTokens
	t.Usage.CacheCreationInputTokens += usage.CacheCreationInputTokens
	t.Usage.CacheReadInputTokens += usage.CacheReadInputTokens
	t.Usage.InputCost += usage.InputCost
	t.Usage.OutputCost += usage.OutputCost
	t.Usage.CacheCreationCost += usage.CacheCreationCost
	t.Usage.CacheReadCost += usage.CacheReadCost
	// Note: CurrentContextWindow and MaxContextWindow are intentionally NOT aggregated
	// to keep context window tracking isolated per thread for accurate auto-compact decisions
}

// SetStructuredToolResult stores the structured result for a tool call.
// This method is thread-safe and uses mutex locking.
// Machine-readable Data is runner-local code-mode input, never conversation
// history, so it is dropped regardless of which environment ran the tool.
func (t *Thread) SetStructuredToolResult(toolCallID string, result tooltypes.StructuredToolResult) {
	result.Data = nil
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.ToolResults == nil {
		t.ToolResults = make(map[string]tooltypes.StructuredToolResult)
	}
	t.ToolResults[toolCallID] = result
	t.markToolResultChangedLocked(toolCallID)
}

func (t *Thread) markToolResultChangedLocked(toolCallID string) {
	if t.toolResultChanges == nil {
		t.toolResultChanges = make(map[string]uint64)
	}
	t.toolResultVersion++
	t.toolResultChanges[toolCallID] = t.toolResultVersion
}

// ToolResultChanges identifies results changed before a save began.
type ToolResultChanges struct {
	IDs     map[string]struct{}
	version uint64
}

// PendingToolResultChanges captures unsaved changes; take it before copying results.
func (t *Thread) PendingToolResultChanges() ToolResultChanges {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return t.PendingToolResultChangesLocked()
}

// PendingToolResultChangesLocked is PendingToolResultChanges for callers holding Mu.
func (t *Thread) PendingToolResultChangesLocked() ToolResultChanges {
	ids := make(map[string]struct{}, len(t.toolResultChanges))
	for id := range t.toolResultChanges {
		ids[id] = struct{}{}
	}
	return ToolResultChanges{IDs: ids, version: t.toolResultVersion}
}

// ForgetToolResultChanges drops the changes a successful save included.
func (t *Thread) ForgetToolResultChanges(changes ToolResultChanges) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	for id, version := range t.toolResultChanges {
		if version <= changes.version {
			delete(t.toolResultChanges, id)
		}
	}
}

// GetStructuredToolResults returns a copy of all structured tool results.
// This method is thread-safe and uses mutex locking.
// A copy is returned to avoid race conditions.
func (t *Thread) GetStructuredToolResults() map[string]tooltypes.StructuredToolResult {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.ToolResults == nil {
		return make(map[string]tooltypes.StructuredToolResult)
	}
	result := make(map[string]tooltypes.StructuredToolResult)
	maps.Copy(result, t.ToolResults)
	return result
}

// SetStructuredToolResults replaces all structured tool results with the provided map.
// This method is thread-safe and uses mutex locking.
// A copy of the input map is made to avoid external modifications.
// All results are marked changed.
func (t *Thread) SetStructuredToolResults(results map[string]tooltypes.StructuredToolResult) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.ReplaceStructuredToolResultsLocked(results, false)
}

// ResetStructuredToolResults replaces results with a stored snapshot; nothing is left to save.
func (t *Thread) ResetStructuredToolResults(results map[string]tooltypes.StructuredToolResult) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.ReplaceStructuredToolResultsLocked(results, true)
}

// ReplaceStructuredToolResultsLocked replaces results for callers holding Mu; stored skips marking them changed.
func (t *Thread) ReplaceStructuredToolResultsLocked(results map[string]tooltypes.StructuredToolResult, stored bool) {
	t.ToolResults = make(map[string]tooltypes.StructuredToolResult, len(results))
	maps.Copy(t.ToolResults, results)
	if stored {
		t.toolResultChanges = nil
		return
	}
	for id := range t.ToolResults {
		t.markToolResultChangedLocked(id)
	}
}

// ShouldAutoCompact checks if auto-compact should be triggered based on context window utilization.
// Returns true if the current context window utilization ratio >= compactRatio.
// Returns false if compactRatio is invalid (<= 0 or > 1) or MaxContextWindow is 0.
func (t *Thread) ShouldAutoCompact(compactRatio float64) bool {
	if compactRatio <= 0.0 || compactRatio > 1.0 {
		return false
	}

	usage := t.GetUsage()
	if usage.MaxContextWindow == 0 {
		return false
	}

	utilizationRatio := float64(usage.CurrentContextWindow) / float64(usage.MaxContextWindow)
	return utilizationRatio >= compactRatio
}

// CompactRatioOrDefault resolves the auto-compact threshold for a message.
// A zero option value means "use the thread/configured default", not "disable".
func (t *Thread) CompactRatioOrDefault(optionRatio float64) float64 {
	if optionRatio > 0.0 {
		return optionRatio
	}
	if t != nil && t.Config.CompactRatio > 0.0 {
		return t.Config.CompactRatio
	}
	return llmtypes.DefaultCompactRatio
}

// TryAutoCompact triggers context compaction when auto-compact conditions are met.
// compactFn should perform provider-specific compaction logic.
func (t *Thread) TryAutoCompact(
	ctx context.Context,
	compactRatio float64,
	compactFn func(context.Context) error,
) {
	if compactFn == nil {
		return
	}

	if !t.ShouldAutoCompact(compactRatio) {
		return
	}

	usage := t.GetUsage()
	utilization := 0.0
	if usage.MaxContextWindow > 0 {
		utilization = float64(usage.CurrentContextWindow) / float64(usage.MaxContextWindow)
	}
	logger.G(ctx).WithField("context_utilization", utilization).Info("triggering auto-compact")

	if err := compactFn(ctx); err != nil {
		logger.G(ctx).WithError(err).Error("failed to auto-compact context")
	} else {
		logger.G(ctx).Info("auto-compact completed successfully")
	}
}

// EstimateContextWindowFromMessage estimates the context window size based on message content.
// This is useful after compaction to provide an approximate context size before the next API call.
// Uses a rough estimate of ~4 characters per token.
// This method is thread-safe and uses mutex locking.
func (t *Thread) EstimateContextWindowFromMessage(msg string) {
	if t.Usage == nil {
		return
	}
	// Estimate tokens from message content (rough: ~4 chars per token)
	estimatedTokens := max(len(msg)/4, 100)

	t.Usage.CurrentContextWindow = estimatedTokens
}

// CreateMessageSpan creates a new tracing span for LLM message processing.
// It includes common attributes shared across all providers and allows for additional
// provider-specific attributes to be passed in.
//
// Common attributes included:
//   - model, max_tokens, weak_model_max_tokens
//   - conversation_id, is_persisted, message_length, use_weak_model
//
// Provider-specific attributes (passed via extraAttributes):
//   - Anthropic: thinking_budget_tokens, prompt_cache
//   - OpenAI: reasoning_effort, platform
//   - Google: backend
func (t *Thread) CreateMessageSpan(
	ctx context.Context,
	tracer trace.Tracer,
	message string,
	opt llmtypes.MessageOpt,
	extraAttributes ...attribute.KeyValue,
) (context.Context, trace.Span) {
	attributes := []attribute.KeyValue{
		attribute.String("gen_ai.operation.name", "invoke_agent"),
		attribute.String("gen_ai.agent.name", "kodelet"),
		attribute.String("gen_ai.conversation.id", t.ConversationID),
		attribute.String("model", t.Config.Model),
		attribute.Int("max_tokens", t.Config.MaxTokens),
		attribute.Int("weak_model_max_tokens", t.Config.WeakModelMaxTokens),
		attribute.Bool("use_weak_model", opt.UseWeakModel),
		attribute.String("conversation_id", t.ConversationID),
		attribute.Bool("is_persisted", t.Persisted),
		attribute.Int("message_length", len(message)),
	}

	attributes = append(attributes, extraAttributes...)

	return tracer.Start(ctx, "invoke_agent kodelet", trace.WithAttributes(attributes...))
}

// StartModelSpan describes one logical provider call, including streaming and retries.
// Callers must keep tool execution on the original context, outside this span.
func (t *Thread) StartModelSpan(ctx context.Context, provider, model string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	started := time.Now()
	attributes := []attribute.KeyValue{
		attribute.String("gen_ai.operation.name", "chat"),
		attribute.String("gen_ai.provider.name", provider),
		attribute.String("gen_ai.request.model", model),
		attribute.String("gen_ai.conversation.id", t.ConversationID),
	}
	attributes = append(attributes, attrs...)
	ctx, span := telemetry.Tracer("kodelet.llm").Start(ctx, "chat "+model,
		trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attributes...))
	return ctx, &modelCallSpan{
		Span:     span,
		ctx:      ctx,
		provider: provider,
		model:    model,
		started:  started,
	}
}

// Keep call timing outside the tracing SDK so disabled or sampled-out spans
// still produce metrics. Embedding preserves the existing trace.Span API.
type modelCallSpan struct {
	trace.Span
	ctx      context.Context
	provider string
	model    string
	started  time.Time
	finished atomic.Bool
}

// FinishModelSpan records the logical call outcome and ends its span exactly once.
func FinishModelSpan(span trace.Span, err error) {
	if call, ok := span.(*modelCallSpan); ok {
		if !call.finished.CompareAndSwap(false, true) {
			return
		}
		telemetry.RecordModelCall(call.ctx, call.provider, call.model, time.Since(call.started), err)
	}
	if err != nil {
		telemetry.RecordSpanError(span, err)
	} else {
		span.SetStatus(codes.Ok, "")
	}
	span.End()
}

// FinalizeMessageSpan records final metrics and status to the span before ending it.
// It includes common usage attributes and allows for additional provider-specific attributes.
//
// Common attributes included:
//   - tokens.input, tokens.output, cost.total
//   - context_window.current, context_window.max
//
// Provider-specific attributes (passed via extraAttributes):
//   - Anthropic: tokens.cache_creation, tokens.cache_read
//   - Google: tokens.cache_read
func (t *Thread) FinalizeMessageSpan(span trace.Span, err error, extraAttributes ...attribute.KeyValue) {
	usage := t.GetUsage()
	attributes := []attribute.KeyValue{
		attribute.Int("tokens.input", usage.InputTokens),
		attribute.Int("tokens.output", usage.OutputTokens),
		attribute.Float64("cost.total", usage.TotalCost()),
		attribute.Int("context_window.current", usage.CurrentContextWindow),
		attribute.Int("context_window.max", usage.MaxContextWindow),
	}

	attributes = append(attributes, extraAttributes...)
	span.SetAttributes(attributes...)

	if err != nil {
		telemetry.RecordSpanError(span, err)
	} else {
		span.SetStatus(codes.Ok, "")
		span.AddEvent("message_processing_completed")
	}
	span.End()
}
