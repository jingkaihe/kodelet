package tui

import (
	"slices"
	"strings"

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
	normalized := make([]string, 0, len(options)+1)
	for _, raw := range options {
		effort, err := llmtypes.NormalizeReasoningEffort(raw)
		if err == nil && effort != "" && !slices.Contains(normalized, effort) {
			normalized = append(normalized, effort)
		}
	}
	if !slices.Contains(normalized, selected) {
		normalized = append(normalized, selected)
	}
	return normalized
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
func (state *conversationState) adoptConversationReasoningEffort(effort string, options []string) {
	if strings.TrimSpace(effort) != "" {
		state.updateReasoningSettings(effort, normalizeReasoningEffortOptions(options, effort))
	}
}

func (state *conversationState) updateReasoningSettings(effort string, options []string) {
	state.reasoningEffortOptions = options
	if state.reasoningEffortExplicit && slices.Contains(options, state.reasoningEffort) {
		state.setReasoningEffort(state.reasoningEffort, true)
		return
	}
	state.setReasoningEffort(effort, false)
}

func (state *conversationState) setReasoningEffort(effort string, explicit bool) {
	effort = normalizeReasoningEffort(effort)
	state.reasoningEffortOptions = normalizeReasoningEffortOptions(state.reasoningEffortOptions, effort)
	state.reasoningEffort = effort
	state.reasoningEffortIndex = slices.Index(state.reasoningEffortOptions, effort)
	state.reasoningPickerIndex = state.reasoningEffortIndex
	state.reasoningEffortExplicit = explicit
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
