package google

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

// clearGoogleEnv isolates tests from credentials and SDK settings on the host.
func clearGoogleEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"GOOGLE_CLOUD_PROJECT",
		"GOOGLE_CLOUD_LOCATION",
		"GOOGLE_CLOUD_REGION",
		"GOOGLE_GENAI_USE_VERTEXAI",
		"GOOGLE_GEMINI_BASE_URL",
		"GOOGLE_VERTEX_BASE_URL",
	} {
		t.Setenv(name, "")
	}
}

func googleTestConfig(google *llmtypes.GoogleConfig) llmtypes.Config {
	return llmtypes.Config{Provider: "google", Model: "gemini-4-neon", Google: google}
}

func TestResolvePlatform(t *testing.T) {
	clearGoogleEnv(t)
	tests := []struct {
		name    string
		google  *llmtypes.GoogleConfig
		env     string
		want    string
		wantErr string
	}{
		{name: "defaults to the Gemini API", want: PlatformGemini},
		{name: "explicit platform", google: &llmtypes.GoogleConfig{Platform: " Vertex "}, want: PlatformVertex},
		{name: "project selects Vertex AI", google: &llmtypes.GoogleConfig{Project: "demo"}, want: PlatformVertex},
		{name: "location selects Vertex AI", google: &llmtypes.GoogleConfig{Location: "eu"}, want: PlatformVertex},
		{name: "SDK environment selects Vertex AI", env: "true", want: PlatformVertex},
		{name: "explicit platform wins over environment", google: &llmtypes.GoogleConfig{Platform: "gemini"}, env: "1", want: PlatformGemini},
		{name: "unknown platform", google: &llmtypes.GoogleConfig{Platform: "copilot"}, wantErr: "unsupported google.platform"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOOGLE_GENAI_USE_VERTEXAI", tc.env)
			platform, err := ResolvePlatform(googleTestConfig(tc.google))
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, platform)
		})
	}
}

func TestClientConfigGeminiAPI(t *testing.T) {
	clearGoogleEnv(t)

	_, _, err := clientConfig(googleTestConfig(nil))
	require.ErrorContains(t, err, "GEMINI_API_KEY or GOOGLE_API_KEY")

	t.Setenv("GOOGLE_API_KEY", "google-key")
	cc, platform, err := clientConfig(googleTestConfig(nil))
	require.NoError(t, err)
	assert.Equal(t, PlatformGemini, platform)
	assert.Equal(t, genai.BackendGeminiAPI, cc.Backend)
	assert.Equal(t, "google-key", cc.APIKey)

	t.Setenv("GEMINI_API_KEY", "gemini-key")
	cc, _, err = clientConfig(googleTestConfig(nil))
	require.NoError(t, err)
	assert.Equal(t, "gemini-key", cc.APIKey, "GEMINI_API_KEY takes precedence")

	t.Setenv("GATEWAY_KEY", "gateway-key")
	cc, _, err = clientConfig(googleTestConfig(&llmtypes.GoogleConfig{
		Platform:     "gemini",
		BaseURL:      "https://gateway.example.com/google",
		APIKeyEnvVar: "GATEWAY_KEY",
		APIVersion:   "v1beta",
	}))
	require.NoError(t, err)
	assert.Equal(t, "gateway-key", cc.APIKey)
	assert.Equal(t, "https://gateway.example.com/google", cc.HTTPOptions.BaseURL)
	assert.Equal(t, "v1beta", cc.HTTPOptions.APIVersion)

	_, _, err = clientConfig(googleTestConfig(&llmtypes.GoogleConfig{APIKeyEnvVar: "MISSING_GATEWAY_KEY"}))
	require.ErrorContains(t, err, "MISSING_GATEWAY_KEY environment variable is required")

	_, _, err = clientConfig(googleTestConfig(&llmtypes.GoogleConfig{Platform: "gemini", Project: "demo"}))
	require.ErrorContains(t, err, "only supported when google.platform is vertex")
}

func TestClientConfigVertexAI(t *testing.T) {
	clearGoogleEnv(t)
	vertex := &llmtypes.GoogleConfig{Platform: "vertex"}

	_, _, err := clientConfig(googleTestConfig(vertex))
	require.ErrorContains(t, err, "google.project or GOOGLE_CLOUD_PROJECT is required")

	t.Setenv("GOOGLE_CLOUD_PROJECT", "env-project")
	t.Setenv("GOOGLE_API_KEY", "ignored-for-adc")
	cc, platform, err := clientConfig(googleTestConfig(vertex))
	require.NoError(t, err)
	assert.Equal(t, PlatformVertex, platform)
	assert.Equal(t, genai.BackendVertexAI, cc.Backend)
	assert.Equal(t, "env-project", cc.Project)
	assert.Equal(t, "global", cc.Location, "Gemini 4 models are served from the global endpoint by default")
	assert.Empty(t, cc.APIKey, "Vertex AI uses Application Default Credentials without api_key_env_var")

	t.Setenv("GOOGLE_CLOUD_LOCATION", "eu")
	cc, _, err = clientConfig(googleTestConfig(&llmtypes.GoogleConfig{Project: "config-project"}))
	require.NoError(t, err)
	assert.Equal(t, "config-project", cc.Project)
	assert.Equal(t, "eu", cc.Location)

	cc, _, err = clientConfig(googleTestConfig(&llmtypes.GoogleConfig{Project: "config-project", Location: "us"}))
	require.NoError(t, err)
	assert.Equal(t, "us", cc.Location)
}

func TestClientConfigVertexExpressModeAndProxy(t *testing.T) {
	clearGoogleEnv(t)
	t.Setenv("VERTEX_KEY", "vertex-key")

	cc, _, err := clientConfig(googleTestConfig(&llmtypes.GoogleConfig{Platform: "vertex", APIKeyEnvVar: "VERTEX_KEY"}))
	require.NoError(t, err)
	assert.Equal(t, "vertex-key", cc.APIKey)
	assert.Empty(t, cc.Project)
	assert.Empty(t, cc.Location)

	_, _, err = clientConfig(googleTestConfig(&llmtypes.GoogleConfig{Platform: "vertex", APIKeyEnvVar: "VERTEX_KEY", Project: "demo"}))
	require.ErrorContains(t, err, "cannot be combined with google.api_key_env_var")

	// A proxy that authenticates on the caller's behalf needs neither a project
	// nor Google credentials.
	cc, _, err = clientConfig(googleTestConfig(&llmtypes.GoogleConfig{Platform: "vertex", BaseURL: "https://vertex-proxy.example.com"}))
	require.NoError(t, err)
	assert.Empty(t, cc.Project)
	assert.Empty(t, cc.APIKey)
	assert.Equal(t, "https://vertex-proxy.example.com", cc.HTTPOptions.BaseURL)
}

func TestGetConfiguredBaseURL(t *testing.T) {
	clearGoogleEnv(t)
	assert.Empty(t, GetConfiguredBaseURL(googleTestConfig(nil)))

	t.Setenv("GOOGLE_GEMINI_BASE_URL", "https://gemini.example.com")
	t.Setenv("GOOGLE_VERTEX_BASE_URL", "https://vertex.example.com")
	assert.Equal(t, "https://gemini.example.com", GetConfiguredBaseURL(googleTestConfig(nil)))
	assert.Equal(t, "https://vertex.example.com", GetConfiguredBaseURL(googleTestConfig(&llmtypes.GoogleConfig{Platform: "vertex"})))
	assert.Equal(t, "https://config.example.com", GetConfiguredBaseURL(googleTestConfig(&llmtypes.GoogleConfig{BaseURL: "https://config.example.com"})))
}

func TestThinkingLevel(t *testing.T) {
	for effort, want := range map[string]genai.ThinkingLevel{
		"":        genai.ThinkingLevelMedium,
		"minimal": genai.ThinkingLevelMinimal,
		"low":     genai.ThinkingLevelLow,
		"medium":  genai.ThinkingLevelMedium,
		"high":    genai.ThinkingLevelHigh,
		"XHIGH":   genai.ThinkingLevelXhigh,
	} {
		level, err := thinkingLevel(effort)
		require.NoError(t, err, effort)
		assert.Equal(t, want, level, effort)
	}
	for _, effort := range []string{"none", "max"} {
		_, err := thinkingLevel(effort)
		require.ErrorContains(t, err, "not supported by the google provider", effort)
	}
}

func TestModelPricing(t *testing.T) {
	config := googleTestConfig(&llmtypes.GoogleConfig{Pricing: map[string]llmtypes.ModelPricing{
		"gateway-model": {Input: 0.000001, Output: 0.000002},
		"gemini-4-neon": {Input: 0.000004, Output: 0.000016, ContextWindow: 200_000},
	}})

	neon := modelPricing(llmtypes.Config{}, "gemini-4-neon")
	assert.InDelta(t, 0.000003, neon.Input, 1e-12)
	assert.InDelta(t, 0.00000015, neon.CachedInput, 1e-12)
	assert.InDelta(t, 0.000015, neon.Output, 1e-12)
	assert.Equal(t, 1_048_576, neon.ContextWindow)

	assert.Equal(t, 200_000, modelPricing(config, "gemini-4-neon").ContextWindow, "custom pricing takes precedence")
	assert.Equal(t, defaultContextWindow, modelPricing(config, "gateway-model").ContextWindow)
	assert.Equal(t, llmtypes.ModelPricing{ContextWindow: defaultContextWindow}, modelPricing(llmtypes.Config{}, "unknown"))

	assert.Equal(t, []string{"gemini-4-neon"}, BuiltinModels())
	assert.Equal(t, []string{"gateway-model", "gemini-4-neon"}, ConfiguredPricingModels(config))
}
