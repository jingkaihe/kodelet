package tui

import (
	"maps"
	"slices"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/chat"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

func normalizeReasoningEffort(effort string) string {
	normalized, err := llmtypes.NormalizeReasoningEffort(effort)
	if err != nil || normalized == "" {
		return llmtypes.DefaultReasoningEffort
	}
	return normalized
}

func normalizeReasoningEffortOptions(options []string, selected string) []string {
	selected = normalizeReasoningEffort(selected)
	seen := make(map[string]struct{}, len(options)+1)
	normalized := make([]string, 0, len(options)+1)
	for _, raw := range options {
		effort, err := llmtypes.NormalizeReasoningEffort(raw)
		if err != nil || effort == "" {
			continue
		}
		if _, exists := seen[effort]; exists {
			continue
		}
		seen[effort] = struct{}{}
		normalized = append(normalized, effort)
	}
	if _, exists := seen[selected]; !exists {
		normalized = append(normalized, selected)
	}
	return normalized
}

func reasoningEffortOptionIndex(options []string, selected string) int {
	selected = normalizeReasoningEffort(selected)
	for index, option := range options {
		if normalizeReasoningEffort(option) == selected {
			return index
		}
	}
	return -1
}

func resolveReasoningSettings(profile, model, requested string) (string, []string, error) {
	config, err := chat.ResolveConfigForNewConversation(profileForRequest(profile), requested)
	if err != nil {
		return "", nil, err
	}
	if model != "" {
		config.Model = model
	}
	options := llmtypes.ReasoningEffortOptions(config)
	return defaultEffort(config.ReasoningEffort, options), options, nil
}

// ReasoningForModel resolves the profile's defaults for a model picker or CLI override.
func (s ProfileSettings) ReasoningForModel(model string) (string, []string) {
	if options, ok := s.ModelReasoningEfforts[model]; ok {
		return defaultEffort(s.ReasoningEffort, options), slices.Clone(options)
	}
	options := slices.Clone(s.ReasoningEffortOptions)
	// An arbitrary --model need not be in the advertised catalog. Never
	// inherit persistent mode from an unrelated supported default model.
	if model != "" && model != s.Model {
		if index := slices.Index(options, llmtypes.ReasoningEffortPersistent); index >= 0 {
			options = slices.Delete(options, index, index+1)
		}
	}
	return defaultEffort(s.ReasoningEffort, options), options
}

func defaultEffort(effort string, options []string) string {
	if effort == llmtypes.ReasoningEffortPersistent && len(options) > 0 && !slices.Contains(options, effort) {
		return options[0]
	}
	return effort
}

// Unlike the model, effort may change between turns.
func (m model) canChangeReasoningEffort() bool {
	return !m.running && len(m.reasoningEffortOptions) > 1
}

// adoptConversationReasoningEffort shows a saved conversation's effort; an
// explicit choice that is still available survives history refreshes.
func (m *model) adoptConversationReasoningEffort(effort string, options []string) {
	effort = strings.TrimSpace(effort)
	if effort == "" {
		return
	}
	m.reasoningEffortOptions = normalizeReasoningEffortOptions(options, effort)
	if m.reasoningEffortExplicit && slices.Contains(m.reasoningEffortOptions, normalizeReasoningEffort(m.reasoningEffort)) {
		m.setReasoningEffort(m.reasoningEffort, true)
		return
	}
	m.setReasoningEffort(effort, false)
}

func (m *model) setReasoningEffort(effort string, explicit bool) {
	effort = normalizeReasoningEffort(effort)
	m.reasoningEffortOptions = normalizeReasoningEffortOptions(m.reasoningEffortOptions, effort)
	m.reasoningEffort = effort
	m.reasoningEffortIndex = reasoningEffortOptionIndex(m.reasoningEffortOptions, effort)
	if m.reasoningEffortIndex < 0 {
		m.reasoningEffortIndex = 0
	}
	m.reasoningPickerIndex = m.reasoningEffortIndex
	m.reasoningEffortExplicit = explicit
}

func (m *model) refreshReasoningSettingsForProfile() {
	var profileDefault string
	var options []string
	if m.remote {
		settings, ok := profileSettingsFor(m.profileSettings, m.profile)
		if !ok {
			return
		}
		profileDefault, options = settings.ReasoningForModel(m.selectedModel)
	} else {
		var err error
		profileDefault, options, err = resolveReasoningSettings(m.profile, m.selectedModel, "")
		if err != nil {
			return
		}
	}
	if m.reasoningEffortExplicit && slices.Contains(options, m.reasoningEffort) {
		m.reasoningEffortOptions = normalizeReasoningEffortOptions(options, m.reasoningEffort)
		m.setReasoningEffort(m.reasoningEffort, true)
		return
	}
	m.reasoningEffortOptions = normalizeReasoningEffortOptions(options, profileDefault)
	m.setReasoningEffort(profileDefault, false)
}

func profileSettingsFor(settings map[string]ProfileSettings, profile string) (ProfileSettings, bool) {
	key := strings.ToLower(displayProfile(profile))
	for name, value := range settings {
		if strings.ToLower(displayProfile(name)) == key {
			return value, true
		}
	}
	return ProfileSettings{}, false
}

func cloneProfileSettings(settings map[string]ProfileSettings) map[string]ProfileSettings {
	if settings == nil {
		return nil
	}
	cloned := make(map[string]ProfileSettings, len(settings))
	for profile, value := range settings {
		value.ModelOptions = append([]string(nil), value.ModelOptions...)
		value.ReasoningEffortOptions = append([]string(nil), value.ReasoningEffortOptions...)
		value.ModelReasoningEfforts = maps.Clone(value.ModelReasoningEfforts)
		for model, efforts := range value.ModelReasoningEfforts {
			value.ModelReasoningEfforts[model] = slices.Clone(efforts)
		}
		cloned[profile] = value
	}
	return cloned
}

func (m *model) openReasoningPicker() {
	if !m.canChangeReasoningEffort() {
		return
	}
	m.modelPickerOpen = false
	m.reasoningPickerOpen = true
	m.reasoningPickerIndex = m.reasoningEffortIndex
}

func (m *model) closeReasoningPicker() {
	m.reasoningPickerOpen = false
	m.reasoningPickerIndex = m.reasoningEffortIndex
}

func (m *model) toggleReasoningPickerFromKeyboard() {
	if m.reasoningPickerOpen {
		m.selectReasoningPickerOption(m.reasoningPickerIndex)
		return
	}
	m.openReasoningPicker()
}

func (m *model) toggleReasoningPickerFromClick() {
	if m.reasoningPickerOpen {
		m.closeReasoningPicker()
		return
	}
	m.openReasoningPicker()
}

func (m *model) moveReasoningPicker(delta int) {
	if !m.reasoningPickerOpen || len(m.reasoningEffortOptions) == 0 {
		return
	}
	m.reasoningPickerIndex = (m.reasoningPickerIndex + delta) % len(m.reasoningEffortOptions)
	if m.reasoningPickerIndex < 0 {
		m.reasoningPickerIndex += len(m.reasoningEffortOptions)
	}
}

func (m *model) selectReasoningPickerOption(index int) {
	if !m.reasoningPickerOpen || index < 0 || index >= len(m.reasoningEffortOptions) {
		return
	}
	m.setReasoningEffort(m.reasoningEffortOptions[index], true)
	m.reasoningPickerOpen = false
}
