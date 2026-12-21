package llm

import (
	"slices"
	"strings"

	"github.com/pkg/errors"
)

const (
	DefaultReasoningEffort    = "medium"
	ReasoningEffortPersistent = "persistent"
)

var validReasoningEfforts = []string{
	"none",
	"minimal",
	"low",
	"medium",
	"high",
	"xhigh",
	"max",
	ReasoningEffortPersistent,
}

var providerReasoningEfforts = map[string][]string{
	"openai": {
		"none",
		"minimal",
		"low",
		"medium",
		"high",
		"xhigh",
		"max",
	},
	"anthropic": {
		"none",
		"low",
		"medium",
		"high",
		"xhigh",
		"max",
	},
	"google": {
		"minimal",
		"low",
		"medium",
		"high",
		"xhigh",
	},
}

// modelReasoningEfforts narrows a provider's efforts for models that accept fewer.
var modelReasoningEfforts = map[string]map[string][]string{
	"google": {
		"gemini-4-neon":     {"low", "medium", "high", "xhigh"},
		"gemini-4-hydrogen": {"low", "medium", "high", "xhigh"},
		"gemini-4-carbon":   {"low", "medium", "high"},
		"gemini-3.8-flash":  {"low", "medium", "high"},
	},
}

// ModelReasoningEfforts returns the efforts a provider supports for a model,
// or nil for an unknown provider.
func ModelReasoningEfforts(provider, model string) []string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if efforts, ok := modelReasoningEfforts[provider][strings.TrimSpace(model)]; ok {
		return slices.Clone(efforts)
	}
	return slices.Clone(providerReasoningEfforts[provider])
}

// SupportsPersistentReasoning checks the effective model and connection, not
// the profile's allowlist. Codex defaults to Responses when api_mode is unset.
func SupportsPersistentReasoning(config Config) bool {
	return strings.EqualFold(strings.TrimSpace(config.Provider), "openai") &&
		strings.TrimSpace(config.Model) == "gpt-6.3-astra" &&
		config.OpenAI != nil && strings.EqualFold(strings.TrimSpace(config.OpenAI.Platform), "codex") &&
		(config.OpenAI.APIMode == "" || config.OpenAI.APIMode == OpenAIAPIModeResponses)
}

func validatePersistentReasoning(config Config, effort string) error {
	if effort == ReasoningEffortPersistent && !SupportsPersistentReasoning(config) {
		return errors.New(`reasoning_effort "persistent" requires gpt-6.3-astra on the OpenAI Codex platform with the Responses API`)
	}
	return nil
}

// NormalizeReasoningEffort normalizes and validates a reasoning effort value.
func NormalizeReasoningEffort(raw string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" {
		return "", nil
	}
	if !slices.Contains(validReasoningEfforts, normalized) {
		return "", errors.Errorf("invalid reasoning_effort %q; valid values are: %s", raw, strings.Join(validReasoningEfforts, ", "))
	}
	return normalized, nil
}

// NormalizeReasoningConfig normalizes the configured effort and validates its
// optional selection policy. The policy applies when creating conversations;
// persisted conversation snapshots are allowed to outlive later policy changes.
func NormalizeReasoningConfig(config *Config) error {
	if config == nil {
		return nil
	}

	effort, err := NormalizeReasoningEffort(config.ReasoningEffort)
	if err != nil {
		return err
	}
	if effort == "" {
		effort = DefaultReasoningEffort
	}
	if err := validatePersistentReasoning(*config, effort); err != nil {
		return err
	}
	config.ReasoningEffort = effort

	seen := make(map[string]struct{}, len(config.AllowedReasoningEfforts))
	allowed := make([]string, 0, len(config.AllowedReasoningEfforts))
	for _, raw := range config.AllowedReasoningEfforts {
		normalized, err := NormalizeReasoningEffort(raw)
		if err != nil {
			return errors.Wrap(err, "invalid allowed_reasoning_efforts")
		}
		if normalized == "" {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		allowed = append(allowed, normalized)
	}
	config.AllowedReasoningEfforts = allowed

	if len(allowed) > 0 && !slices.Contains(allowed, effort) {
		return errors.Errorf("reasoning_effort %q is not included in allowed_reasoning_efforts", effort)
	}
	return nil
}

// ReasoningEffortOptions returns the selectable efforts for a new conversation.
// Preserve the profile's policy even when overriding its model, but never
// advertise persistent mode on an unsupported connection or model.
func ReasoningEffortOptions(config Config) []string {
	if len(config.AllowedReasoningEfforts) > 0 {
		options := slices.Clone(config.AllowedReasoningEfforts)
		if !SupportsPersistentReasoning(config) {
			options = slices.DeleteFunc(options, func(effort string) bool {
				return strings.EqualFold(strings.TrimSpace(effort), ReasoningEffortPersistent)
			})
		}
		return options
	}

	options := ModelReasoningEfforts(config.Provider, config.Model)
	if options == nil {
		effort, err := NormalizeReasoningEffort(config.ReasoningEffort)
		if err != nil || effort == "" || effort == ReasoningEffortPersistent {
			effort = DefaultReasoningEffort
		}
		return []string{effort}
	}
	if SupportsPersistentReasoning(config) {
		options = append(options, ReasoningEffortPersistent)
	}
	return options
}

// ResumeReasoningEffortOptions lists efforts a persisted conversation may switch
// to: the live allowed policy if any, else every provider-supported effort,
// always including the current one.
func ResumeReasoningEffortOptions(provider, model, current string, allowed []string) []string {
	return resumeReasoningEffortOptions(Config{Provider: provider, Model: model, ReasoningEffort: current}, allowed)
}

func resumeReasoningEffortOptions(config Config, allowed []string) []string {
	supported := ReasoningEffortOptions(config)
	var options []string
	for _, raw := range allowed {
		effort, err := NormalizeReasoningEffort(raw)
		if err == nil && slices.Contains(supported, effort) && !slices.Contains(options, effort) {
			options = append(options, effort)
		}
	}
	if len(options) == 0 {
		options = supported
	}
	effort, err := NormalizeReasoningEffort(config.ReasoningEffort)
	if err == nil && effort != "" && validatePersistentReasoning(config, effort) == nil && !slices.Contains(options, effort) {
		options = append(options, effort)
	}
	return options
}
