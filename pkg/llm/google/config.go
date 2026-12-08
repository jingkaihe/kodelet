package google

import (
	"os"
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

// ResolvePlatform returns the wire format for a profile. An explicit platform
// wins. Otherwise a configured project or location selects Vertex AI, as does
// GOOGLE_GENAI_USE_VERTEXAI, and the Gemini API is the default.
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

// GetConfiguredBaseURL returns an explicit endpoint override from configuration
// or the Google Gen AI SDK environment variable for the resolved platform.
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

// resolveAPIKey returns the API key for the configured platform. Vertex AI
// uses Application Default Credentials unless api_key_env_var is configured.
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

// clientConfig resolves explicit SDK settings so credentials, project, and
// endpoint selection do not depend on the SDK's implicit environment fallbacks.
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
			// Vertex AI express mode authenticates with an API key and cannot be
			// combined with a project or location.
			if strings.TrimSpace(google.Project) != "" || strings.TrimSpace(google.Location) != "" {
				return nil, "", errors.New("google.project and google.location cannot be combined with google.api_key_env_var on Vertex AI")
			}
			break
		}
		cc.Project = firstNonEmpty(google.Project, os.Getenv("GOOGLE_CLOUD_PROJECT"))
		if cc.Project == "" && GetConfiguredBaseURL(config) == "" {
			return nil, "", errors.New("google.project or GOOGLE_CLOUD_PROJECT is required for Vertex AI")
		}
		if cc.Project != "" {
			cc.Location = firstNonEmpty(google.Location, os.Getenv("GOOGLE_CLOUD_LOCATION"), os.Getenv("GOOGLE_CLOUD_REGION"), defaultVertexLocation)
		}
	}
	return cc, platform, nil
}

// thinkingLevel maps Kodelet reasoning effort to a Gemini thinking level.
func thinkingLevel(effort string) (genai.ThinkingLevel, error) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "medium":
		return genai.ThinkingLevelMedium, nil
	case "minimal":
		return genai.ThinkingLevelMinimal, nil
	case "low":
		return genai.ThinkingLevelLow, nil
	case "high":
		return genai.ThinkingLevelHigh, nil
	case "xhigh":
		return genai.ThinkingLevelXhigh, nil
	default:
		return "", errors.Errorf("reasoning_effort %q is not supported by the google provider; use minimal, low, medium, high or xhigh", effort)
	}
}
