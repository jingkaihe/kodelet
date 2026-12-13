package tui

import (
	"maps"
	"slices"
	"strings"
)

// Profile names are matched case-insensitively but keep their spelling for display and requests.
func cloneProfileSettings(settings map[string]ProfileSettings) map[string]ProfileSettings {
	cloned := make(map[string]ProfileSettings, len(settings))
	for name, value := range settings {
		value.ModelOptions = slices.Clone(value.ModelOptions)
		value.ReasoningEffortOptions = slices.Clone(value.ReasoningEffortOptions)
		value.ModelReasoningEfforts = maps.Clone(value.ModelReasoningEfforts)
		for model, efforts := range value.ModelReasoningEfforts {
			value.ModelReasoningEfforts[model] = slices.Clone(efforts)
		}
		cloned[strings.ToLower(strings.TrimSpace(name))] = value
	}
	return cloned
}

func normalizeProfileOptions(options []string, selected string) []string {
	seen := make(map[string]bool, len(options)+1)
	normalized := make([]string, 0, len(options)+1)
	add := func(profile string) {
		profile = strings.TrimSpace(profile)
		key := strings.ToLower(profile)
		if profile != "" && !seen[key] {
			seen[key] = true
			normalized = append(normalized, profile)
		}
	}
	for _, option := range options {
		add(option)
	}
	add(selected)
	return normalized
}

func profileOptionIndex(options []string, profile string) int {
	for index, option := range options {
		if strings.EqualFold(option, profile) {
			return index
		}
	}
	return 0
}

func (state *conversationState) setProfile(profile string) {
	state.profile = strings.TrimSpace(profile)
	state.profileOptions = normalizeProfileOptions(state.profileOptions, state.profile)
	state.profileIndex = profileOptionIndex(state.profileOptions, state.profile)
}
