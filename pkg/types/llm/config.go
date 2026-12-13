package llm

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/pkg/errors"
)

// AnthropicAPIAccess defines the mode for Anthropic API access
type AnthropicAPIAccess string

// ToolMode defines how the agent can interact with project files.
type ToolMode string

// SystemInformation is the model-facing execution environment metadata pinned for a run.
type SystemInformation struct {
	IsGitRepo bool   `json:"isGitRepo"`
	Platform  string `json:"platform"`
	OSVersion string `json:"osVersion"`
	Date      string `json:"date"`
}

// Clone returns a copy safe for retention by another run-scoped component.
func (i *SystemInformation) Clone() *SystemInformation {
	if i == nil {
		return nil
	}
	cloned := *i
	return &cloned
}

const (
	// MinBashTimeout is the minimum timeout a bash tool call can request.
	MinBashTimeout = 10 * time.Second

	// DefaultBashTimeout is the default maximum timeout for bash tool calls.
	DefaultBashTimeout = 120 * time.Second

	// DefaultOpenAIStreamIdleTimeout is the default idle timeout for Responses API streams.
	DefaultOpenAIStreamIdleTimeout = 5 * time.Minute
	// MinOpenAIStreamIdleTimeout rejects unit mistakes such as a bare 300,
	// which YAML decodes as 300 nanoseconds.
	MinOpenAIStreamIdleTimeout = time.Second
	// DefaultOpenAIStreamMaxRetries is the default Responses stream retry budget per transport.
	DefaultOpenAIStreamMaxRetries = 5
	// MaxOpenAIStreamMaxRetries caps configured Responses stream retries.
	MaxOpenAIStreamMaxRetries = 100

	// AnthropicAPIAccessAuto uses subscription auth if available, then falls back to API key
	AnthropicAPIAccessAuto AnthropicAPIAccess = "auto"
	// AnthropicAPIAccessSubscription forces use of subscription-based OAuth auth only
	AnthropicAPIAccessSubscription AnthropicAPIAccess = "subscription"
	// AnthropicAPIAccessAPIKey forces use of API key-based auth only
	AnthropicAPIAccessAPIKey AnthropicAPIAccess = "api-key"

	// ToolModeFull allows the standard direct file tools.
	ToolModeFull ToolMode = "full"
	// ToolModePatch restricts file operations to apply_patch plus search/navigation tools.
	ToolModePatch ToolMode = "patch"

	// DefaultCompactRatio is the default context window utilization threshold for automatic compaction.
	DefaultCompactRatio = 0.8
)

const (
	// ClockToolsAuto enables clock_now and clock_sleep except for Anthropic and Google.
	ClockToolsAuto = "auto"
	// ClockToolsOn enables clock_now and clock_sleep for every provider.
	ClockToolsOn = "on"
	// ClockToolsOff disables clock_now and clock_sleep.
	ClockToolsOff = "off"
)

// ValidClockTools reports whether mode is a clock_tools setting; empty means auto.
func ValidClockTools(mode string) bool {
	switch mode {
	case "", ClockToolsAuto, ClockToolsOn, ClockToolsOff:
		return true
	}
	return false
}

// ClockToolsEnabled reports whether clock_now and clock_sleep are available to the run.
func (c Config) ClockToolsEnabled() bool {
	switch c.ClockTools {
	case ClockToolsOn:
		return true
	case ClockToolsOff:
		return false
	}
	switch strings.ToLower(strings.TrimSpace(c.Provider)) {
	case "anthropic", "google":
		return false
	default:
		return true
	}
}

// IsPatchMode reports whether the tool mode should use apply_patch-only workflows.
func (m ToolMode) IsPatchMode() bool {
	return m == ToolModePatch
}

// Config holds the configuration for the LLM client
type Config struct {
	Provider                string             `mapstructure:"provider" json:"provider" yaml:"provider"`       // Provider is the LLM provider (anthropic, openai)
	Model                   string             `mapstructure:"model" json:"model" yaml:"model"`                // Model is the main driver
	WeakModel               string             `mapstructure:"weak_model" json:"weak_model" yaml:"weak_model"` // WeakModel is the less capable but faster model to use
	MaxTokens               int                `mapstructure:"max_tokens" json:"max_tokens" yaml:"max_tokens"`
	WeakModelMaxTokens      int                `mapstructure:"weak_model_max_tokens" json:"weak_model_max_tokens" yaml:"weak_model_max_tokens"`                                 // WeakModelMaxTokens is the maximum tokens for the weak model
	ThinkingBudgetTokens    int                `mapstructure:"thinking_budget_tokens" json:"thinking_budget_tokens" yaml:"thinking_budget_tokens"`                              // ThinkingBudgetTokens is sent as Anthropic manual budget_tokens on non-adaptive Claude models; adaptive Claude models ignore it
	ReasoningEffort         string             `mapstructure:"reasoning_effort" json:"reasoning_effort" yaml:"reasoning_effort"`                                                // ReasoningEffort controls supported provider effort settings (e.g. OpenAI reasoning models, Anthropic adaptive thinking models where "none" disables adaptive thinking)
	AllowedReasoningEfforts []string           `mapstructure:"allowed_reasoning_efforts" json:"allowed_reasoning_efforts,omitempty" yaml:"allowed_reasoning_efforts,omitempty"` // AllowedReasoningEfforts restricts selectable reasoning efforts (empty means unrestricted)
	AllowedDomainsFile      string             `mapstructure:"allowed_domains_file" json:"allowed_domains_file" yaml:"allowed_domains_file"`                                    // AllowedDomainsFile is the path to the file containing allowed domains for web_fetch tool
	AllowedTools            []string           `mapstructure:"allowed_tools" json:"allowed_tools" yaml:"allowed_tools"`                                                         // AllowedTools is a list of allowed tools for the main agent (empty means use defaults)
	WorkingDirectory        string             `mapstructure:"working_directory" json:"working_directory" yaml:"working_directory"`
	ToolMode                ToolMode           `mapstructure:"tool_mode" json:"tool_mode" yaml:"tool_mode"`                                    // ToolMode controls file-interaction behavior (e.g. full or patch)
	CodeMode                string             `mapstructure:"code_mode" json:"code_mode,omitempty" yaml:"code_mode,omitempty"`                // Runner-owned code execution: off (default), on, or only.
	ClockTools              string             `mapstructure:"clock_tools" json:"clock_tools,omitempty" yaml:"clock_tools,omitempty"`          // Runner-owned clock_now/clock_sleep selection: auto (default), on, or off.
	AnthropicAPIAccess      AnthropicAPIAccess `mapstructure:"anthropic_api_access" json:"anthropic_api_access" yaml:"anthropic_api_access"`   // AnthropicAPIAccess controls how to authenticate with Anthropic API
	AnthropicAccount        string             `mapstructure:"anthropic_account" json:"anthropic_account" yaml:"anthropic_account"`            // AnthropicAccount specifies which Anthropic subscription account to use
	Aliases                 map[string]string  `mapstructure:"aliases" json:"aliases,omitempty" yaml:"aliases,omitempty"`                      // Aliases maps short model names to full model names
	ModelAliasesResolved    bool               `mapstructure:"-" json:"-" yaml:"-"`                                                            // ModelAliasesResolved prevents effective model names from being resolved as aliases again
	Retry                   RetryConfig        `mapstructure:"retry" json:"retry" yaml:"retry"`                                                // Retry configuration for API calls
	Sysprompt               string             `mapstructure:"sysprompt" json:"sysprompt,omitempty" yaml:"sysprompt,omitempty"`                // Sysprompt is the path to a custom system prompt template file
	SyspromptContent        string             `mapstructure:"-" json:"-" yaml:"-"`                                                            // SyspromptContent is an in-memory custom system prompt supplied by an agent environment
	SyspromptInline         bool               `mapstructure:"-" json:"-" yaml:"-"`                                                            // SyspromptInline distinguishes an intentionally empty in-memory custom template
	SyspromptArgs           map[string]string  `mapstructure:"sysprompt_args" json:"sysprompt_args,omitempty" yaml:"sysprompt_args,omitempty"` // SyspromptArgs are custom template arguments for system prompt rendering
	SystemInformation       *SystemInformation `mapstructure:"-" json:"-" yaml:"-"`                                                            // SystemInformation is transient model-facing metadata supplied by the active agent environment
	Bash                    *BashConfig        `mapstructure:"bash" json:"bash,omitempty" yaml:"bash,omitempty"`                               // Bash contains bash tool configuration

	// Profile system configuration
	Profile          string `mapstructure:"profile" json:"profile,omitempty" yaml:"profile,omitempty"` // Active model profile name
	ExtensionProfile bool   `mapstructure:"-" json:"-" yaml:"-"`
	// ExtensionToolMode preserves an explicitly declared extension preference; nil inherits the runner's mode.
	ExtensionToolMode   *ToolMode                `mapstructure:"-" json:"-" yaml:"-"`
	Profiles            map[string]ProfileConfig `mapstructure:"profiles" json:"profiles,omitempty" yaml:"profiles,omitempty"`                                     // Named model configuration profiles
	EnvironmentProfiles map[string]ProfileConfig `mapstructure:"environment_profiles" json:"environment_profiles,omitempty" yaml:"environment_profiles,omitempty"` // Named runner-local environment profiles

	// Provider-specific configurations
	OpenAI    *OpenAIConfig    `mapstructure:"openai" json:"openai,omitempty" yaml:"openai,omitempty"`          // OpenAI-specific configuration including compatible providers
	Anthropic *AnthropicConfig `mapstructure:"anthropic" json:"anthropic,omitempty" yaml:"anthropic,omitempty"` // Anthropic-specific configuration including compatible providers
	Google    *GoogleConfig    `mapstructure:"google" json:"google,omitempty" yaml:"google,omitempty"`          // Google Gen AI configuration for the Gemini API and Vertex AI

	// Skills configuration
	Skills *SkillsConfig `mapstructure:"skills" json:"skills,omitempty" yaml:"skills,omitempty"` // Skills configuration for agentic skills system

	// Context configuration
	Context *ContextConfig `mapstructure:"context" json:"context,omitempty" yaml:"context,omitempty"` // Context configuration for context file discovery

	// Runtime feature toggle configuration
	RecipeToolRestriction bool              `mapstructure:"-" json:"-" yaml:"-"`                                                                // AllowedTools came from this turn's recipe, not simply a saved recipe name.
	ExtensionSettings     map[string]any    `mapstructure:"extensions" json:"-" yaml:"-"`                                                       // ExtensionSettings is the configuration projection used before constructing a runtime
	Extensions            any               `mapstructure:"-" json:"-" yaml:"-"`                                                                // Extensions is the active extension runtime for lifecycle events
	ExecutionOptions      *ExecutionOptions `mapstructure:"-" json:"-" yaml:"-"`                                                                // ExecutionOptions is the immutable request-scoped execution contract, never persisted as configuration.
	EnableFSSearchTools   bool              `mapstructure:"enable_fs_search_tools" json:"enable_fs_search_tools" yaml:"enable_fs_search_tools"` // Default glob/grep selection; ExecutionOptions carries explicit feature restrictions.
	RecipeName            string            `mapstructure:"recipe_name" json:"recipe_name" yaml:"recipe_name"`                                  // RecipeName is the active recipe/fragment name for extension context metadata
	CompactRatio          float64           `mapstructure:"compact_ratio" json:"compact_ratio" yaml:"compact_ratio"`                            // CompactRatio is the context utilization threshold for automatic compaction (>0.0-1.0)
}

// Clone copies mutable settings while retaining opaque runtime identity. It is
// used at run boundaries so per-run restrictions cannot mutate shared config.
func (c Config) Clone() Config {
	c.AllowedTools = slices.Clone(c.AllowedTools)
	c.AllowedReasoningEfforts = slices.Clone(c.AllowedReasoningEfforts)
	c.Aliases = maps.Clone(c.Aliases)
	c.SyspromptArgs = maps.Clone(c.SyspromptArgs)
	c.SystemInformation = c.SystemInformation.Clone()
	c.ExecutionOptions = c.ExecutionOptions.Clone()
	c.ExtensionToolMode = cloneOption(c.ExtensionToolMode)
	c.ExtensionSettings = cloneConfigMap(c.ExtensionSettings)
	c.Profiles = cloneProfiles(c.Profiles)
	c.EnvironmentProfiles = cloneProfiles(c.EnvironmentProfiles)
	if c.OpenAI != nil {
		openAI := *c.OpenAI
		openAI.EnableSearch = cloneOption(openAI.EnableSearch)
		openAI.WebSocketMode = cloneOption(openAI.WebSocketMode)
		openAI.StreamMaxRetries = cloneOption(openAI.StreamMaxRetries)
		openAI.Models = cloneCustomModels(openAI.Models)
		openAI.Pricing = cloneModelPricing(openAI.Pricing)
		c.OpenAI = &openAI
	}
	c.Anthropic = cloneOption(c.Anthropic)
	if c.Google != nil {
		google := *c.Google
		google.Pricing = cloneModelPricing(google.Pricing)
		c.Google = &google
	}
	c.Bash = cloneOption(c.Bash)
	if c.Skills != nil {
		skills := *c.Skills
		skills.Allowed = slices.Clone(skills.Allowed)
		c.Skills = &skills
	}
	if c.Context != nil {
		c.Context = &ContextConfig{Patterns: slices.Clone(c.Context.Patterns)}
	}
	return c
}

func cloneProfiles(profiles map[string]ProfileConfig) map[string]ProfileConfig {
	if profiles == nil {
		return nil
	}
	result := make(map[string]ProfileConfig, len(profiles))
	for name, config := range profiles {
		result[name] = cloneConfigMap(config)
	}
	return result
}

func cloneConfigMap(settings map[string]any) map[string]any {
	if settings == nil {
		return nil
	}
	result := make(map[string]any, len(settings))
	for name, value := range settings {
		result[name] = cloneConfigValue(value)
	}
	return result
}

func cloneConfigValue(value any) any {
	if value == nil {
		return value
	}
	return cloneConfigContainer(reflect.ValueOf(value)).Interface()
}

// Settings may come from JSON/YAML or typed Go maps and slices. Copy their
// containers without converting types or serializing opaque runtime values.
func cloneConfigContainer(value reflect.Value) reflect.Value {
	switch value.Kind() {
	case reflect.Interface:
		if !value.IsNil() {
			result := reflect.New(value.Type()).Elem()
			result.Set(cloneConfigContainer(value.Elem()))
			return result
		}
	case reflect.Map:
		if !value.IsNil() {
			result := reflect.MakeMapWithSize(value.Type(), value.Len())
			for iter := value.MapRange(); iter.Next(); {
				result.SetMapIndex(iter.Key(), cloneConfigContainer(iter.Value()))
			}
			return result
		}
	case reflect.Slice:
		if !value.IsNil() {
			result := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
			for i := range value.Len() {
				result.Index(i).Set(cloneConfigContainer(value.Index(i)))
			}
			return result
		}
	}
	return value
}

// BashConfig holds configuration for the bash tool.
type BashConfig struct {
	Timeout time.Duration `mapstructure:"timeout" json:"timeout" yaml:"timeout"` // Timeout is the maximum allowed timeout for a bash tool call
}

// MarshalJSON renders durations as config-friendly strings instead of nanoseconds.
func (c BashConfig) MarshalJSON() ([]byte, error) {
	type bashConfig struct {
		Timeout string `json:"timeout"`
	}

	return json.Marshal(bashConfig{Timeout: c.Timeout.String()})
}

// MarshalYAML renders durations as config-friendly strings instead of nanoseconds.
func (c BashConfig) MarshalYAML() (any, error) {
	type bashConfig struct {
		Timeout string `yaml:"timeout"`
	}

	return bashConfig{Timeout: c.Timeout.String()}, nil
}

// BashTimeout returns the configured bash tool timeout, or the default if unset.
func (c Config) BashTimeout() time.Duration {
	if c.Bash == nil || c.Bash.Timeout == 0 {
		return DefaultBashTimeout
	}
	return c.Bash.Timeout
}

// OpenAIStreamIdleTimeout returns the configured Responses stream idle timeout,
// or the default when unset.
func (c Config) OpenAIStreamIdleTimeout() time.Duration {
	if c.OpenAI == nil || c.OpenAI.StreamIdleTimeout <= 0 {
		return DefaultOpenAIStreamIdleTimeout
	}
	return c.OpenAI.StreamIdleTimeout
}

// OpenAIStreamMaxRetries returns the Responses stream retry budget, using the
// default when unset and capping larger values.
func (c Config) OpenAIStreamMaxRetries() int {
	if c.OpenAI == nil || c.OpenAI.StreamMaxRetries == nil {
		return DefaultOpenAIStreamMaxRetries
	}
	return min(max(*c.OpenAI.StreamMaxRetries, 0), MaxOpenAIStreamMaxRetries)
}

// ValidateOpenAIStreamSettings rejects Responses stream settings that cannot be
// applied. A zero idle timeout selects the default.
func ValidateOpenAIStreamSettings(config *OpenAIConfig) error {
	if config == nil {
		return nil
	}
	if config.StreamMaxRetries != nil && *config.StreamMaxRetries < 0 {
		return errors.New("openai.stream_max_retries must not be negative")
	}
	if config.StreamIdleTimeout != 0 && config.StreamIdleTimeout < MinOpenAIStreamIdleTimeout {
		return errors.Errorf(
			"openai.stream_idle_timeout must be at least %s; use a duration such as 5m",
			MinOpenAIStreamIdleTimeout,
		)
	}
	return nil
}

// OpenAIAPIMode defines which OpenAI-compatible API surface to use.
type OpenAIAPIMode string

// OpenAIServiceTier defines the optional OpenAI service tier preference.
// Kodelet accepts the native OpenAI values plus Codex's user-facing `fast`
// alias, which is sent to the API as `priority`.
type OpenAIServiceTier string

// OpenAITextVerbosity controls the detail level of generated OpenAI Responses text.
type OpenAITextVerbosity string

const (
	// OpenAIAPIModeChatCompletions routes requests via chat completions API.
	OpenAIAPIModeChatCompletions OpenAIAPIMode = "chat_completions"
	// OpenAIAPIModeResponses routes requests via responses API.
	OpenAIAPIModeResponses OpenAIAPIMode = "responses"

	// OpenAIServiceTierAuto defers to the project default service tier.
	OpenAIServiceTierAuto OpenAIServiceTier = "auto"
	// OpenAIServiceTierDefault uses the standard service tier.
	OpenAIServiceTierDefault OpenAIServiceTier = "default"
	// OpenAIServiceTierFast is the Codex-friendly alias for priority processing.
	OpenAIServiceTierFast OpenAIServiceTier = "fast"
	// OpenAIServiceTierFlex requests flex processing.
	OpenAIServiceTierFlex OpenAIServiceTier = "flex"
	// OpenAIServiceTierPriority requests priority processing.
	OpenAIServiceTierPriority OpenAIServiceTier = "priority"
	// OpenAIServiceTierScale requests scale processing when supported.
	OpenAIServiceTierScale OpenAIServiceTier = "scale"

	// OpenAITextVerbosityLow requests concise text responses.
	OpenAITextVerbosityLow OpenAITextVerbosity = "low"
	// OpenAITextVerbosityMedium requests moderately detailed text responses.
	OpenAITextVerbosityMedium OpenAITextVerbosity = "medium"
	// OpenAITextVerbosityHigh requests verbose text responses.
	OpenAITextVerbosityHigh OpenAITextVerbosity = "high"
)

// ParseOpenAIServiceTier normalizes and validates a configured service tier.
func ParseOpenAIServiceTier(raw string) (OpenAIServiceTier, bool) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" {
		return "", false
	}

	switch OpenAIServiceTier(normalized) {
	case OpenAIServiceTierAuto,
		OpenAIServiceTierDefault,
		OpenAIServiceTierFast,
		OpenAIServiceTierFlex,
		OpenAIServiceTierPriority,
		OpenAIServiceTierScale:
		return OpenAIServiceTier(normalized), true
	default:
		return "", false
	}
}

// WireValue returns the value that should be sent to the upstream API.
func (t OpenAIServiceTier) WireValue() string {
	if normalized, ok := ParseOpenAIServiceTier(string(t)); ok {
		if normalized == OpenAIServiceTierFast {
			return string(OpenAIServiceTierPriority)
		}
		return string(normalized)
	}

	return ""
}

// ParseOpenAITextVerbosity normalizes and validates a configured text verbosity.
func ParseOpenAITextVerbosity(raw string) (OpenAITextVerbosity, bool) {
	normalized := OpenAITextVerbosity(strings.ToLower(strings.TrimSpace(raw)))
	switch normalized {
	case OpenAITextVerbosityLow, OpenAITextVerbosityMedium, OpenAITextVerbosityHigh:
		return normalized, true
	default:
		return "", false
	}
}

// ConfiguredOpenAITextVerbosity returns an explicitly configured Responses API
// text verbosity. The boolean is false when the setting is absent, allowing
// the upstream API to apply its default.
func ConfiguredOpenAITextVerbosity(config Config) (OpenAITextVerbosity, bool, error) {
	if config.OpenAI == nil {
		return "", false, nil
	}
	raw := strings.TrimSpace(string(config.OpenAI.TextVerbosity))
	if raw == "" {
		return "", false, nil
	}
	verbosity, ok := ParseOpenAITextVerbosity(raw)
	if !ok {
		return "", false, errors.Errorf("invalid openai.text_verbosity %q, valid values are: low, medium, high", config.OpenAI.TextVerbosity)
	}
	return verbosity, true, nil
}

// NormalizeOpenAITextVerbosity validates and canonicalizes an explicitly
// configured Responses API text verbosity while preserving the unset state.
func NormalizeOpenAITextVerbosity(config *Config) error {
	if config == nil {
		return errors.New("cannot normalize OpenAI text verbosity on a nil config")
	}
	if config.OpenAI == nil {
		return nil
	}
	verbosity, configured, err := ConfiguredOpenAITextVerbosity(*config)
	if err != nil {
		return err
	}
	openAI := *config.OpenAI
	config.OpenAI = &openAI
	if !configured {
		config.OpenAI.TextVerbosity = ""
		return nil
	}
	config.OpenAI.TextVerbosity = verbosity
	return nil
}

// OpenAIConfig holds OpenAI-specific configuration including support for compatible APIs
type OpenAIConfig struct {
	Platform      string                  `mapstructure:"platform" json:"platform" yaml:"platform"`                                       // Canonical platform name for OpenAI-compatible APIs (e.g., openai, codex, fireworks)
	BaseURL       string                  `mapstructure:"base_url" json:"base_url" yaml:"base_url"`                                       // Custom API base URL (overrides platform defaults)
	APIKeyEnvVar  string                  `mapstructure:"api_key_env_var" json:"api_key_env_var" yaml:"api_key_env_var"`                  // Environment variable name for API key (overrides platform default)
	APIMode       OpenAIAPIMode           `mapstructure:"api_mode" json:"api_mode" yaml:"api_mode"`                                       // Preferred API mode selection (chat_completions or responses)
	TextVerbosity OpenAITextVerbosity     `mapstructure:"text_verbosity" json:"text_verbosity" yaml:"text_verbosity"`                     // Optional Responses API text verbosity (low, medium, or high); omitted values use the upstream default
	ServiceTier   OpenAIServiceTier       `mapstructure:"service_tier" json:"service_tier" yaml:"service_tier"`                           // Optional service tier hint (e.g. auto, default, fast, flex, priority, scale)
	EnableSearch  *bool                   `mapstructure:"enable_search" json:"enable_search,omitempty" yaml:"enable_search,omitempty"`    // Enable native OpenAI Responses web_search tool when supported (defaults to true)
	WebSocketMode *bool                   `mapstructure:"websocket_mode" json:"websocket_mode,omitempty" yaml:"websocket_mode,omitempty"` // Use Responses API WebSocket transport when supported (defaults to true)
	ManualCache   bool                    `mapstructure:"manual_cache" json:"manual_cache" yaml:"manual_cache"`                           // Enables manual cache affinity headers for Chat Completions when prompt caching is requested
	Models        *CustomModels           `mapstructure:"models" json:"models,omitempty" yaml:"models,omitempty"`                         // Custom model configuration
	Pricing       map[string]ModelPricing `mapstructure:"pricing" json:"pricing,omitempty" yaml:"pricing,omitempty"`                      // Custom pricing configuration
	// StreamIdleTimeout is the longest gap between Responses stream events before the request is retried (defaults to 5m).
	StreamIdleTimeout time.Duration `mapstructure:"stream_idle_timeout" json:"stream_idle_timeout,omitempty" yaml:"stream_idle_timeout,omitempty"`
	// StreamMaxRetries is the Responses stream retry budget per transport before WebSocket falls back to HTTPS (defaults to 5, capped at 100).
	StreamMaxRetries *int `mapstructure:"stream_max_retries" json:"stream_max_retries,omitempty" yaml:"stream_max_retries,omitempty"`
}

// AnthropicConfig holds Anthropic-specific configuration including compatible platforms.
type AnthropicConfig struct {
	Platform         string `mapstructure:"platform" json:"platform" yaml:"platform"`                                                // Canonical platform name for Anthropic-compatible APIs (e.g., anthropic, copilot)
	BaseURL          string `mapstructure:"base_url" json:"base_url" yaml:"base_url"`                                                // Custom API base URL (overrides platform defaults)
	AdaptiveThinking bool   `mapstructure:"adaptive_thinking" json:"adaptive_thinking,omitempty" yaml:"adaptive_thinking,omitempty"` // Forces Anthropic adaptive-thinking request plumbing for the configured custom model ID when true
}

// GoogleConfig holds Google Gen AI connection settings.
type GoogleConfig struct {
	Platform     string                  `mapstructure:"platform" json:"platform" yaml:"platform"`                      // Wire format and default endpoint: gemini (Gemini API) or vertex (Vertex AI)
	BaseURL      string                  `mapstructure:"base_url" json:"base_url" yaml:"base_url"`                      // Custom API base URL (overrides the platform default)
	APIKeyEnvVar string                  `mapstructure:"api_key_env_var" json:"api_key_env_var" yaml:"api_key_env_var"` // Environment variable holding the API key; Vertex AI uses Application Default Credentials when unset
	APIVersion   string                  `mapstructure:"api_version" json:"api_version" yaml:"api_version"`             // Optional API version override, such as v1beta
	Project      string                  `mapstructure:"project" json:"project" yaml:"project"`                         // Google Cloud project for Vertex AI (defaults to GOOGLE_CLOUD_PROJECT)
	Location     string                  `mapstructure:"location" json:"location" yaml:"location"`                      // Vertex AI location such as global, us or eu (defaults to GOOGLE_CLOUD_LOCATION, then global)
	Pricing      map[string]ModelPricing `mapstructure:"pricing" json:"pricing,omitempty" yaml:"pricing,omitempty"`     // Custom pricing, which takes precedence over built-in prices
}

// NormalizeGoogleConfig validates google.platform and normalizes its spelling.
// An empty platform is resolved when the thread is created.
func NormalizeGoogleConfig(config *Config) error {
	if config == nil || config.Google == nil {
		return nil
	}
	platform := strings.ToLower(strings.TrimSpace(config.Google.Platform))
	switch platform {
	case "", "gemini", "vertex":
		config.Google.Platform = platform
		return nil
	default:
		return errors.Errorf("invalid google.platform %q; valid values are: gemini, vertex", config.Google.Platform)
	}
}

// CustomModels holds model categorization for custom configurations
type CustomModels struct {
	Reasoning    []string `mapstructure:"reasoning" json:"reasoning" yaml:"reasoning"`             // Models that support reasoning (o1, o3, etc.)
	NonReasoning []string `mapstructure:"non_reasoning" json:"non_reasoning" yaml:"non_reasoning"` // Models that don't support reasoning (gpt-4, etc.)
}

// ModelPricing holds the per-token pricing for different operations
type ModelPricing struct {
	// Input token cost per token.
	Input float64 `mapstructure:"input" json:"input" yaml:"input"`
	// Cached input token cost per token.
	CachedInput float64 `mapstructure:"cached_input" json:"cached_input" yaml:"cached_input"`
	// Cache write input token cost per token.
	CacheWriteInput float64 `mapstructure:"cache_write_input" json:"cache_write_input" yaml:"cache_write_input"`
	// Output token cost per token.
	Output float64 `mapstructure:"output" json:"output" yaml:"output"`
	// Long-context input token cost per token.
	LongContextInput float64 `mapstructure:"long_context_input" json:"long_context_input,omitempty" yaml:"long_context_input,omitempty"`
	// Long-context cached input token cost per token.
	LongContextCachedInput float64 `mapstructure:"long_context_cached_input" json:"long_context_cached_input,omitempty" yaml:"long_context_cached_input,omitempty"`
	// Long-context cache write input token cost per token.
	LongContextCacheWriteInput float64 `mapstructure:"long_context_cache_write_input" json:"long_context_cache_write_input,omitempty" yaml:"long_context_cache_write_input,omitempty"`
	// Long-context output token cost per token.
	LongContextOutput float64 `mapstructure:"long_context_output" json:"long_context_output,omitempty" yaml:"long_context_output,omitempty"`
	// Prompt token threshold for long-context pricing.
	LongContextThreshold int `mapstructure:"long_context_threshold" json:"long_context_threshold,omitempty" yaml:"long_context_threshold,omitempty"`
	// Maximum context window size.
	ContextWindow int `mapstructure:"context_window" json:"context_window" yaml:"context_window"`
}

// ForPromptTokens returns long-context pricing when the configured prompt token
// threshold is exceeded. OpenAI applies long-context rates to the full session,
// not just the tokens above the threshold.
func (p ModelPricing) ForPromptTokens(promptTokens int) ModelPricing {
	if p.LongContextThreshold <= 0 || promptTokens <= p.LongContextThreshold {
		return p
	}

	if p.LongContextInput > 0 {
		p.Input = p.LongContextInput
	}
	if p.LongContextCachedInput > 0 {
		p.CachedInput = p.LongContextCachedInput
	}
	if p.LongContextCacheWriteInput > 0 {
		p.CacheWriteInput = p.LongContextCacheWriteInput
	}
	if p.LongContextOutput > 0 {
		p.Output = p.LongContextOutput
	}
	return p
}

// CustomPricing maps model names to their pricing information
type CustomPricing map[string]ModelPricing

// ProfileConfig holds the configuration values for a named profile
type ProfileConfig map[string]any

// Clone returns an independent profile, including nested configuration values.
func (p ProfileConfig) Clone() ProfileConfig {
	return cloneConfigMap(p)
}

// RetryConfig holds the retry configuration for API calls
// Note: Anthropic only uses Attempts (relies on SDK retry), OpenAI uses all fields
type RetryConfig struct {
	Attempts     int    `mapstructure:"attempts" json:"attempts" yaml:"attempts"`                // Maximum number of retry attempts (default: 3)
	InitialDelay int    `mapstructure:"initial_delay" json:"initial_delay" yaml:"initial_delay"` // Initial delay in milliseconds (default: 1000) - OpenAI Chat Completions and Google
	MaxDelay     int    `mapstructure:"max_delay" json:"max_delay" yaml:"max_delay"`             // Maximum delay in milliseconds (default: 10000) - OpenAI Chat Completions and Google
	BackoffType  string `mapstructure:"backoff_type" json:"backoff_type" yaml:"backoff_type"`    // Backoff strategy: "fixed", "exponential" (default: "exponential") - OpenAI Chat Completions and Google
}

// DefaultRetryConfig holds the default retry configuration
var DefaultRetryConfig = RetryConfig{
	Attempts:     3,
	InitialDelay: 1000,  // 1 second
	MaxDelay:     10000, // 10 seconds
	BackoffType:  "exponential",
}

// SkillsConfig holds configuration for the agentic skills system.
// When this config is nil or omitted, skills are enabled by default.
// To disable skills, explicitly set Enabled to false.
type SkillsConfig struct {
	// Enabled controls whether skills are active. When the SkillsConfig is nil
	// (not specified in config), skills default to enabled. Set to false to disable.
	Enabled bool `mapstructure:"enabled" json:"enabled" yaml:"enabled"`
	// Allowed is an allowlist of skill names. When empty, all discovered skills are available.
	// When specified, only the listed skills will be enabled.
	Allowed []string `mapstructure:"allowed" json:"allowed" yaml:"allowed"`
}

// ContextConfig holds configuration for context file discovery.
// Context files provide project-specific instructions and guidelines to the agent.
type ContextConfig struct {
	// Patterns is a list of filenames to search for in each directory.
	// Default is ["AGENTS.md"]. Files are searched in order; first match wins per directory.
	Patterns []string `mapstructure:"patterns" json:"patterns" yaml:"patterns"`
}

// DefaultContextPatterns returns the default context file patterns.
func DefaultContextPatterns() []string {
	return []string{"AGENTS.md"}
}
