package openai

import (
	"slices"
	"strings"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

// Define expected OpenAI platform defaults once to avoid duplication
var (
	expectedOpenAIReasoningModels = []string{
		"gpt-6.3-astra",
		"gpt-6.2-astra",
		"gpt-6.2-sol",
		"gpt-6.1-terra",
		"gpt-6.1-sol",
		"gpt-6-astra",
		"gpt-6-sol", "gpt-6-luna",
		"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna",
		"gpt-5.5",
		"gpt-5.5-pro",
		"gpt-5.4", "gpt-5.4-mini", "gpt-5.4-nano",
		"gpt-5.4-pro",
		"gpt-5.2", "gpt-5.2-pro",
		"gpt-5", "gpt-5-mini", "gpt-5-nano", "gpt-5-chat-latest",
		"gpt-5.3-codex", "gpt-5.2-codex",
		"gpt-5.1-codex", "gpt-5.1-codex-max", "gpt-5.1-codex-mini",
		"o1", "o1-pro", "o1-mini", "o3", "o3-pro", "o3-mini",
		"o3-deep-research", "o4-mini", "o4-mini-deep-research",
	}

	expectedOpenAINonReasoningModels = []string{
		"gpt-4.1", "gpt-4.1-mini", "gpt-4.1-nano", "gpt-4.5-preview",
		"gpt-4o", "gpt-4o-2024-05-13", "gpt-4o-mini", "gpt-4o-audio-preview", "gpt-4o-realtime-preview",
		"gpt-4o-mini-audio-preview", "gpt-4o-mini-realtime-preview",
		"gpt-4o-mini-search-preview", "gpt-4o-search-preview",
		"computer-use-preview", "gpt-image-1", "codex-mini-latest",
	}
)

func TestLoadCustomConfiguration(t *testing.T) {
	for _, cfg := range []*llmtypes.OpenAIConfig{nil, {Platform: "openai"}} {
		models, pricing := loadCustomConfiguration(llmtypes.Config{OpenAI: cfg})
		require.NotNil(t, models)
		assert.ElementsMatch(t, expectedOpenAIReasoningModels, models.Reasoning)
		assert.ElementsMatch(t, expectedOpenAINonReasoningModels, models.NonReasoning)
		assert.NotEmpty(t, pricing)
	}

	t.Run("custom models without platform defaults", func(t *testing.T) {
		custom := &llmtypes.CustomModels{
			Reasoning:    []string{"custom-reasoning-model"},
			NonReasoning: []string{"custom-regular-model"},
		}
		models, pricing := loadCustomConfiguration(llmtypes.Config{
			OpenAI: &llmtypes.OpenAIConfig{Models: custom},
		})
		assert.Equal(t, custom, models)
		assert.Nil(t, pricing)
	})

	t.Run("custom platform with model override", func(t *testing.T) {
		custom := &llmtypes.CustomModels{Reasoning: []string{"custom-override-model"}}
		models, pricing := loadCustomConfiguration(llmtypes.Config{
			OpenAI: &llmtypes.OpenAIConfig{Platform: "custom-provider", Models: custom},
		})
		assert.Equal(t, custom, models)
		assert.Nil(t, pricing)
	})

	t.Run("infer non-reasoning models from pricing", func(t *testing.T) {
		custom := llmtypes.CustomPricing{
			"model-a": {Input: 0.001, Output: 0.002, ContextWindow: 128000},
			"model-b": {Input: 0.003, Output: 0.004, ContextWindow: 64000},
			"model-c": {Input: 0.005, Output: 0.006, ContextWindow: 32000},
		}
		models, pricing := loadCustomConfiguration(llmtypes.Config{
			OpenAI: &llmtypes.OpenAIConfig{
				Models:  &llmtypes.CustomModels{Reasoning: []string{"model-a"}},
				Pricing: custom,
			},
		})
		require.NotNil(t, models)
		assert.Equal(t, []string{"model-a"}, models.Reasoning)
		assert.ElementsMatch(t, []string{"model-b", "model-c"}, models.NonReasoning)
		assert.Equal(t, custom, pricing)
	})
}

type modelRates struct {
	model                      string
	input, cachedInput, output float64
	contextWindow              int
}

func assertModelRates(t *testing.T, pricing llmtypes.CustomPricing, want []modelRates) {
	t.Helper()
	for _, rate := range want {
		t.Run(rate.model, func(t *testing.T) {
			require.Contains(t, pricing, rate.model)
			got := pricing[rate.model]
			assert.Equal(t, rate.input, got.Input, "input")
			assert.Equal(t, rate.cachedInput, got.CachedInput, "cached input")
			assert.Equal(t, rate.output, got.Output, "output")
			assert.Equal(t, rate.contextWindow, got.ContextWindow, "context window")
		})
	}
}

func TestLoadCodexPlatformDefaults(t *testing.T) {
	models, pricing := loadCodexPlatformDefaults()

	require.NotNil(t, models)
	require.NotNil(t, pricing)

	expectedReasoning := []string{
		"gpt-6.3-astra",
		"gpt-6.2-astra",
		"gpt-6.2-sol",
		"gpt-6.1-terra",
		"gpt-6.1-sol",
		"gpt-6-astra",
		"gpt-6-sol",
		"gpt-6-luna",
		"gpt-5.6-sol",
		"gpt-5.6-terra",
		"gpt-5.6-luna",
		"gpt-5.5",
		"gpt-5.3-codex",
		"gpt-5.4",
		"gpt-5.4-mini",
		"gpt-5.3-codex-spark",
		"gpt-5.2-codex",
		"gpt-5.2",
		"gpt-5.1-codex-max",
		"gpt-5.1-codex-mini",
	}
	assert.ElementsMatch(t, expectedReasoning, models.Reasoning)
	assert.Empty(t, models.NonReasoning)

	for _, model := range models.Reasoning {
		assert.Contains(t, pricing, model)
	}

	assertModelRates(t, pricing, []modelRates{
		{"gpt-6-astra", 0.00001, 0.000001, 0.00005, 272_000},
		{"gpt-5.6-sol", 0.000005, 0.0000005, 0.00003, 272_000},
		{"gpt-5.5", 0.000005, 0.0000005, 0.00003, 272_000},
		{"gpt-5.4", 0.0000025, 0.00000025, 0.000015, 272_000},
		{"gpt-5.4-mini", 0.00000075, 0.000000075, 0.0000045, 272_000},
		{"gpt-5.3-codex-spark", 0.00000175, 0.000000175, 0.000014, 128_000},
		{"gpt-5.1-codex-mini", 0.00000025, 0.000000025, 0.000002, 272_000},
	})
	assert.Zero(t, pricing["gpt-6-astra"].CacheWriteInput)
	assert.Equal(t, 0.00000625, pricing["gpt-5.6-sol"].CacheWriteInput)
	assert.Zero(t, pricing["gpt-5.5"].LongContextThreshold)
	assert.Zero(t, pricing["gpt-5.4"].LongContextThreshold)
}

func TestLoadCodexPlatformDefaultsFastTier(t *testing.T) {
	models, pricing := loadCustomConfiguration(llmtypes.Config{
		OpenAI: &llmtypes.OpenAIConfig{
			Platform:    "codex",
			ServiceTier: llmtypes.OpenAIServiceTierFast,
		},
	})

	require.NotNil(t, models)
	require.NotNil(t, pricing)

	assertModelRates(t, pricing, []modelRates{
		{"gpt-5.3-codex", 0.0000035, 0.00000035, 0.000028, 272_000},
		{"gpt-5.5", 0.0000125, 0.00000125, 0.000075, 272_000},
		{"gpt-5.6-sol", 0.00001, 0.000001, 0.00006, 272_000},
	})
	assert.Zero(t, pricing["gpt-5.5"].LongContextThreshold)
	assert.Equal(t, 0.0000125, pricing["gpt-5.6-sol"].CacheWriteInput)
}

func TestBuildCopilotPlatformDefaults(t *testing.T) {
	models, pricing := buildCopilotPlatformDefaults([]auth.CopilotModelCatalogEntry{
		{
			ID: "gpt-5.4",
			Capabilities: auth.CopilotModelCapabilities{
				Limits:   auth.CopilotModelLimits{MaxContextWindowTokens: 400000},
				Supports: auth.CopilotModelSupport{ReasoningEffort: []string{"low", "medium", "high"}},
			},
		},
		{
			ID: "gpt-4.1",
			Capabilities: auth.CopilotModelCapabilities{
				Limits: auth.CopilotModelLimits{MaxContextWindowTokens: 1047576},
			},
		},
	})

	require.NotNil(t, models)
	assert.Equal(t, []string{"gpt-5.4"}, models.Reasoning)
	assert.Equal(t, []string{"gpt-4.1"}, models.NonReasoning)
	require.Contains(t, pricing, "gpt-5.4")
	assert.Equal(t, 0.0, pricing["gpt-5.4"].Input)
	assert.Equal(t, 400000, pricing["gpt-5.4"].ContextWindow)
	require.Contains(t, pricing, "gpt-4.1")
	assert.Equal(t, 1047576, pricing["gpt-4.1"].ContextWindow)
}

func TestLoadOpenAIPlatformDefaults(t *testing.T) {
	models, pricing := loadOpenAIPlatformDefaults()

	require.NotNil(t, models)
	require.NotNil(t, pricing)

	assert.ElementsMatch(t, expectedOpenAIReasoningModels, models.Reasoning)
	assert.ElementsMatch(t, expectedOpenAINonReasoningModels, models.NonReasoning)
	for _, model := range slices.Concat(models.Reasoning, models.NonReasoning) {
		assert.Contains(t, pricing, model)
	}

	assertModelRates(t, pricing, []modelRates{
		{"gpt-6-astra", 0.00001, 0.000001, 0.00005, 1_050_000},
		{"gpt-5.6-sol", 0.000005, 0.0000005, 0.00003, 1_050_000},
		{"gpt-4.1", 0.000002, 0.0000005, 0.000008, 1_047_576},
		{"gpt-4o", 0.0000025, 0.00000125, 0.00001, 128_000},
		{"o3", 0.000002, 0.0000005, 0.000008, 200_000},
	})
}

func TestLoadOpenAIPlatformDefaultsUsesConfiguredServiceTierPricing(t *testing.T) {
	_, standardPricing := loadOpenAIPlatformDefaults()
	_, priorityPricing := loadOpenAIPlatformDefaultsForServiceTier(llmtypes.OpenAIServiceTierPriority)

	standardGPT6Astra, exists := standardPricing["gpt-6-astra"]
	require.True(t, exists)
	assert.Equal(t, 0.00001, standardGPT6Astra.Input)
	assert.Equal(t, 0.0000125, standardGPT6Astra.CacheWriteInput)
	assert.Equal(t, 0.000025, standardGPT6Astra.LongContextCacheWriteInput)

	priorityGPT6Astra, exists := priorityPricing["gpt-6-astra"]
	require.True(t, exists)
	assert.Equal(t, 0.00002, priorityGPT6Astra.Input)
	assert.Equal(t, 0.000025, priorityGPT6Astra.CacheWriteInput)
	assert.Equal(t, 0.00005, priorityGPT6Astra.LongContextCacheWriteInput)
	assert.Equal(t, 272_000, priorityGPT6Astra.LongContextThreshold)

	standardGPT56Sol, exists := standardPricing["gpt-5.6-sol"]
	require.True(t, exists)
	assert.Equal(t, 0.000005, standardGPT56Sol.Input)
	assert.Equal(t, 0.00000625, standardGPT56Sol.CacheWriteInput)
	assert.Equal(t, 0.0000125, standardGPT56Sol.LongContextCacheWriteInput)

	priorityGPT56Sol, exists := priorityPricing["gpt-5.6-sol"]
	require.True(t, exists)
	assert.Equal(t, 0.00001, priorityGPT56Sol.Input)
	assert.Equal(t, 0.0000125, priorityGPT56Sol.CacheWriteInput)
	assert.Equal(t, 0, priorityGPT56Sol.LongContextThreshold)

	assert.Equal(t, standardPricing["gpt-4.1"], priorityPricing["gpt-4.1"])
}

func TestPlatformDefaults(t *testing.T) {
	for _, tt := range []struct {
		platform string
		baseURL  string
	}{
		{"openai", "https://api.openai.com/v1"},
		{"codex", "https://chatgpt.com/backend-api/codex"},
		{"copilot", "https://api.githubcopilot.com"},
		{"fireworks", ""},
		{"", ""},
	} {
		t.Run(tt.platform, func(t *testing.T) {
			assert.Equal(t, tt.baseURL, getPlatformBaseURL(tt.platform))
			assert.Equal(t, "OPENAI_API_KEY", getPlatformAPIKeyEnvVar(tt.platform))
		})
	}
}

func TestGetAPIKeyEnvVar(t *testing.T) {
	assert.Equal(t, "OPENAI_API_KEY", GetAPIKeyEnvVar(llmtypes.Config{}))
	for _, platform := range []string{"", "openai", "codex", "custom-provider"} {
		cfg := llmtypes.Config{OpenAI: &llmtypes.OpenAIConfig{Platform: platform}}
		assert.Equal(t, "OPENAI_API_KEY", GetAPIKeyEnvVar(cfg), "platform %q", platform)

		cfg.OpenAI.APIKeyEnvVar = "MY_CUSTOM_API_KEY"
		assert.Equal(t, "MY_CUSTOM_API_KEY", GetAPIKeyEnvVar(cfg), "platform %q", platform)
	}
}

func TestResolveAPIMode(t *testing.T) {
	const (
		env       = "KODELET_OPENAI_API_MODE"
		chat      = llmtypes.OpenAIAPIModeChatCompletions
		responses = llmtypes.OpenAIAPIModeResponses
	)
	t.Setenv(env, "")
	assert.Equal(t, chat, resolveAPIMode(llmtypes.Config{}))

	for _, model := range []string{
		"gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-terra", "gpt-6.1-sol",
		"gpt-6-astra", "gpt-5.6", "gpt-5.6-sol",
	} {
		t.Run(model, func(t *testing.T) {
			assert.Equal(t, responses, resolveAPIMode(llmtypes.Config{Model: model}))
			padded := " " + strings.ToUpper(model) + " "
			assert.Equal(t, responses, resolveAPIMode(llmtypes.Config{Model: padded}))
		})
	}

	t.Run("environment overrides config", func(t *testing.T) {
		cfg := llmtypes.Config{OpenAI: &llmtypes.OpenAIConfig{APIMode: responses}}
		assert.Equal(t, responses, resolveAPIMode(cfg))
		t.Setenv(env, "chat-completions")
		assert.Equal(t, chat, resolveAPIMode(cfg))
		cfg.OpenAI.APIMode = chat
		t.Setenv(env, "responses")
		assert.Equal(t, responses, resolveAPIMode(cfg))
	})

	t.Run("required responses mode overrides both settings", func(t *testing.T) {
		cfg := llmtypes.Config{Model: "gpt-5.6-sol", OpenAI: &llmtypes.OpenAIConfig{APIMode: chat}}
		assert.Equal(t, responses, resolveAPIMode(cfg))
		t.Setenv(env, "chat_completions")
		assert.Equal(t, responses, resolveAPIMode(llmtypes.Config{Model: "gpt-5.6-luna"}))
		assert.Equal(t, responses, resolveAPIMode(llmtypes.Config{WeakModel: "gpt-5.6-sol"}))
		assert.Equal(t, responses, resolveAPIMode(llmtypes.Config{OpenAI: &llmtypes.OpenAIConfig{Platform: "codex"}}))
	})
}

func TestNormalizeServiceTier(t *testing.T) {
	assert.Empty(t, normalizeServiceTier(llmtypes.Config{}))
	for _, tt := range []struct {
		input, want llmtypes.OpenAIServiceTier
	}{
		{"fast", llmtypes.OpenAIServiceTierFast},
		{" Flex ", llmtypes.OpenAIServiceTierFlex},
		{"turbo", ""},
	} {
		cfg := llmtypes.Config{OpenAI: &llmtypes.OpenAIConfig{ServiceTier: tt.input}}
		assert.Equal(t, tt.want, normalizeServiceTier(cfg), "tier %q", tt.input)
	}
}

func TestOpenAIReasoningEffortForChatRequest(t *testing.T) {
	assert.Equal(t, "max", openAIReasoningEffortForChatRequest(" MAX "))
	assert.Equal(t, "xhigh", openAIReasoningEffortForChatRequest("xhigh"))
	assert.Equal(t, "", openAIReasoningEffortForChatRequest(""))
}

func TestBaseURLResolution(t *testing.T) {
	const copilotURL = "https://api.githubcopilot.com"
	t.Setenv("OPENAI_API_BASE", "")
	for _, tt := range []struct {
		name     string
		config   *llmtypes.OpenAIConfig
		wantBase string
	}{
		{"default", nil, "https://api.openai.com/v1"},
		{"codex", &llmtypes.OpenAIConfig{Platform: "codex"}, "https://chatgpt.com/backend-api/codex"},
		{"copilot", &llmtypes.OpenAIConfig{Platform: "copilot"}, copilotURL},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := llmtypes.Config{OpenAI: tt.config}
			assert.Empty(t, GetConfiguredBaseURL(cfg), "platform defaults are not explicit overrides")
			assert.Equal(t, tt.wantBase, GetBaseURL(cfg))
			assert.Equal(t, tt.wantBase, resolveClientBaseURL(cfg, false))
			assert.Equal(t, copilotURL, resolveClientBaseURL(cfg, true))
		})
	}
}

func TestBaseURLOverrides(t *testing.T) {
	const customURL = "https://custom.example/v1"
	const envURL = "https://env.example/v1"
	cfg := llmtypes.Config{OpenAI: &llmtypes.OpenAIConfig{Platform: "codex", BaseURL: customURL}}
	for _, tt := range []struct {
		name, env, want string
	}{
		{"config overrides platform", "", customURL},
		{"environment overrides config", envURL, envURL},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("OPENAI_API_BASE", tt.env)
			assert.Equal(t, tt.want, GetConfiguredBaseURL(cfg))
			assert.Equal(t, tt.want, GetBaseURL(cfg))
			assert.Equal(t, tt.want, resolveClientBaseURL(cfg, false))
			assert.Equal(t, tt.want, resolveClientBaseURL(cfg, true))
		})
	}
}

func TestValidateCustomConfiguration(t *testing.T) {
	assert.NoError(t, validateCustomConfiguration(llmtypes.Config{}))
	for _, cfg := range []llmtypes.OpenAIConfig{
		{},
		{Platform: "openai"},
		{Platform: "codex"},
		{Platform: "copilot"},
		{Platform: "fireworks"},
		{APIMode: llmtypes.OpenAIAPIModeResponses},
		{ServiceTier: llmtypes.OpenAIServiceTierFast},
		{ServiceTier: llmtypes.OpenAIServiceTierPriority},
		{BaseURL: "https://api.example.com/v1"},
		{BaseURL: "http://localhost:8080/v1"},
		{APIKeyEnvVar: "MY_CUSTOM_API_KEY"},
	} {
		assert.NoErrorf(t, validateCustomConfiguration(llmtypes.Config{OpenAI: &cfg}), "config: %+v", cfg)
	}

	const whitespaceError = "api_key_env_var cannot contain whitespace characters"
	for _, tt := range []struct {
		config  llmtypes.OpenAIConfig
		wantErr string
	}{
		{llmtypes.OpenAIConfig{Platform: "  "}, "platform cannot be empty or whitespace"},
		{llmtypes.OpenAIConfig{ServiceTier: "turbo"}, "invalid service_tier"},
		{llmtypes.OpenAIConfig{APIMode: "bad-mode"}, "invalid api_mode"},
		{llmtypes.OpenAIConfig{BaseURL: "invalid-url"}, "base_url must start with"},
		{llmtypes.OpenAIConfig{APIKeyEnvVar: "   "}, "api_key_env_var cannot be empty or whitespace"},
		{llmtypes.OpenAIConfig{APIKeyEnvVar: "MY API KEY"}, whitespaceError},
		{llmtypes.OpenAIConfig{APIKeyEnvVar: "MY_API\tKEY"}, whitespaceError},
		{llmtypes.OpenAIConfig{APIKeyEnvVar: "MY_API_KEY\n"}, whitespaceError},
		{
			llmtypes.OpenAIConfig{Platform: "copilot", APIKeyEnvVar: "OPENAI_API_KEY"},
			"api_key_env_var is not supported when openai.platform is copilot",
		},
	} {
		err := validateCustomConfiguration(llmtypes.Config{OpenAI: &tt.config})
		assert.ErrorContainsf(t, err, tt.wantErr, "config: %+v", tt.config)
	}
}

func TestValidateCustomPricing(t *testing.T) {
	validate := func(price llmtypes.ModelPricing) error {
		cfg := &llmtypes.OpenAIConfig{Pricing: llmtypes.CustomPricing{"test-model": price}}
		return validateCustomConfiguration(llmtypes.Config{OpenAI: cfg})
	}
	assert.NoError(t, validate(llmtypes.ModelPricing{
		Input:                      0.001,
		Output:                     0.002,
		CachedInput:                0.0005,
		CacheWriteInput:            0.00125,
		LongContextInput:           0.002,
		LongContextOutput:          0.003,
		LongContextCachedInput:     0.001,
		LongContextCacheWriteInput: 0.0025,
		LongContextThreshold:       272000,
		ContextWindow:              128000,
	}))
	assert.NoError(t, validate(llmtypes.ModelPricing{ContextWindow: 1}), "zero prices are valid")
	assert.ErrorContains(t, validate(llmtypes.ModelPricing{}), "invalid context_window")

	for _, tt := range []struct {
		price   llmtypes.ModelPricing
		wantErr string
	}{
		{llmtypes.ModelPricing{Input: -1}, "invalid input pricing"},
		{llmtypes.ModelPricing{Output: -1}, "invalid output pricing"},
		{llmtypes.ModelPricing{CachedInput: -1}, "invalid cached_input pricing"},
		{llmtypes.ModelPricing{CacheWriteInput: -1}, "invalid cache_write_input pricing"},
		{llmtypes.ModelPricing{LongContextInput: -1}, "invalid long_context_input pricing"},
		{llmtypes.ModelPricing{LongContextOutput: -1}, "invalid long_context_output pricing"},
		{llmtypes.ModelPricing{LongContextCachedInput: -1}, "invalid long_context_cached_input pricing"},
		{llmtypes.ModelPricing{LongContextCacheWriteInput: -1}, "invalid long_context_cache_write_input pricing"},
		{llmtypes.ModelPricing{LongContextThreshold: -1}, "invalid long_context_threshold"},
	} {
		tt.price.ContextWindow = 128000
		assert.ErrorContains(t, validate(tt.price), tt.wantErr)
	}
}
