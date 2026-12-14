// Package oaiconfig resolves settings shared by Chat Completions and Responses.
package oaiconfig

import (
	"context"
	"os"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/auth"
	"github.com/jingkaihe/kodelet/pkg/llm/openai/copilotdefaults"
	"github.com/jingkaihe/kodelet/pkg/llm/openai/preset/codex"
	"github.com/jingkaihe/kodelet/pkg/llm/openai/preset/openai"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

// Platform defaults to OpenAI for routing, even when no preset should be loaded.
func Platform(config llmtypes.Config) string {
	if name := presetPlatform(config); name != "" {
		return name
	}
	return "openai"
}

func presetPlatform(config llmtypes.Config) string {
	if o := config.OpenAI; o != nil {
		name := strings.ToLower(strings.TrimSpace(o.Platform))
		// Without an explicit platform, custom models or rates stand alone.
		if name != "" || o.Models != nil || o.Pricing != nil {
			return name
		}
	}
	return "openai"
}

// ParseAPIMode recognizes the API mode spellings accepted in config and saved records.
func ParseAPIMode(raw string) (llmtypes.OpenAIAPIMode, bool) {
	switch strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "-", "_") {
	case "chat", "chat_completions", "chatcompletions":
		return llmtypes.OpenAIAPIModeChatCompletions, true
	case "responses":
		return llmtypes.OpenAIAPIModeResponses, true
	default:
		return "", false
	}
}

// ServiceTier returns the normalized tier, or the empty string if unspecified or invalid.
func ServiceTier(config llmtypes.Config) llmtypes.OpenAIServiceTier {
	if config.OpenAI == nil {
		return ""
	}
	tier, _ := llmtypes.ParseOpenAIServiceTier(string(config.OpenAI.ServiceTier))
	return tier
}

// Snapshot records the effective routing settings without changing the caller's config.
func Snapshot(config llmtypes.Config, mode llmtypes.OpenAIAPIMode, metadata map[string]any) llmtypes.Config {
	metadata["api_mode"] = string(mode)
	metadata["platform"] = Platform(config)
	if tier := ServiceTier(config); tier != "" {
		metadata["service_tier"] = string(tier)
	}
	var options llmtypes.OpenAIConfig
	if config.OpenAI != nil {
		options = *config.OpenAI
	}
	options.APIMode = mode
	config.OpenAI = &options
	return config
}

// Defaults returns the selected model catalog and a private pricing map for overrides.
func Defaults(config llmtypes.Config) (*llmtypes.CustomModels, llmtypes.CustomPricing) {
	switch presetPlatform(config) {
	case "openai":
		models := openai.Models
		return &models, openai.PricingForServiceTier(ServiceTier(config))
	case "codex":
		models := codex.Models
		return &models, codex.PricingForServiceTier(ServiceTier(config))
	case "copilot":
		models, pricing, err := copilotdefaults.LoadPlatformDefaults(context.Background())
		if err == nil {
			return models, pricing
		}
		// Copilot's fallback uses standard rates, regardless of the requested tier.
		fallback := openai.Models
		return &fallback, openai.PricingForServiceTier("")
	default:
		return nil, nil
	}
}

// TierPricing selects published rates for the tier actually used by the service.
// A custom endpoint or Copilot must not trigger a fresh catalog lookup here.
func TierPricing(config llmtypes.Config, tier llmtypes.OpenAIServiceTier) llmtypes.CustomPricing {
	switch presetPlatform(config) {
	case "openai":
		return openai.PricingForServiceTier(tier)
	case "codex":
		return codex.PricingForServiceTier(tier)
	default:
		return nil
	}
}

// APIKeyEnvVar returns the name of the configured API key variable.
func APIKeyEnvVar(config llmtypes.Config) string {
	if config.OpenAI != nil && config.OpenAI.APIKeyEnvVar != "" {
		return config.OpenAI.APIKeyEnvVar
	}
	return openai.APIKeyEnvVar
}

// ConfiguredBaseURL excludes platform defaults.
func ConfiguredBaseURL(config llmtypes.Config) string {
	if url := os.Getenv("OPENAI_API_BASE"); url != "" {
		return url
	}
	if config.OpenAI != nil {
		return config.OpenAI.BaseURL
	}
	return ""
}

// DefaultBaseURL returns the endpoint for a normalized platform name.
func DefaultBaseURL(platform string) string {
	switch platform {
	case "openai":
		return openai.BaseURL
	case "codex":
		return codex.BaseURL
	case "copilot":
		return auth.CopilotBaseURL
	default:
		return ""
	}
}

// BaseURL resolves explicit overrides before the platform default.
func BaseURL(config llmtypes.Config) string {
	if url := ConfiguredBaseURL(config); url != "" {
		return url
	}
	return DefaultBaseURL(Platform(config))
}
