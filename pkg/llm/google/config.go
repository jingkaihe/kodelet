package google

import (
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/pkg/errors"
	"google.golang.org/genai"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

const (
	// PlatformGemini selects the Gemini API wire format and default endpoint.
	PlatformGemini = "gemini"
	// PlatformVertex selects the Vertex AI wire format and default endpoint.
	PlatformVertex = "vertex"

	defaultModel          = "gemini-4-neon"
	defaultVertexLocation = "global"
)

func googleConfig(config llmtypes.Config) llmtypes.GoogleConfig {
	if config.Google == nil {
		return llmtypes.GoogleConfig{}
	}
	return *config.Google
}

// ResolvePlatform returns the configured platform. Otherwise a project, location
// or GOOGLE_GENAI_USE_VERTEXAI selects Vertex AI, and the Gemini API is the default.
func ResolvePlatform(config llmtypes.Config) (string, error) {
	google := googleConfig(config)
	switch platform := strings.ToLower(strings.TrimSpace(google.Platform)); platform {
	case PlatformGemini, PlatformVertex:
		return platform, nil
	case "":
	default:
		return "", errors.Errorf("unsupported google.platform %q; use gemini or vertex", google.Platform)
	}
	if strings.TrimSpace(google.Project) != "" || strings.TrimSpace(google.Location) != "" {
		return PlatformVertex, nil
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GOOGLE_GENAI_USE_VERTEXAI"))) {
	case "1", "true":
		return PlatformVertex, nil
	}
	return PlatformGemini, nil
}

// GetConfiguredBaseURL returns the endpoint override from configuration or the SDK environment.
func GetConfiguredBaseURL(config llmtypes.Config) string {
	if baseURL := strings.TrimSpace(googleConfig(config).BaseURL); baseURL != "" {
		return baseURL
	}
	platform, err := ResolvePlatform(config)
	if err != nil {
		return ""
	}
	if platform == PlatformVertex {
		return strings.TrimSpace(os.Getenv("GOOGLE_VERTEX_BASE_URL"))
	}
	return strings.TrimSpace(os.Getenv("GOOGLE_GEMINI_BASE_URL"))
}

// resolveAPIKey returns "" for Vertex AI, which uses ADC unless api_key_env_var is set.
func resolveAPIKey(config llmtypes.Config, platform string) (string, error) {
	if envVar := strings.TrimSpace(googleConfig(config).APIKeyEnvVar); envVar != "" {
		key := strings.TrimSpace(os.Getenv(envVar))
		if key == "" {
			return "", errors.Errorf("%s environment variable is required", envVar)
		}
		return key, nil
	}
	if platform == PlatformVertex {
		return "", nil
	}
	for _, envVar := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"} {
		if key := strings.TrimSpace(os.Getenv(envVar)); key != "" {
			return key, nil
		}
	}
	return "", errors.New("GEMINI_API_KEY or GOOGLE_API_KEY environment variable is required for the Gemini API; set google.api_key_env_var to use another variable")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

// clientConfig sets credentials and project explicitly instead of relying on SDK environment fallbacks.
func clientConfig(config llmtypes.Config) (*genai.ClientConfig, string, error) {
	platform, err := ResolvePlatform(config)
	if err != nil {
		return nil, "", err
	}
	google := googleConfig(config)
	apiKey, err := resolveAPIKey(config, platform)
	if err != nil {
		return nil, "", err
	}
	baseURL := strings.TrimSpace(google.BaseURL)
	cc := &genai.ClientConfig{
		APIKey: apiKey,
		HTTPOptions: genai.HTTPOptions{
			BaseURL:    baseURL,
			APIVersion: strings.TrimSpace(google.APIVersion),
		},
	}

	switch platform {
	case PlatformGemini:
		if strings.TrimSpace(google.Project) != "" || strings.TrimSpace(google.Location) != "" {
			return nil, "", errors.New("google.project and google.location are only supported when google.platform is vertex")
		}
		cc.Backend = genai.BackendGeminiAPI
	case PlatformVertex:
		cc.Backend = genai.BackendVertexAI
		if apiKey != "" {
			// Express mode authenticates with the key alone.
			if strings.TrimSpace(google.Project) != "" || strings.TrimSpace(google.Location) != "" {
				return nil, "", errors.New("google.project and google.location cannot be combined with google.api_key_env_var on Vertex AI")
			}
			break
		}
		cc.Project = firstNonEmpty(google.Project, os.Getenv("GOOGLE_CLOUD_PROJECT"))
		switch {
		case cc.Project != "":
			cc.Location = firstNonEmpty(google.Location, os.Getenv("GOOGLE_CLOUD_LOCATION"), os.Getenv("GOOGLE_CLOUD_REGION"), defaultVertexLocation)
		case GetConfiguredBaseURL(config) != "":
			// The proxy authenticates requests, but the SDK would send it
			// GEMINI_API_KEY or GOOGLE_API_KEY from the environment.
			cc.HTTPClient = &http.Client{Transport: withoutAPIKey{base: http.DefaultTransport}}
		default:
			return nil, "", errors.New("google.project or GOOGLE_CLOUD_PROJECT is required for Vertex AI")
		}
	}
	return cc, platform, nil
}

// withoutAPIKey removes the API key header from requests.
type withoutAPIKey struct{ base http.RoundTripper }

func (t withoutAPIKey) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("x-goog-api-key") != "" {
		req = req.Clone(req.Context())
		req.Header.Del("x-goog-api-key")
	}
	return t.base.RoundTrip(req)
}

// thinkingLevel maps reasoning effort to a Gemini thinking level, using low for
// models without minimal and high for models without xhigh.
func thinkingLevel(effort, model string) (genai.ThinkingLevel, error) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "minimal":
		if slices.Contains(llmtypes.ModelReasoningEfforts(ProviderName, model), "minimal") {
			return genai.ThinkingLevelMinimal, nil
		}
		return genai.ThinkingLevelLow, nil
	case "", "medium":
		return genai.ThinkingLevelMedium, nil
	case "low":
		return genai.ThinkingLevelLow, nil
	case "high":
		return genai.ThinkingLevelHigh, nil
	case "xhigh":
		if slices.Contains(llmtypes.ModelReasoningEfforts(ProviderName, model), "xhigh") {
			return genai.ThinkingLevelXhigh, nil
		}
		return genai.ThinkingLevelHigh, nil
	default:
		return "", errors.Errorf("reasoning_effort %q is not supported by the google provider; use minimal, low, medium, high or xhigh", effort)
	}
}
