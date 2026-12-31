package responses

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/auth"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/llm/openai/internal/oaiconfig"
	openaipreset "github.com/jingkaihe/kodelet/pkg/llm/openai/preset/openai"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/sysprompt"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

// applyCodexRestrictions modifies request parameters for Codex API compatibility.
// The Codex API doesn't support max_output_tokens on this path, and Codex also
// expects runtime sections as developer messages rather than top-level
// instructions only.
// This method centralizes all Codex-specific parameter restrictions in one place.
func (t *Thread) applyCodexRestrictions(params *responses.ResponseNewParams) {
	if !t.isCodex {
		return
	}
	// Codex uses prompt_cache_key plus full input replay on this path, not
	// server-side stored conversation state.
	params.Store = param.NewOpt(false)
	params.MaxOutputTokens = param.Opt[int64]{}

	if base.EnvironmentForThread(t) != nil {
		contexts := base.EnvironmentContexts(t)
		promptCtx := sysprompt.BuildRuntimeContext(t.Config, contexts)

		renderer, err := sysprompt.ResolveRendererForConfig(t.Config)
		if err != nil {
			logger.G(context.Background()).WithError(err).Warn("failed to load custom sysprompt template for codex runtime sections, using default")
		}

		devMessages := sysprompt.RenderRuntimeSections(promptCtx, renderer)

		// prepend dev messages to params' input
		for i := len(devMessages) - 1; i >= 0; i-- {
			params.Input.OfInputItemList = append([]responses.ResponseInputItemUnionParam{
				developerInputMessage(devMessages[i]),
			}, params.Input.OfInputItemList...)
		}
	}
}

// applyRequestInstructions places the system prompt and applies Codex
// restrictions. On OpenAI and Codex, the system prompt is the leading developer
// message rather than top-level instructions: from GPT-6.2, the Responses API
// appends instructions after input, outside the cached prefix, so they would be
// billed as uncached input on every request. Other platforms keep instructions.
func (t *Thread) applyRequestInstructions(params *responses.ResponseNewParams, systemPrompt string) {
	t.applyCodexRestrictions(params)
	if !usesDeveloperSystemPrompt(t.Config) {
		params.Instructions = param.NewOpt(systemPrompt)
		return
	}

	params.Instructions = param.Opt[string]{}
	if systemPrompt == "" {
		return
	}
	params.Input.OfInputItemList = append([]responses.ResponseInputItemUnionParam{
		developerInputMessage(systemPrompt),
	}, params.Input.OfInputItemList...)
}

// usesDeveloperSystemPrompt reports whether the system prompt is sent as the
// leading developer input message instead of top-level instructions.
func usesDeveloperSystemPrompt(config llmtypes.Config) bool {
	platform := oaiconfig.Platform(config)
	return platform == "openai" || platform == "codex"
}

func developerInputMessage(text string) responses.ResponseInputItemUnionParam {
	return responses.ResponseInputItemUnionParam{
		OfMessage: &responses.EasyInputMessageParam{
			Role:    responses.EasyInputMessageRoleDeveloper,
			Content: responses.EasyInputMessageContentUnionParam{OfString: param.NewOpt(text)},
		},
	}
}

func applyPromptCacheOptions(params *responses.ResponseNewParams, config llmtypes.Config, model string) {
	if oaiconfig.Platform(config) != "openai" || !openaipreset.SupportsPromptCacheOptions(model) {
		return
	}

	params.PromptCacheOptions = responses.ResponseNewParamsPromptCacheOptions{
		Mode: "implicit",
		Ttl:  "30m",
	}
}

func openAIReasoningEffortForRequest(model string, effort shared.ReasoningEffort) shared.ReasoningEffort {
	normalized := shared.ReasoningEffort(strings.ToLower(strings.TrimSpace(string(effort))))
	// Compaction and utility prompts never inherit persistent execution.
	if normalized == llmtypes.ReasoningEffortPersistent {
		return shared.ReasoningEffortMedium
	}
	if openaipreset.RejectsNoneReasoningEffort(model) &&
		(normalized == shared.ReasoningEffortNone || normalized == shared.ReasoningEffortMinimal) {
		return shared.ReasoningEffortLow
	}
	return normalized
}

type codexResponsesRequestMetadata struct {
	clientMetadata map[string]string
	turnMetadata   string
	windowID       string
}

type codexTurnMetadataPayload struct {
	InstallationID string                          `json:"installation_id,omitempty"`
	SessionID      string                          `json:"session_id"`
	ThreadID       string                          `json:"thread_id"`
	TurnID         string                          `json:"turn_id"`
	WindowID       string                          `json:"window_id"`
	RequestKind    string                          `json:"request_kind"`
	Compaction     *codexCompactionMetadataPayload `json:"compaction,omitempty"`
}

type codexCompactionMetadataPayload struct {
	Trigger        string `json:"trigger"`
	Reason         string `json:"reason"`
	Implementation string `json:"implementation"`
	Phase          string `json:"phase"`
	Strategy       string `json:"strategy"`
}

type codexTurnIDContextKey struct{}

func withCodexTurnID(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if codexTurnIDFromContext(ctx) != "" {
		return ctx
	}
	return context.WithValue(ctx, codexTurnIDContextKey{}, convtypes.GenerateID())
}

func codexTurnIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	turnID, _ := ctx.Value(codexTurnIDContextKey{}).(string)
	return strings.TrimSpace(turnID)
}

func (t *Thread) buildCodexResponsesRequestMetadata(
	turnID string,
	windowGeneration uint64,
	requestKind string,
	compaction *codexCompactionMetadata,
) (codexResponsesRequestMetadata, error) {
	if !t.isCodex {
		return codexResponsesRequestMetadata{}, nil
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		turnID = convtypes.GenerateID()
	}
	windowID := fmt.Sprintf("%s:%d", t.ConversationID, windowGeneration)
	payload := codexTurnMetadataPayload{
		InstallationID: t.codexInstallationID,
		SessionID:      t.ConversationID,
		ThreadID:       t.ConversationID,
		TurnID:         turnID,
		WindowID:       windowID,
		RequestKind:    requestKind,
	}
	if compaction != nil {
		payload.Compaction = &codexCompactionMetadataPayload{
			Trigger:        compaction.trigger,
			Reason:         compaction.reason,
			Implementation: compaction.implementation,
			Phase:          compaction.phase,
			Strategy:       compaction.strategy,
		}
	}
	turnMetadata, err := json.Marshal(payload)
	if err != nil {
		return codexResponsesRequestMetadata{}, errors.Wrap(err, "failed to encode codex turn metadata")
	}
	clientMetadata := map[string]string{
		"session_id":                 t.ConversationID,
		"thread_id":                  t.ConversationID,
		"turn_id":                    turnID,
		auth.CodexWindowIDHeader:     windowID,
		auth.CodexTurnMetadataHeader: string(turnMetadata),
	}
	if t.codexInstallationID != "" {
		clientMetadata[auth.CodexInstallationIDHeader] = t.codexInstallationID
	}
	return codexResponsesRequestMetadata{
		clientMetadata: clientMetadata,
		turnMetadata:   string(turnMetadata),
		windowID:       windowID,
	}, nil
}

func (m codexResponsesRequestMetadata) apply(params *responses.ResponseNewParams) {
	if params == nil || len(m.clientMetadata) == 0 {
		return
	}
	params.SetExtraFields(map[string]any{"client_metadata": maps.Clone(m.clientMetadata)})
}

// codexResponsesHeaders keeps HTTP and WebSocket metadata in the same order.
func (t *Thread) codexResponsesHeaders(metadata codexResponsesRequestMetadata) [][2]string {
	if !t.isCodex {
		return nil
	}
	headers := [][2]string{
		{auth.CodexBetaFeaturesHeader, auth.CodexBetaFeatures},
		{"session-id", t.ConversationID},
		{"thread-id", t.ConversationID},
	}
	if t.codexInstallationID != "" {
		headers = append(headers, [2]string{auth.CodexInstallationIDHeader, t.codexInstallationID})
	}
	if metadata.windowID != "" {
		headers = append(headers, [2]string{auth.CodexWindowIDHeader, metadata.windowID})
	}
	if metadata.turnMetadata != "" {
		headers = append(headers, [2]string{auth.CodexTurnMetadataHeader, metadata.turnMetadata})
	}
	return headers
}

func (t *Thread) codexResponsesRequestOptions(metadata codexResponsesRequestMetadata) []option.RequestOption {
	var opts []option.RequestOption
	for _, header := range t.codexResponsesHeaders(metadata) {
		opts = append(opts, option.WithHeader(header[0], header[1]))
	}
	return opts
}

func shouldUseResponsesWebSocket(config llmtypes.Config) bool {
	if config.OpenAI != nil && config.OpenAI.WebSocketMode != nil {
		return *config.OpenAI.WebSocketMode
	}
	return true
}

func usesNativeResponsesEndpoint(config llmtypes.Config) bool {
	platform := oaiconfig.Platform(config)
	return (platform == "openai" || platform == "codex") && usesDefaultEndpoint(config, platform)
}

func usesDefaultEndpoint(config llmtypes.Config, platform string) bool {
	return strings.EqualFold(strings.TrimRight(oaiconfig.BaseURL(config), "/"), strings.TrimRight(oaiconfig.DefaultBaseURL(platform), "/"))
}

func supportsRemoteCompactionV2(config llmtypes.Config) bool {
	platform := oaiconfig.Platform(config)
	return platform == "openai" || platform == "codex" || platform == "copilot"
}

// Unlike Chat Completions, Responses overlays individual model categories.
func loadCustomConfiguration(config llmtypes.Config) (map[string]string, map[string]llmtypes.ModelPricing) {
	models := make(map[string]string)
	addModels := func(list *llmtypes.CustomModels) {
		if list == nil {
			return
		}
		for _, model := range list.Reasoning {
			models[model] = "reasoning"
		}
		for _, model := range list.NonReasoning {
			models[model] = "non-reasoning"
		}
	}
	defaults, pricing := oaiconfig.Defaults(config)
	addModels(defaults)
	if pricing == nil {
		pricing = make(llmtypes.CustomPricing)
	}
	if o := config.OpenAI; o != nil {
		addModels(o.Models)
		maps.Copy(pricing, o.Pricing)
	}
	return models, pricing
}

type responsesAuthInfo struct {
	useCodex   bool
	useCopilot bool
	baseURL    string
	authorizer auth.HTTPAuthorizer
}

// buildClientOptions selects the endpoint and the per-attempt authorizer shared by both transports.
func buildClientOptions(config llmtypes.Config, log *logrus.Entry) ([]option.RequestOption, responsesAuthInfo, error) {
	platform := oaiconfig.Platform(config)
	authInfo := responsesAuthInfo{
		useCodex:   platform == "codex",
		useCopilot: platform == "copilot",
		baseURL:    oaiconfig.BaseURL(config),
	}

	opts := []option.RequestOption{errorLoggingMiddleware(log)}
	if authInfo.baseURL != "" {
		opts = append(opts, option.WithBaseURL(authInfo.baseURL))
		if u, err := url.Parse(authInfo.baseURL); err == nil && u.Scheme == "http" {
			host := u.Hostname()
			if !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
				return nil, authInfo, errors.New("OpenAI Responses API requires HTTPS except for loopback endpoints")
			}
			opts = append(opts, option.WithUnsafeAllowHTTP())
		}
	}

	switch {
	case authInfo.useCopilot:
		if exists, _ := auth.GetCopilotCredentialsExists(); !exists {
			return nil, authInfo, errors.New("GitHub Copilot credentials not found, run 'kodelet copilot-login'")
		}
		log.Debug("using GitHub Copilot authentication for Responses API")
		authInfo.authorizer = auth.CopilotAuthorizer()
	case authInfo.useCodex:
		log.Debug("using Codex authentication for Responses API")
		authInfo.authorizer = auth.CodexAuthorizer()
	default:
		apiKeyEnvVar := oaiconfig.APIKeyEnvVar(config)
		authorizer, err := auth.OpenAIAPIKeyAuthorizerFromEnv(apiKeyEnvVar)
		if err != nil {
			return nil, authInfo, err
		}
		log.WithField("api_key_env_var", apiKeyEnvVar).Debug("using OpenAI API key for Responses API")
		authInfo.authorizer = authorizer
	}
	return opts, authInfo, nil
}

func (t *Thread) requestOptions(opt llmtypes.MessageOpt) []option.RequestOption {
	if !t.useCopilot {
		return nil
	}

	return auth.CopilotOpenAIRequestOptions(opt)
}

// errorLoggingMiddleware returns a middleware that logs error response bodies for debugging.
func errorLoggingMiddleware(log *logrus.Entry) option.RequestOption {
	return option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
		resp, err := next(req)
		if err != nil {
			return resp, err
		}

		// Log response body for non-2xx status codes
		if resp != nil && resp.StatusCode >= 400 {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				log.WithError(readErr).Debug("failed to read error response body")
				return resp, err
			}

			log.WithField("status_code", resp.StatusCode).
				WithField("response_body", string(body)).
				Debug("API error response")

			// Restore the body so the SDK can still read it
			resp.Body = io.NopCloser(bytes.NewReader(body))
		}

		return resp, err
	})
}

// getPricing returns the pricing information for a model, checking custom pricing first.
func (t *Thread) getPricing(model string) llmtypes.ModelPricing {
	if pricing, ok := t.customPricing[model]; ok {
		return pricing
	}

	// Return default pricing as fallback
	return llmtypes.ModelPricing{
		Input:         0.000002,  // $2.00 per million tokens (GPT-4.1 default)
		CachedInput:   0.0000005, // $0.50 per million tokens
		Output:        0.000008,  // $8.00 per million tokens
		ContextWindow: 1047576,
	}
}

// getPricingForServiceTier selects built-in pricing using the processing tier
// reported by the API. Explicit pricing from configuration remains authoritative.
func (t *Thread) getPricingForServiceTier(model string, serviceTier llmtypes.OpenAIServiceTier) llmtypes.ModelPricing {
	if t.Config.OpenAI != nil {
		if pricing, ok := t.Config.OpenAI.Pricing[model]; ok {
			return pricing
		}
	}

	tier, ok := llmtypes.ParseOpenAIServiceTier(string(serviceTier))
	if !ok {
		return t.getPricing(model)
	}

	if pricing, ok := oaiconfig.TierPricing(t.Config, tier)[model]; ok {
		return pricing
	}
	return t.getPricing(model)
}

// isReasoningModelDynamic checks if a model supports reasoning using loaded platform defaults/config.
func (t *Thread) isReasoningModelDynamic(model string) bool {
	return t.customModels[model] == "reasoning"
}
