package extensions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/logger"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

const (
	// EventSessionStart is dispatched when the extension runtime starts.
	EventSessionStart = "session.start"
	// EventResourcesDiscover is dispatched before extension resources are finalized.
	EventResourcesDiscover = "resources.discover"
	// EventUserMessage is dispatched after a user prompt is received and before it is added to the conversation.
	EventUserMessage = "user.message"
	// EventAgentInit is dispatched after a system prompt is built and before a model request.
	EventAgentInit = "agent.init"
	// EventAgentStart is dispatched when an agent loop starts.
	EventAgentStart = "agent.start"
	// EventTurnStart is dispatched before each model turn.
	EventTurnStart = "turn.start"
	// EventToolCall is dispatched before a tool executes.
	EventToolCall = "tool.call"
	// EventToolUpdate is dispatched for transient tool result snapshots while a tool runs.
	EventToolUpdate = "tool.update"
	// EventToolResult is dispatched after a tool executes and before it is rendered/stored.
	EventToolResult = "tool.result"
	// EventTurnEnd is dispatched after each completed iteration and its tool results, even without text.
	EventTurnEnd = "turn.end"
	// EventAgentEnd is dispatched when an agent loop completes and may request continuation.
	EventAgentEnd = "agent.end"
	// EventAgentFinished is dispatched once per started run on a handled exit.
	EventAgentFinished = "agent.finished"
	// EventSessionEnd is dispatched when the extension runtime shuts down.
	EventSessionEnd = "session.end"
)

const agentFinishedHandlerTimeout = 30 * time.Second

// ToolCallDecision is the result of dispatching a tool.call event.
type ToolCallDecision struct {
	Blocked bool
	Reason  string
	Input   string
}

type eventHandler struct {
	process *Process
	sub     Subscription
	order   int
}

// UserMessageDecision is the result of dispatching a user.message event.
type UserMessageDecision struct {
	Blocked bool
	Reason  string
	Message string
}

type userMessagePayload struct {
	Message string `json:"message"`
}

type sessionStartPayload struct{}

type resourcesDiscoverPayload struct{}

type agentInitPayload struct {
	SystemPrompt string   `json:"systemPrompt"`
	AllowedTools []string `json:"allowedTools"`
}

type agentStartPayload struct{}

type turnStartPayload struct {
	TurnNumber int `json:"turnNumber"`
}

type turnEndPayload struct {
	Response   string `json:"response"`
	TurnNumber int    `json:"turnNumber"`
}

type agentEndPayload struct {
	Messages []llmtypes.Message `json:"messages"`
}

type sessionEndPayload struct{}

type toolCallPayload struct {
	Tool toolCallPayloadTool `json:"tool"`
}

type toolCallPayloadTool struct {
	Name   string          `json:"name"`
	CallID string          `json:"callId"`
	Input  json.RawMessage `json:"input"`
}

type toolResultPayload struct {
	Tool toolResultPayloadTool `json:"tool"`
}

type toolResultPayloadTool struct {
	Name   string                         `json:"name"`
	CallID string                         `json:"callId"`
	Input  json.RawMessage                `json:"input"`
	Output tooltypes.StructuredToolResult `json:"output"`
}

// DispatchSessionStart runs session.start subscriptions.
func (r *Runtime) DispatchSessionStart(ctx context.Context, callContext ExtensionCallContext) {
	r.dispatchObservationalEvent(ctx, EventSessionStart, sessionStartPayload{}, callContext)
}

// DispatchResourcesDiscover runs resources.discover subscriptions.
func (r *Runtime) DispatchResourcesDiscover(ctx context.Context, callContext ExtensionCallContext) {
	r.dispatchObservationalEvent(ctx, EventResourcesDiscover, resourcesDiscoverPayload{}, callContext)
}

// DispatchUserMessage runs user.message subscriptions sequentially.
func (r *Runtime) DispatchUserMessage(ctx context.Context, callContext ExtensionCallContext, message string) UserMessageDecision {
	decision := UserMessageDecision{Message: message}
	if r == nil {
		return decision
	}

	currentMessage := message
	for _, handler := range r.eventHandlers(EventUserMessage) {
		result, err := r.dispatchEventToHandler(ctx, handler, EventUserMessage, userMessagePayload{Message: currentMessage}, callContext)
		if err != nil {
			logger.G(ctx).WithError(err).WithField("extension", handler.process.Extension.ID).Warn("extension user.message handler failed")
			continue
		}
		if result == nil {
			continue
		}
		if result.Block != nil {
			decision.Blocked = true
			decision.Reason = result.Block.Reason
			decision.Message = currentMessage
			return decision
		}
		if result.Message != nil {
			currentMessage = *result.Message
		}
	}

	decision.Message = currentMessage
	return decision
}

// DispatchAgentInit runs agent.init subscriptions and applies system prompt patches.
func (r *Runtime) DispatchAgentInit(ctx context.Context, callContext ExtensionCallContext, systemPrompt string) string {
	result := r.DispatchAgentInitDecision(ctx, callContext, systemPrompt, nil)
	return result.SystemPrompt
}

// AgentInitDecision is the result of dispatching agent.init handlers.
type AgentInitDecision struct {
	SystemPrompt  string
	AllowedTools  []string
	ToolsModified bool
}

// DispatchAgentInitDecision runs agent.init subscriptions and applies system prompt and tool-list patches.
func (r *Runtime) DispatchAgentInitDecision(ctx context.Context, callContext ExtensionCallContext, systemPrompt string, allowedTools []string) AgentInitDecision {
	decision := AgentInitDecision{SystemPrompt: systemPrompt, AllowedTools: slices.Clone(allowedTools)}
	if r == nil {
		return decision
	}

	for _, handler := range r.eventHandlers(EventAgentInit) {
		result, err := r.dispatchEventToHandler(ctx, handler, EventAgentInit, agentInitPayload{
			SystemPrompt: decision.SystemPrompt,
			AllowedTools: append([]string{}, decision.AllowedTools...),
		}, callContext)
		if err != nil {
			logger.G(ctx).WithError(err).WithField("extension", handler.process.Extension.ID).Warn("extension agent.init handler failed")
			continue
		}
		if result == nil {
			continue
		}
		if result.SystemPrompt != nil {
			decision.SystemPrompt = applySystemPromptPatch(decision.SystemPrompt, result.SystemPrompt)
		}
		if result.Tools != nil {
			decision.AllowedTools = applyToolListPatch(decision.AllowedTools, result.Tools)
			decision.ToolsModified = true
		}
	}

	return decision
}

// DispatchAgentStart runs agent.start subscriptions.
func (r *Runtime) DispatchAgentStart(ctx context.Context, callContext ExtensionCallContext) {
	r.dispatchObservationalEvent(ctx, EventAgentStart, agentStartPayload{}, callContext)
}

// DispatchTurnStart runs turn.start subscriptions.
func (r *Runtime) DispatchTurnStart(ctx context.Context, callContext ExtensionCallContext, turnNumber int) {
	r.dispatchObservationalEvent(ctx, EventTurnStart, turnStartPayload{TurnNumber: turnNumber}, callContext)
}

// DispatchToolCall runs tool.call subscriptions sequentially.
func (r *Runtime) DispatchToolCall(ctx context.Context, callContext ExtensionCallContext, toolName, toolInput, toolCallID string) ToolCallDecision {
	decision := ToolCallDecision{Input: toolInput}
	if r == nil {
		return decision
	}

	currentInput := json.RawMessage(toolInput)
	for _, handler := range r.eventHandlers(EventToolCall) {
		payload := toolCallPayload{Tool: toolCallPayloadTool{Name: toolName, CallID: toolCallID, Input: currentInput}}
		result, err := r.dispatchEventToHandler(ctx, handler, EventToolCall, payload, callContext)
		if err != nil {
			logger.G(ctx).WithError(err).WithField("extension", handler.process.Extension.ID).Warn("extension tool.call handler failed")
			if strictToolPolicy(ctx) {
				return ToolCallDecision{Input: string(currentInput), Blocked: true, Reason: "tool.call policy failed; execution was not started"}
			}
			continue
		}
		if result == nil {
			continue
		}
		if result.Block != nil {
			decision.Blocked = true
			decision.Reason = result.Block.Reason
			decision.Input = string(currentInput)
			return decision
		}
		if len(result.Input) > 0 {
			currentInput = result.Input
		}
	}

	decision.Input = string(currentInput)
	return decision
}

// DispatchToolUpdate runs tool.update subscriptions sequentially. The accepted
// result is false when a subscribed sanitizer fails, so callers can drop the
// transient snapshot instead of exposing unsanitized output.
func (r *Runtime) DispatchToolUpdate(ctx context.Context, callContext ExtensionCallContext, toolName, toolInput, toolCallID string, output tooltypes.StructuredToolResult) (tooltypes.StructuredToolResult, bool, bool) {
	return r.dispatchToolOutput(ctx, EventToolUpdate, callContext, toolName, toolInput, toolCallID, output, true)
}

type strictToolPolicyKey struct{}

// ContextWithStrictToolPolicy makes code-mode execution fail closed when a
// call/result hook fails. The flag is host-owned and cannot be set by JS input.
func ContextWithStrictToolPolicy(ctx context.Context) context.Context {
	return context.WithValue(ctx, strictToolPolicyKey{}, true)
}

func strictToolPolicy(ctx context.Context) bool {
	strict, _ := ctx.Value(strictToolPolicyKey{}).(bool)
	return strict
}

// DispatchToolResult runs tool.result subscriptions sequentially.
func (r *Runtime) DispatchToolResult(ctx context.Context, callContext ExtensionCallContext, toolName, toolInput, toolCallID string, output tooltypes.StructuredToolResult) (tooltypes.StructuredToolResult, bool) {
	result, modified, accepted := r.dispatchToolOutput(ctx, EventToolResult, callContext, toolName, toolInput, toolCallID, output, strictToolPolicy(ctx))
	if !accepted {
		// Do not expose either the raw body or a possibly incomplete redaction.
		return tooltypes.StructuredToolResult{
			ToolName: toolName, Success: false, Timestamp: output.Timestamp,
			Error: "tool.result policy failed; output was withheld (the tool may have had side effects)",
		}, true
	}
	return result, modified
}

func (r *Runtime) dispatchToolOutput(ctx context.Context, eventName string, callContext ExtensionCallContext, toolName, toolInput, toolCallID string, output tooltypes.StructuredToolResult, failClosed bool) (tooltypes.StructuredToolResult, bool, bool) {
	if r == nil {
		return output, false, true
	}

	currentOutput := output
	modifiedOutput := false
	input := json.RawMessage(toolInput)
	for _, handler := range r.toolOutputEventHandlers(eventName, output) {
		// Registrations are host-bound, not part of the mutable hook payload.
		payload := toolResultPayload{Tool: toolResultPayloadTool{
			Name: toolName, CallID: toolCallID, Input: input, Output: currentOutput.WithoutToolCards(),
		}}
		result, err := r.dispatchEventToHandler(ctx, handler, eventName, payload, callContext)
		if err != nil {
			logger.G(ctx).WithError(err).WithField("extension", handler.process.Extension.ID).WithField("event", eventName).Warn("extension tool output handler failed")
			if failClosed {
				return currentOutput, modifiedOutput, false
			}
			continue
		}
		if result == nil || len(result.Output) == 0 {
			continue
		}
		var modified tooltypes.StructuredToolResult
		if err := json.Unmarshal(result.Output, &modified); err != nil {
			logger.G(ctx).WithError(err).WithField("extension", handler.process.Extension.ID).WithField("event", eventName).Warn("extension tool output handler returned invalid output")
			if failClosed {
				return currentOutput, modifiedOutput, false
			}
			continue
		}
		// Legacy hooks may only redact display metadata. Never retain a second
		// machine-readable copy when any hook replaces the authoritative result.
		modified.Data = nil
		// Result hooks may redact diagnostics, but not change whether a call
		// ran. Older hooks also don't know to round-trip this optional field.
		modified.Outcome = output.Outcome
		currentOutput = normalizeStructuredExtensionPresentation(modified.WithToolCardsFrom(output), r.config.MaxOutputSize)
		modifiedOutput = true
	}

	return currentOutput, modifiedOutput, true
}

func (r *Runtime) toolOutputEventHandlers(eventName string, output tooltypes.StructuredToolResult) []eventHandler {
	handlers := r.eventHandlers(eventName)
	if eventName != EventToolUpdate {
		return handlers
	}

	var metadata tooltypes.ExtensionToolMetadata
	if !tooltypes.ExtractMetadata(output.Metadata, &metadata) || metadata.ExtensionID == "" {
		return handlers
	}
	filtered := handlers[:0]
	for _, handler := range handlers {
		if handler.process == nil || handler.process.Extension.ID != metadata.ExtensionID {
			filtered = append(filtered, handler)
		}
	}
	return filtered
}

// CanStreamToolUpdates reports whether every extension that mutates final tool
// results also subscribes to tool.update. This prevents partial output from
// bypassing an existing result sanitization policy.
func (r *Runtime) CanStreamToolUpdates() bool {
	if r == nil {
		return true
	}

	updateProcesses := make(map[*Process]struct{})
	for _, handler := range r.eventHandlers(EventToolUpdate) {
		if handler.process != nil {
			updateProcesses[handler.process] = struct{}{}
		}
	}
	for _, handler := range r.eventHandlers(EventToolResult) {
		if handler.process == nil {
			continue
		}
		if _, ok := updateProcesses[handler.process]; !ok {
			return false
		}
	}
	return true
}

// DispatchTurnEnd runs turn.end subscriptions.
func (r *Runtime) DispatchTurnEnd(ctx context.Context, callContext ExtensionCallContext, response string, turnNumber int) []FollowUpMessage {
	return r.dispatchFollowUps(ctx, EventTurnEnd, turnEndPayload{Response: response, TurnNumber: turnNumber}, callContext)
}

// DispatchAgentEnd runs agent.end subscriptions and returns accumulated follow-up messages.
func (r *Runtime) DispatchAgentEnd(ctx context.Context, callContext ExtensionCallContext, messages []llmtypes.Message) []FollowUpMessage {
	return r.dispatchFollowUps(ctx, EventAgentEnd, agentEndPayload{Messages: messages}, callContext)
}

func (r *Runtime) dispatchFollowUps(ctx context.Context, eventName string, payload any, callContext ExtensionCallContext) []FollowUpMessage {
	if r == nil {
		return nil
	}

	var followUps []FollowUpMessage
	for _, handler := range r.eventHandlers(eventName) {
		if ctx.Err() != nil {
			break
		}
		result, err := r.dispatchEventToHandler(ctx, handler, eventName, payload, callContext)
		if err != nil {
			logger.G(ctx).WithError(err).WithField("extension", handler.process.Extension.ID).WithField("event", eventName).Warn("extension follow-up handler failed")
			continue
		}
		if result == nil {
			continue
		}
		appendFollowUp := func(message FollowUp) {
			if !message.Valid() {
				logger.G(ctx).WithField("extension", handler.process.Extension.ID).WithField("event", eventName).
					Warn("extension follow-up rejected: invalid text, visibility, key, or revision")
				return
			}
			if message.Visibility == "" {
				message.Visibility = "visible"
			}
			followUps = append(followUps, FollowUpMessage{FollowUp: message, ExtensionID: handler.process.Extension.ID})
		}
		for _, message := range result.FollowUps {
			appendFollowUp(message)
		}
		for _, text := range result.FollowUpMessages {
			appendFollowUp(FollowUp{Text: text})
		}
	}
	return followUps
}

// Valid checks follow-up semantics without imposing prompt size or batch limits.
func (f FollowUp) Valid() bool {
	return strings.TrimSpace(f.Text) != "" &&
		(f.Visibility == "" || f.Visibility == "visible" || f.Visibility == "hidden") &&
		(f.Key == "" || strings.TrimSpace(f.Key) != "") &&
		f.Revision >= 0 && (f.Revision == 0 || f.Key != "")
}

// DispatchAgentFinished runs observational agent.finished subscriptions.
// Handler results cannot block, mutate, or continue the finished run.
// Each handler gets an independent, bounded timeout detached from run cancellation.
func (r *Runtime) DispatchAgentFinished(ctx context.Context, callContext ExtensionCallContext, outcome llmtypes.AgentRunOutcome) {
	r.dispatchObservationalEvent(context.WithoutCancel(ctx), EventAgentFinished, outcome, callContext)
}

// DispatchSessionEnd runs session.end subscriptions.
func (r *Runtime) DispatchSessionEnd(ctx context.Context, callContext ExtensionCallContext) {
	r.dispatchObservationalEvent(ctx, EventSessionEnd, sessionEndPayload{}, callContext)
}

func (r *Runtime) dispatchObservationalEvent(ctx context.Context, eventName string, payload any, callContext ExtensionCallContext) {
	if r == nil {
		return
	}
	for _, handler := range r.eventHandlers(eventName) {
		if _, err := r.dispatchEventToHandler(ctx, handler, eventName, payload, callContext); err != nil {
			logger.G(ctx).WithError(err).WithField("extension", handler.process.Extension.ID).WithField("event", eventName).Warn("extension event handler failed")
		}
	}
}

func applySystemPromptPatch(systemPrompt string, patch *SystemPromptPatch) string {
	if patch == nil {
		return systemPrompt
	}
	if patch.Replace != nil {
		systemPrompt = *patch.Replace
	}
	if patch.Prepend != nil {
		systemPrompt = joinPromptParts(*patch.Prepend, systemPrompt)
	}
	if patch.Append != nil {
		systemPrompt = joinPromptParts(systemPrompt, *patch.Append)
	}
	return systemPrompt
}

func joinPromptParts(first, second string) string {
	first = strings.TrimRight(first, "\n")
	second = strings.TrimLeft(second, "\n")
	if first == "" {
		return second
	}
	if second == "" {
		return first
	}
	return first + "\n" + second
}

func applyToolListPatch(allowedTools []string, patch *ToolListPatch) []string {
	if patch == nil {
		return allowedTools
	}
	patched := append([]string(nil), allowedTools...)
	for _, disabled := range patch.Disable {
		disabled = strings.TrimSpace(disabled)
		if disabled == "" {
			continue
		}
		patched = slices.DeleteFunc(patched, func(name string) bool { return name == disabled })
	}
	for _, enabled := range patch.Enable {
		enabled = strings.TrimSpace(enabled)
		if enabled == "" || slices.Contains(patched, enabled) {
			continue
		}
		patched = append(patched, enabled)
	}
	return patched
}

func (r *Runtime) dispatchEventToHandler(ctx context.Context, handler eventHandler, eventName string, payload any, callContext ExtensionCallContext) (*EventResult, error) {
	ctx, cancel := contextWithOptionalDuration(ctx, eventTimeout(eventName, handler))
	defer cancel()
	if handler.process != nil {
		return handler.process.HandleEvent(ctx, nextEventID(), eventName, payload, callContext)
	}
	return &EventResult{}, nil
}

func eventTimeout(eventName string, handler eventHandler) time.Duration {
	timeout := 30 * time.Second
	if handler.sub.TimeoutInSec != nil {
		timeout = timeoutInSecDuration(handler.sub.TimeoutInSec)
	}
	if eventName == EventAgentFinished && (timeout <= 0 || timeout > agentFinishedHandlerTimeout) {
		return agentFinishedHandlerTimeout
	}
	return timeout
}

// HasEventSubscribers reports whether the current runtime handles an event.
func (r *Runtime) HasEventSubscribers(eventName string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.eventHandlersByName[eventName]) > 0
}

func (r *Runtime) eventHandlers(eventName string) []eventHandler {
	r.mu.RLock()
	defer r.mu.RUnlock()

	handlers := append([]eventHandler(nil), r.eventHandlersByName[eventName]...)
	sort.SliceStable(handlers, func(i, j int) bool {
		if handlers[i].sub.Priority != handlers[j].sub.Priority {
			return handlers[i].sub.Priority > handlers[j].sub.Priority
		}
		return handlers[i].order < handlers[j].order
	})
	return handlers
}

func nextEventID() string {
	var random [4]byte
	if _, err := rand.Read(random[:]); err == nil {
		return "evt_" + time.Now().UTC().Format("20060102T150405.000000000") + "_" + hex.EncodeToString(random[:])
	}
	return "evt_" + time.Now().UTC().Format("20060102T150405.000000000")
}
