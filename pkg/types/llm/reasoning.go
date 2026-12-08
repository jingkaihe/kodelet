package llm

import (
	"slices"
	"strings"

	"github.com/pkg/errors"
)

const DefaultReasoningEffort = "medium"

var validReasoningEfforts = []string{
	"none",
	"minimal",
	"low",
	"medium",
	"high",
	"xhigh",
	"max",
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
	// Gemini 4 thinking levels. Gemini 4 Neon rejects minimal, so it is not
	// offered by default; profiles may still configure it for models that accept it.
	"google": {
		"low",
		"medium",
		"high",
		"xhigh",
	},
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
// An explicit policy is authoritative. Without one, all efforts supported by
// the configured provider are exposed; unknown providers fall back to the
// configured value.
func ReasoningEffortOptions(config Config) []string {
	if len(config.AllowedReasoningEfforts) > 0 {
		return append([]string(nil), config.AllowedReasoningEfforts...)
	}

	effort, err := NormalizeReasoningEffort(config.ReasoningEffort)
	if err != nil {
		effort = ""
	}
	if effort == "" {
		effort = DefaultReasoningEffort
	}

	options, ok := providerReasoningEfforts[strings.ToLower(strings.TrimSpace(config.Provider))]
	if !ok {
		return []string{effort}
	}
	return append([]string(nil), options...)
}

// ResumeReasoningEffortOptions lists efforts a persisted conversation may switch
// to: the live allowed policy if any, else every provider-supported effort,
// always including the current one.
func ResumeReasoningEffortOptions(provider, current string, allowed []string) []string {
	supported := ReasoningEffortOptions(Config{Provider: provider, ReasoningEffort: current})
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
	if effort, err := NormalizeReasoningEffort(current); err == nil && effort != "" && !slices.Contains(options, effort) {
		options = append(options, effort)
	}
	return options
}
