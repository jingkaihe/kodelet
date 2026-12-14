package oaiconfig

import (
	"testing"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
			assert.Equal(t, tt.baseURL, DefaultBaseURL(tt.platform))
			assert.Equal(t, "OPENAI_API_KEY", APIKeyEnvVar(llmtypes.Config{OpenAI: &llmtypes.OpenAIConfig{Platform: tt.platform}}))
		})
	}
}

func TestNormalizeServiceTier(t *testing.T) {
	assert.Empty(t, ServiceTier(llmtypes.Config{}))
	for _, tt := range []struct {
		input, want llmtypes.OpenAIServiceTier
	}{
		{"fast", llmtypes.OpenAIServiceTierFast},
		{" Flex ", llmtypes.OpenAIServiceTierFlex},
		{"turbo", ""},
	} {
		cfg := llmtypes.Config{OpenAI: &llmtypes.OpenAIConfig{ServiceTier: tt.input}}
		assert.Equal(t, tt.want, ServiceTier(cfg), "tier %q", tt.input)
	}
}

func TestCustomCatalogDoesNotInheritOpenAIRates(t *testing.T) {
	t.Setenv("OPENAI_API_BASE", "")
	config := llmtypes.Config{OpenAI: &llmtypes.OpenAIConfig{Pricing: llmtypes.CustomPricing{}}}
	assert.Equal(t, "https://api.openai.com/v1", BaseURL(config))
	models, prices := Defaults(config)
	assert.Nil(t, models)
	assert.Nil(t, prices)
	assert.Nil(t, TierPricing(config, "fast"))

	for _, platform := range []string{"openai", " Codex "} {
		config.OpenAI.Platform = platform
		models, prices = Defaults(config)
		require.NotNil(t, models)
		require.NotEmpty(t, prices)
		clear(prices)
		assert.NotEmpty(t, TierPricing(config, "fast"), "overrides must not modify published rates")
	}
}

func TestSnapshotUsesEffectiveRouteWithoutChangingConfig(t *testing.T) {
	config := llmtypes.Config{OpenAI: &llmtypes.OpenAIConfig{
		Platform:     " CoDeX ",
		APIMode:      "chat-completions",
		ServiceTier:  " FAST ",
		APIKeyEnvVar: "CUSTOM_KEY",
		BaseURL:      "https://proxy.example",
	}}
	metadata := map[string]any{}
	snapshot := Snapshot(config, llmtypes.OpenAIAPIModeResponses, metadata)
	assert.Equal(t, map[string]any{"api_mode": "responses", "platform": "codex", "service_tier": "fast"}, metadata)
	assert.Equal(t, llmtypes.OpenAIAPIModeResponses, snapshot.OpenAI.APIMode)
	assert.Equal(t, "CUSTOM_KEY", APIKeyEnvVar(snapshot))
	mode, ok := ParseAPIMode(string(config.OpenAI.APIMode))
	require.True(t, ok)
	assert.Equal(t, llmtypes.OpenAIAPIModeChatCompletions, mode)
	mode, ok = ParseAPIMode(metadata["api_mode"].(string))
	require.True(t, ok)
	assert.Equal(t, snapshot.OpenAI.APIMode, mode)
	_, ok = ParseAPIMode("unsupported")
	assert.False(t, ok)
	t.Setenv("OPENAI_API_BASE", "")
	assert.Equal(t, "https://proxy.example", BaseURL(snapshot))
	t.Setenv("OPENAI_API_BASE", "https://env.example")
	assert.Equal(t, "https://env.example", BaseURL(snapshot))
}
