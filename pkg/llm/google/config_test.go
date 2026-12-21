package google

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

// clearGoogleEnv isolates tests from host credentials and SDK settings.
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

func TestClientConfig(t *testing.T) {
	vertex := genai.BackendVertexAI
	gemini := genai.BackendGeminiAPI
	tests := []struct {
		name    string
		google  *llmtypes.GoogleConfig
		env     map[string]string
		want    genai.ClientConfig
		wantErr string
	}{
		{name: "Gemini API needs a key", wantErr: "GEMINI_API_KEY or GOOGLE_API_KEY"},
		{
			name: "Gemini API prefers GEMINI_API_KEY",
			env:  map[string]string{"GOOGLE_API_KEY": "google-key", "GEMINI_API_KEY": "gemini-key"},
			want: genai.ClientConfig{Backend: gemini, APIKey: "gemini-key"},
		},
		{
			name: "gateway",
			google: &llmtypes.GoogleConfig{
				Platform:     "gemini",
				BaseURL:      "https://gateway.example.com",
				APIKeyEnvVar: "GATEWAY_KEY",
				APIVersion:   "v1beta",
			},
			env: map[string]string{"GATEWAY_KEY": "gateway-key"},
			want: genai.ClientConfig{Backend: gemini, APIKey: "gateway-key", HTTPOptions: genai.HTTPOptions{
				BaseURL:    "https://gateway.example.com",
				APIVersion: "v1beta",
			}},
		},
		{name: "missing custom key", google: &llmtypes.GoogleConfig{APIKeyEnvVar: "MISSING_KEY"}, wantErr: "MISSING_KEY environment variable is required"},
		{
			name:    "Gemini API rejects a project",
			google:  &llmtypes.GoogleConfig{Platform: "gemini", Project: "demo"},
			env:     map[string]string{"GEMINI_API_KEY": "gemini-key"},
			wantErr: "only supported when google.platform is vertex",
		},
		{name: "Vertex AI needs a project", google: &llmtypes.GoogleConfig{Platform: "vertex"}, wantErr: "google.project or GOOGLE_CLOUD_PROJECT is required"},
		{
			name:   "Vertex AI uses ADC in the global location by default",
			google: &llmtypes.GoogleConfig{Platform: "vertex"},
			env:    map[string]string{"GOOGLE_CLOUD_PROJECT": "env-project", "GOOGLE_API_KEY": "ignored"},
			want:   genai.ClientConfig{Backend: vertex, Project: "env-project", Location: "global"},
		},
		{
			name:   "configured project wins over the environment",
			google: &llmtypes.GoogleConfig{Project: "config-project"},
			env:    map[string]string{"GOOGLE_CLOUD_PROJECT": "env-project", "GOOGLE_CLOUD_LOCATION": "eu"},
			want:   genai.ClientConfig{Backend: vertex, Project: "config-project", Location: "eu"},
		},
		{
			name:   "Vertex AI express mode",
			google: &llmtypes.GoogleConfig{Platform: "vertex", APIKeyEnvVar: "VERTEX_KEY"},
			env:    map[string]string{"VERTEX_KEY": "vertex-key", "GOOGLE_CLOUD_PROJECT": "env-project"},
			want:   genai.ClientConfig{Backend: vertex, APIKey: "vertex-key"},
		},
		{
			name:    "express mode rejects a project",
			google:  &llmtypes.GoogleConfig{Platform: "vertex", APIKeyEnvVar: "VERTEX_KEY", Project: "demo"},
			env:     map[string]string{"VERTEX_KEY": "vertex-key"},
			wantErr: "cannot be combined with google.api_key_env_var",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearGoogleEnv(t)
			for name, value := range tc.env {
				t.Setenv(name, value)
			}
			cc, _, err := clientConfig(googleTestConfig(tc.google))
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, *cc)
		})
	}
}

func TestClientSendsOnlyConfiguredAPIKey(t *testing.T) {
	var gotKey, gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotPath = r.Header.Get("x-goog-api-key"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}]}`))
	}))
	t.Cleanup(server.Close)

	for _, tc := range []struct {
		name    string
		google  llmtypes.GoogleConfig
		wantKey string
	}{
		{name: "Vertex AI proxy", google: llmtypes.GoogleConfig{Platform: "vertex", BaseURL: server.URL}},
		{name: "Gemini API gateway", google: llmtypes.GoogleConfig{Platform: "gemini", BaseURL: server.URL, APIKeyEnvVar: "GATEWAY_KEY"}, wantKey: "gateway-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearGoogleEnv(t)
			t.Setenv("GEMINI_API_KEY", "environment-key")
			t.Setenv("GATEWAY_KEY", "gateway-key")
			cc, _, err := clientConfig(googleTestConfig(&tc.google))
			require.NoError(t, err)
			client, err := genai.NewClient(t.Context(), cc)
			require.NoError(t, err)

			_, err = client.Models.GenerateContent(t.Context(), "gemini-4-neon", genai.Text("hi"), nil)
			require.NoError(t, err)
			assert.Equal(t, tc.wantKey, gotKey)
			assert.NotContains(t, gotPath, "projects/")
		})
	}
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
	for _, tc := range []struct {
		effort, model string
		want          genai.ThinkingLevel
	}{
		{effort: "", model: "gemini-4-neon", want: genai.ThinkingLevelMedium},
		{effort: "minimal", model: "gemini-helium", want: genai.ThinkingLevelMinimal},
		{effort: "minimal", model: "gemini-4-hydrogen", want: genai.ThinkingLevelLow},
		{effort: "minimal", model: "gateway-model", want: genai.ThinkingLevelMinimal},
		{effort: "low", model: "gemini-4-neon", want: genai.ThinkingLevelLow},
		{effort: "high", model: "gemini-3.8-flash", want: genai.ThinkingLevelHigh},
		{effort: "XHIGH", model: "gemini-4-hydrogen", want: genai.ThinkingLevelXhigh},
		{effort: "xhigh", model: "gemini-helium", want: genai.ThinkingLevelXhigh},
		{effort: "xhigh", model: "gateway-model", want: genai.ThinkingLevelXhigh},
		{effort: "xhigh", model: "gemini-4-carbon", want: genai.ThinkingLevelHigh},
		{effort: "xhigh", model: "gemini-3.8-flash", want: genai.ThinkingLevelHigh},
	} {
		level, err := thinkingLevel(tc.effort, tc.model)
		require.NoError(t, err, tc)
		assert.Equal(t, tc.want, level, tc)
	}
	for _, effort := range []string{"none", "max"} {
		_, err := thinkingLevel(effort, "gemini-4-neon")
		require.ErrorContains(t, err, "not supported by the google provider", effort)
	}
}

func TestModelPricing(t *testing.T) {
	december := time.Date(2026, time.December, 9, 0, 0, 0, 0, time.UTC)
	january := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		model                 string
		at                    time.Time
		input, cached, output float64 // dollars per million tokens
	}{
		{model: "gemini-4-neon", at: december, input: 3, cached: 0.15, output: 15},
		{model: "gemini-4-hydrogen", at: december, input: 1.5, cached: 0.075, output: 7.5},
		{model: "gemini-helium", at: december, input: 1.5, cached: 0.075, output: 7.5},
		{model: "gemini-4-carbon", at: december, input: 4, cached: 0.2, output: 20},
		{model: "gemini-3.8-flash", at: december, input: 0.75, cached: 0.075, output: 3.75},
		{model: "gemini-3.8-flash", at: january, input: 1.5, cached: 0.15, output: 7.5},
	} {
		pricing := modelPricing(llmtypes.Config{}, tc.model, tc.at)
		assert.InDelta(t, tc.input/1e6, pricing.Input, 1e-15, tc.model)
		assert.InDelta(t, tc.cached/1e6, pricing.CachedInput, 1e-15, tc.model)
		assert.InDelta(t, tc.output/1e6, pricing.Output, 1e-15, tc.model)
		assert.Equal(t, 1_048_576, pricing.ContextWindow, tc.model)
	}

	custom := googleTestConfig(&llmtypes.GoogleConfig{Pricing: map[string]llmtypes.ModelPricing{
		"gemini-3.8-flash": {Input: 0.000004, ContextWindow: 200_000},
	}})
	assert.Equal(t, llmtypes.ModelPricing{Input: 0.000004, ContextWindow: 200_000}, modelPricing(custom, "gemini-3.8-flash", december))
	assert.Equal(t, llmtypes.ModelPricing{ContextWindow: defaultContextWindow}, modelPricing(custom, "unknown", december))
}
