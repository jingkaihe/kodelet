package openai

import (
	"maps"
	"os"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/llm/openai/internal/oaiconfig"
	openaipreset "github.com/jingkaihe/kodelet/pkg/llm/openai/preset/openai"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
)

func resolveAPIMode(config llmtypes.Config) llmtypes.OpenAIAPIMode {
	if oaiconfig.Platform(config) == "codex" {
		return llmtypes.OpenAIAPIModeResponses
	}

	if openaipreset.RequiresResponsesAPI(config.Model) || openaipreset.RequiresResponsesAPI(config.WeakModel) {
		return llmtypes.OpenAIAPIModeResponses
	}

	if mode, ok := oaiconfig.ParseAPIMode(os.Getenv("KODELET_OPENAI_API_MODE")); ok {
		return mode
	}

	if config.OpenAI != nil {
		if mode, ok := oaiconfig.ParseAPIMode(string(config.OpenAI.APIMode)); ok {
			return mode
		}
	}

	return llmtypes.OpenAIAPIModeChatCompletions
}

func openAIReasoningEffortForChatRequest(effort string) string {
	return strings.ToLower(strings.TrimSpace(effort))
}

// loadCustomConfiguration replaces preset model lists but overlays individual rates.
func loadCustomConfiguration(config llmtypes.Config) (*llmtypes.CustomModels, llmtypes.CustomPricing) {
	models, pricing := oaiconfig.Defaults(config)
	if o := config.OpenAI; o != nil {
		if o.Models != nil {
			custom := *o.Models
			models = &custom
		}
		if o.Pricing != nil {
			if pricing == nil {
				pricing = make(llmtypes.CustomPricing)
			}
			maps.Copy(pricing, o.Pricing)
		}
	}
	if models != nil && len(models.NonReasoning) == 0 && len(models.Reasoning) > 0 && pricing != nil {
		reasoning := make(map[string]bool, len(models.Reasoning))
		for _, model := range models.Reasoning {
			reasoning[model] = true
		}
		for model := range pricing {
			if !reasoning[model] {
				models.NonReasoning = append(models.NonReasoning, model)
			}
		}
	}
	return models, pricing
}

// GetAPIKeyEnvVar returns the API key environment variable name from configuration.
func GetAPIKeyEnvVar(config llmtypes.Config) string { return oaiconfig.APIKeyEnvVar(config) }

// GetConfiguredBaseURL returns only explicit base URL overrides from environment or config.
func GetConfiguredBaseURL(config llmtypes.Config) string { return oaiconfig.ConfiguredBaseURL(config) }

// GetBaseURL returns the base URL resolved from environment, config, and platform defaults.
func GetBaseURL(config llmtypes.Config) string { return oaiconfig.BaseURL(config) }

// validateCustomConfiguration validates the custom OpenAI configuration
func validateCustomConfiguration(config llmtypes.Config) error {
	if config.OpenAI == nil {
		return nil
	}

	platform := strings.ToLower(strings.TrimSpace(config.OpenAI.Platform))

	if config.OpenAI.Platform != "" && platform == "" {
		return errors.Errorf("platform cannot be empty or whitespace")
	}

	if platform == "copilot" && config.OpenAI.APIKeyEnvVar != "" {
		return errors.Errorf("api_key_env_var is not supported when openai.platform is copilot")
	}

	if config.OpenAI.APIMode != "" {
		if _, ok := oaiconfig.ParseAPIMode(string(config.OpenAI.APIMode)); !ok {
			return errors.Errorf("invalid api_mode '%s', valid values are: chat_completions, responses", config.OpenAI.APIMode)
		}
	}

	if config.OpenAI.ServiceTier != "" {
		if _, ok := llmtypes.ParseOpenAIServiceTier(string(config.OpenAI.ServiceTier)); !ok {
			return errors.Errorf("invalid service_tier '%s', valid values are: auto, default, fast, flex, priority, scale", config.OpenAI.ServiceTier)
		}
	}

	if config.OpenAI.BaseURL != "" {
		if !strings.HasPrefix(config.OpenAI.BaseURL, "http://") && !strings.HasPrefix(config.OpenAI.BaseURL, "https://") {
			return errors.Errorf("base_url must start with http:// or https://")
		}
	}

	if config.OpenAI.APIKeyEnvVar != "" {
		if strings.TrimSpace(config.OpenAI.APIKeyEnvVar) == "" {
			return errors.Errorf("api_key_env_var cannot be empty or whitespace")
		}
		if strings.ContainsAny(config.OpenAI.APIKeyEnvVar, " \t\n\r") {
			return errors.Errorf("api_key_env_var cannot contain whitespace characters")
		}
	}

	if config.OpenAI.Pricing != nil {
		for model, pricing := range config.OpenAI.Pricing {
			if pricing.Input < 0 {
				return errors.Errorf("invalid input pricing for model '%s': must be >= 0", model)
			}
			if pricing.CacheWriteInput < 0 {
				return errors.Errorf("invalid cache_write_input pricing for model '%s': must be >= 0", model)
			}
			if pricing.Output < 0 {
				return errors.Errorf("invalid output pricing for model '%s': must be >= 0", model)
			}
			if pricing.CachedInput < 0 {
				return errors.Errorf("invalid cached_input pricing for model '%s': must be >= 0", model)
			}
			if pricing.LongContextInput < 0 {
				return errors.Errorf("invalid long_context_input pricing for model '%s': must be >= 0", model)
			}
			if pricing.LongContextOutput < 0 {
				return errors.Errorf("invalid long_context_output pricing for model '%s': must be >= 0", model)
			}
			if pricing.LongContextCachedInput < 0 {
				return errors.Errorf("invalid long_context_cached_input pricing for model '%s': must be >= 0", model)
			}
			if pricing.LongContextCacheWriteInput < 0 {
				return errors.Errorf("invalid long_context_cache_write_input pricing for model '%s': must be >= 0", model)
			}
			if pricing.LongContextThreshold < 0 {
				return errors.Errorf("invalid long_context_threshold for model '%s': must be >= 0", model)
			}
			if pricing.ContextWindow <= 0 {
				return errors.Errorf("invalid context_window for model '%s': must be > 0", model)
			}
		}
	}

	return nil
}
