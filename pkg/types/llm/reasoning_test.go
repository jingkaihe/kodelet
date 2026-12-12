package llm

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeReasoningConfig(t *testing.T) {
	config := Config{
		ReasoningEffort:         " HIGH ",
		AllowedReasoningEfforts: []string{" low ", "HIGH", "low", ""},
	}

	require.NoError(t, NormalizeReasoningConfig(&config))
	assert.Equal(t, "high", config.ReasoningEffort)
	assert.Equal(t, []string{"low", "high"}, config.AllowedReasoningEfforts)
}

func TestPersistentReasoningCapabilities(t *testing.T) {
	for _, tt := range []struct {
		name     string
		provider string
		model    string
		openAI   *OpenAIConfig
		want     bool
	}{
		{"codex", "openai", "gpt-6.3-astra", &OpenAIConfig{Platform: "codex", APIMode: OpenAIAPIModeResponses}, true},
		{"codex default mode", "openai", "gpt-6.3-astra", &OpenAIConfig{Platform: " Codex "}, true},
		{"chat", "openai", "gpt-6.3-astra", &OpenAIConfig{Platform: "codex", APIMode: OpenAIAPIModeChatCompletions}, false},
		{"other model", "openai", "gpt-6.2-astra", &OpenAIConfig{Platform: "codex"}, false},
		{"no platform", "openai", "gpt-6.3-astra", nil, false},
		{"public API", "openai", "gpt-6.3-astra", &OpenAIConfig{Platform: "openai", APIMode: OpenAIAPIModeResponses}, false},
		{"copilot", "openai", "gpt-6.3-astra", &OpenAIConfig{Platform: "copilot"}, false},
		{"other provider", "anthropic", "gpt-6.3-astra", &OpenAIConfig{Platform: "codex"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := Config{Provider: tt.provider, Model: tt.model, OpenAI: tt.openAI}
			assert.Equal(t, tt.want, SupportsPersistentReasoning(config))
			if tt.want {
				assert.Contains(t, ReasoningEffortOptions(config), "persistent")
			} else {
				assert.NotContains(t, ReasoningEffortOptions(config), "persistent")
			}
			config.AllowedReasoningEfforts = []string{"high", " PERSISTENT ", "medium"}
			require.NoError(t, NormalizeReasoningConfig(&config))
			snapshot, err := NewConversationConfigSnapshot(config)
			require.NoError(t, err)
			options := ReasoningEffortOptions(config)
			assert.Equal(t, []string{"high", "persistent", "medium"}, config.AllowedReasoningEfforts)
			assert.Equal(t, options, snapshot.ReasoningEffortOptions(config.AllowedReasoningEfforts))
			config.ReasoningEffort = " PERSISTENT "
			snapshot.ReasoningEffort = "persistent"
			if !tt.want {
				assert.Equal(t, []string{"high", "medium"}, options)
				require.ErrorContains(t, NormalizeReasoningConfig(&config), "requires gpt-6.3-astra")
				require.ErrorContains(t, snapshot.Validate(), "requires gpt-6.3-astra")
				return
			}
			assert.Equal(t, []string{"high", "persistent", "medium"}, options)
			require.NoError(t, NormalizeReasoningConfig(&config))
			assert.Equal(t, ReasoningEffortPersistent, config.ReasoningEffort)
			require.NoError(t, snapshot.Validate())
			config.AllowedReasoningEfforts = []string{"high"}
			require.ErrorContains(t, NormalizeReasoningConfig(&config), "not included")
			assert.Equal(t, []string{"high", "persistent"}, snapshot.ReasoningEffortOptions(config.AllowedReasoningEfforts))
		})
	}
}

func TestNormalizeReasoningConfigDefaultsAndValidatesPolicy(t *testing.T) {
	config := Config{}
	require.NoError(t, NormalizeReasoningConfig(&config))
	assert.Equal(t, DefaultReasoningEffort, config.ReasoningEffort)
	assert.Equal(t, []string{DefaultReasoningEffort}, ReasoningEffortOptions(config))

	config = Config{ReasoningEffort: "max", AllowedReasoningEfforts: []string{"low", "high"}}
	err := NormalizeReasoningConfig(&config)
	require.ErrorContains(t, err, "not included")

	config = Config{ReasoningEffort: "banana"}
	err = NormalizeReasoningConfig(&config)
	require.ErrorContains(t, err, "invalid reasoning_effort")
}

func TestReasoningEffortOptionsUsesProviderDefaultsWithoutPolicy(t *testing.T) {
	openAI := Config{Provider: "openai", ReasoningEffort: "medium"}
	assert.Equal(t, []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}, ReasoningEffortOptions(openAI))

	anthropic := Config{Provider: "anthropic", ReasoningEffort: "medium"}
	assert.Equal(t, []string{"none", "low", "medium", "high", "xhigh", "max"}, ReasoningEffortOptions(anthropic))

	anthropic.ReasoningEffort = "minimal"
	assert.Equal(t, []string{"none", "low", "medium", "high", "xhigh", "max"}, ReasoningEffortOptions(anthropic))

	google := Config{Provider: "google", Model: "gemini-4-neon", ReasoningEffort: "medium"}
	assert.Equal(t, []string{"low", "medium", "high", "xhigh"}, ReasoningEffortOptions(google))

	google.Model = "gemini-4-carbon"
	assert.Equal(t, []string{"low", "medium", "high"}, ReasoningEffortOptions(google))

	unknown := Config{Provider: "custom", ReasoningEffort: "high"}
	assert.Equal(t, []string{"high"}, ReasoningEffortOptions(unknown))

	restricted := Config{Provider: "openai", ReasoningEffort: "high", AllowedReasoningEfforts: []string{"low", "high"}}
	assert.Equal(t, []string{"low", "high"}, ReasoningEffortOptions(restricted))
}

func TestConversationConfigSnapshotApplyPreservesLivePolicy(t *testing.T) {
	config := Config{
		Profile:                 "work",
		Provider:                "openai",
		Model:                   "gpt-snapshot",
		WeakModel:               "gpt-weak",
		MaxTokens:               32000,
		WeakModelMaxTokens:      4000,
		ThinkingBudgetTokens:    1234,
		ReasoningEffort:         "high",
		AllowedReasoningEfforts: []string{"medium", "high"},
		CompactRatio:            0.7,
		OpenAI: &OpenAIConfig{
			Platform:      "codex",
			BaseURL:       "https://do-not-snapshot.example",
			APIKeyEnvVar:  "SECRET_ENV",
			APIMode:       OpenAIAPIModeResponses,
			TextVerbosity: " HIGH ",
			ServiceTier:   OpenAIServiceTierFast,
			ManualCache:   true,
		},
		AllowedTools: []string{"bash"},
	}

	snapshot, err := NewConversationConfigSnapshot(config)
	require.NoError(t, err)
	assert.Equal(t, OpenAITextVerbosity(" HIGH "), config.OpenAI.TextVerbosity)
	assert.Equal(t, ConversationConfigSnapshotVersion, snapshot.Version)
	assert.Equal(t, "high", snapshot.ReasoningEffort)
	require.NotNil(t, snapshot.OpenAI)
	assert.Equal(t, OpenAIAPIModeResponses, snapshot.OpenAI.APIMode)
	assert.Equal(t, OpenAITextVerbosityHigh, snapshot.OpenAI.TextVerbosity)
	rawSnapshot, err := json.Marshal(snapshot)
	require.NoError(t, err)
	assert.Contains(t, string(rawSnapshot), `"text_verbosity":"high"`)
	assert.NotContains(t, string(rawSnapshot), "do-not-snapshot.example")
	assert.NotContains(t, string(rawSnapshot), "SECRET_ENV")

	live := Config{
		Provider:                "anthropic",
		Model:                   "changed",
		ReasoningEffort:         "low",
		AllowedReasoningEfforts: []string{"low"},
		AllowedTools:            []string{"file_read"},
		Aliases: map[string]string{
			"gpt-snapshot": "remapped-main",
			"gpt-weak":     "remapped-weak",
		},
		OpenAI: &OpenAIConfig{
			BaseURL:      "https://live.example",
			APIKeyEnvVar: "LIVE_ENV",
		},
		Anthropic: &AnthropicConfig{Platform: "unused"},
	}
	applied, err := snapshot.Apply(live)
	require.NoError(t, err)
	assert.Equal(t, "openai", applied.Provider)
	assert.Equal(t, "gpt-snapshot", applied.Model)
	assert.Equal(t, "high", applied.ReasoningEffort)
	assert.Empty(t, applied.AllowedReasoningEfforts)
	assert.Empty(t, applied.Aliases)
	assert.True(t, applied.ModelAliasesResolved)
	assert.Equal(t, []string{"file_read"}, applied.AllowedTools)
	require.NotNil(t, applied.OpenAI)
	assert.Nil(t, applied.Anthropic)
	assert.Equal(t, "https://live.example", applied.OpenAI.BaseURL)
	assert.Equal(t, "LIVE_ENV", applied.OpenAI.APIKeyEnvVar)
	assert.Equal(t, OpenAITextVerbosityHigh, applied.OpenAI.TextVerbosity)
}

func TestConversationConfigSnapshotCapturesProviderDefaults(t *testing.T) {
	snapshot, err := NewConversationConfigSnapshot(Config{
		Provider:        "anthropic",
		Model:           "claude-test",
		ReasoningEffort: "high",
	})
	require.NoError(t, err)
	require.NotNil(t, snapshot.Anthropic)

	applied, err := snapshot.Apply(Config{
		Anthropic: &AnthropicConfig{
			Platform:         "copilot",
			BaseURL:          "https://live.example",
			AdaptiveThinking: true,
		},
	})
	require.NoError(t, err)
	require.NotNil(t, applied.Anthropic)
	assert.Empty(t, applied.Anthropic.Platform)
	assert.False(t, applied.Anthropic.AdaptiveThinking)
	assert.Equal(t, "https://live.example", applied.Anthropic.BaseURL)
}

func TestConversationConfigSnapshotPinsGooglePlatform(t *testing.T) {
	snapshot, err := NewConversationConfigSnapshot(Config{
		Provider:        "google",
		Model:           "gemini-4-neon",
		ReasoningEffort: "xhigh",
		Google:          &GoogleConfig{Platform: " vertex ", Project: "creation-project"},
	})
	require.NoError(t, err)
	assert.Equal(t, &ConversationGoogleSnapshot{Platform: "vertex"}, snapshot.Google)

	cloned := CloneConversationConfigSnapshot(snapshot)
	cloned.Google.Platform = "gemini"
	assert.Equal(t, "vertex", snapshot.Google.Platform, "clones do not share provider settings")

	applied, err := snapshot.Apply(Config{
		OpenAI:    &OpenAIConfig{Platform: "codex"},
		Anthropic: &AnthropicConfig{Platform: "copilot"},
		Google:    &GoogleConfig{Platform: "gemini", Project: "live-project", Location: "eu"},
	})
	require.NoError(t, err)
	assert.Nil(t, applied.OpenAI)
	assert.Nil(t, applied.Anthropic)
	assert.Equal(t, &GoogleConfig{Platform: "vertex", Project: "live-project", Location: "eu"}, applied.Google,
		"the platform is pinned while connection settings stay live")

	openAI, err := NewConversationConfigSnapshot(Config{Provider: "openai", Model: "gpt", ReasoningEffort: "low"})
	require.NoError(t, err)
	applied, err = openAI.Apply(Config{Google: &GoogleConfig{Platform: "vertex"}})
	require.NoError(t, err)
	assert.Nil(t, applied.Google, "other providers drop the Google block")
}

func TestConversationConfigSnapshotProfileAccess(t *testing.T) {
	for _, test := range []struct {
		name         string
		provider     string
		extension    bool
		access       AnthropicAPIAccess
		pinnedAccess AnthropicAPIAccess
	}{
		{name: "OpenAI ordinary", provider: "openai"},
		{name: "OpenAI extension", provider: "openai", extension: true},
		{name: "Claude ordinary", provider: "anthropic", access: AnthropicAPIAccessSubscription},
		{name: "Claude legacy extension", provider: "anthropic", extension: true},
		{name: "Claude subscription", provider: "anthropic", extension: true, access: AnthropicAPIAccessSubscription, pinnedAccess: AnthropicAPIAccessSubscription},
		{name: "Claude auto", provider: "anthropic", extension: true, access: AnthropicAPIAccessAuto, pinnedAccess: AnthropicAPIAccessAuto},
		{name: "Claude API key", provider: "anthropic", extension: true, access: AnthropicAPIAccessAPIKey, pinnedAccess: AnthropicAPIAccessAPIKey},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshot, err := NewConversationConfigSnapshot(Config{
				Profile:            "review",
				ExtensionProfile:   test.extension,
				Provider:           test.provider,
				Model:              "saved-model",
				ReasoningEffort:    "medium",
				AnthropicAPIAccess: test.access,
				AnthropicAccount:   "creation-account",
				Anthropic: &AnthropicConfig{
					Platform:         "anthropic",
					BaseURL:          "https://do-not-snapshot.invalid",
					AdaptiveThinking: true,
				},
				OpenAI: &OpenAIConfig{Platform: "codex", APIKeyEnvVar: "SECRET_ENV"},
			})
			require.NoError(t, err)
			assert.Equal(t, test.extension, snapshot.ExtensionProfile)
			if test.provider == "anthropic" {
				require.Equal(t, &ConversationAnthropicSnapshot{
					Platform:         "anthropic",
					APIAccess:        test.pinnedAccess,
					AdaptiveThinking: true,
				}, snapshot.Anthropic)
			}
			data, err := json.Marshal(snapshot)
			require.NoError(t, err)
			if !test.extension {
				assert.NotContains(t, string(data), "extension_profile")
			}
			if test.pinnedAccess == "" {
				assert.NotContains(t, string(data), "api_access")
			}
			for _, value := range []string{"creation-account", "do-not-snapshot.invalid", "SECRET_ENV", "base_url", "api_key"} {
				assert.NotContains(t, string(data), value)
			}
			var restored ConversationConfigSnapshot
			require.NoError(t, json.Unmarshal(data, &restored))
			assert.Equal(t, snapshot, &restored)
			clone := CloneConversationConfigSnapshot(&restored)
			assert.Equal(t, snapshot, clone)
			if clone.Anthropic != nil {
				clone.Anthropic.APIAccess = "changed"
				assert.Equal(t, test.pinnedAccess, restored.Anthropic.APIAccess)
			}
			applied, err := restored.Apply(Config{
				ExtensionProfile:   !test.extension,
				AnthropicAPIAccess: AnthropicAPIAccessAPIKey,
				AnthropicAccount:   "live-account",
				Anthropic:          &AnthropicConfig{BaseURL: "https://live.invalid"},
				AllowedTools:       []string{"file_read"},
			})
			require.NoError(t, err)
			wantAccess := test.pinnedAccess
			if wantAccess == "" {
				wantAccess = AnthropicAPIAccessAPIKey
			}
			assert.Equal(t, wantAccess, applied.AnthropicAPIAccess)
			assert.Equal(t, "live-account", applied.AnthropicAccount)
			assert.Equal(t, []string{"file_read"}, applied.AllowedTools)
			assert.Equal(t, test.extension, applied.ExtensionProfile)
			assert.Equal(t, test.provider, applied.Provider)
			assert.Equal(t, "review", applied.Profile)
			assert.Equal(t, "saved-model", applied.Model)
			assert.Equal(t, "medium", applied.ReasoningEffort)
			if test.provider == "anthropic" {
				assert.Equal(t, &AnthropicConfig{
					Platform:         "anthropic",
					BaseURL:          "https://live.invalid",
					AdaptiveThinking: true,
				}, applied.Anthropic)
			}
		})
	}
}

func TestConversationConfigSnapshotRejectsInvalidAnthropicAccess(t *testing.T) {
	for _, access := range []AnthropicAPIAccess{"oauth", "Subscription"} {
		t.Run(string(access), func(t *testing.T) {
			snapshot := &ConversationConfigSnapshot{
				Version:         ConversationConfigSnapshotVersion,
				Provider:        "anthropic",
				Model:           "claude-snapshot",
				ReasoningEffort: "medium",
				Anthropic:       &ConversationAnthropicSnapshot{APIAccess: access},
			}
			require.ErrorContains(t, snapshot.Validate(), "api_access")
			_, err := snapshot.Apply(Config{})
			require.ErrorContains(t, err, "api_access")
		})
	}
}

func TestConversationConfigSnapshotPreservesUnsetOpenAITextVerbosity(t *testing.T) {
	snapshot, err := NewConversationConfigSnapshot(Config{
		Provider:        "openai",
		Model:           "gpt-test",
		ReasoningEffort: "medium",
	})
	require.NoError(t, err)
	require.NotNil(t, snapshot.OpenAI)
	assert.Empty(t, snapshot.OpenAI.TextVerbosity)

	rawSnapshot, err := json.Marshal(snapshot)
	require.NoError(t, err)
	assert.NotContains(t, string(rawSnapshot), "text_verbosity")
}

func TestResumeReasoningEffortOptions(t *testing.T) {
	assert.Equal(t, []string{"none", "low", "medium", "high", "xhigh", "max"}, ResumeReasoningEffortOptions("anthropic", "", "medium", nil))
	assert.Equal(t, []string{"high", "low", "max"}, ResumeReasoningEffortOptions("anthropic", "", "max", []string{"HIGH", "minimal", "low"}),
		"policy keeps its order, is filtered to provider support, and keeps the current effort")
	assert.Equal(t, []string{"none", "low", "medium", "high", "xhigh", "max"}, ResumeReasoningEffortOptions("anthropic", "", "low", []string{"minimal"}),
		"a policy with no supported efforts falls back to the provider's")
	assert.Equal(t, []string{"low", "high"}, ResumeReasoningEffortOptions("google", "gemini-4-carbon", "low", []string{"low", "high", "xhigh"}),
		"policy is filtered to model support")
}
