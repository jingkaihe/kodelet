package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestViewAndFormattingHelpers(t *testing.T) {
	m := newModel(context.Background(), Config{Profile: " work ", Model: "test", CWD: ""})
	t.Cleanup(m.cancel)

	emptyView := m.View()
	assert.Empty(t, emptyView.Content)
	assert.True(t, emptyView.AltScreen)
	assert.Equal(t, tea.MouseModeCellMotion, emptyView.MouseMode)
	m.width = 48
	m.height = 12
	m.resize()
	m.usage = llmtypes.Usage{
		CurrentContextWindow: 1500,
		MaxContextWindow:     3000,
		InputCost:            0.125,
		OutputCost:           0.125,
	}
	m.textarea.SetValue("draft")
	view := m.View().Content
	plainLines := strings.Split(view, "\n")

	assert.Contains(t, view, "draft")
	assert.Contains(t, view, "ctx 50%/3k")
	assert.Contains(t, view, "work/test")
	assert.Equal(t, 3, m.textarea.Height())
	assert.True(t, strings.HasPrefix(plainLines[0], strings.Repeat(" ", tuiLeftMargin)))
	assert.Equal(t, m.width-tuiRightMargin, tuiLeftMargin+m.inputOuterWidth())
	assert.Equal(t, m.contentWidth(), m.viewport.Width())
	assert.Empty(t, displayProfile(""))
	assert.Equal(t, "DEFAULT", displayProfile(" DEFAULT "))
	assert.Empty(t, profileForRequest("  "))
	assert.Equal(t, "DEFAULT", profileForRequest(" DEFAULT "))
	assert.Equal(t, "default", profileForRequest("default"))
	assert.Equal(t, "work", profileForRequest(" work "))
	assert.Equal(t, []string{"default", "work", "prod"}, normalizeProfileOptions([]string{"default", "work", "work"}, "prod"))
	assert.Equal(t, []string{"flair", "deep"}, normalizeProfileOptions([]string{"flair", "", "deep", " "}, ""))
	assert.Empty(t, normalizeProfileOptions(nil, ""))
	assert.Equal(t, 1, profileOptionIndex([]string{"default", "work"}, " WORK "))
	assert.Equal(t, "work", profileFromMetadata(map[string]any{"profile": " work "}))
	assert.Equal(t, "abcdefgh", shortID("abcdefghi123"))
	assert.Equal(t, "…", fitVisible("abcdef", 1))
	assert.Equal(t, "abcdef", fitVisible("abcdef", 20))
	assert.Equal(t, "a   ", padVisible("a", 4))
	chunk, rest := splitVisible("abcdef", 3)
	assert.Equal(t, "abc", chunk)
	assert.Equal(t, "def", rest)
	assert.Equal(t, "plain", compactJSON(" plain "))
	assert.Equal(t, `{"a":1}`, compactJSON("{\n  \"a\": 1\n}"))
	assert.Equal(t, "  one\n  \n  two", indentText("one\n\ntwo"))
	assert.Equal(t, 2, lineCount("one\ntwo"))
	assert.True(t, strings.HasPrefix(rightLabeledBorder("╭", "╮", 12, "label"), "╭"))
}

func TestCompactUsageAndQualifiedComposerLabel(t *testing.T) {
	for _, tt := range []struct {
		capacity int
		want     string
	}{
		{0, "$0.10"},
		{999, "ctx 5%/999 · $0.10"},
		{3_200, "ctx 5%/3.2k · $0.10"},
		{272_000, "ctx 5%/272k · $0.10"},
		{1_000_000, "ctx 5%/1m · $0.10"},
		{1_200_000, "ctx 5%/1.2m · $0.10"},
	} {
		t.Run(fmt.Sprintf("capacity=%d", tt.capacity), func(t *testing.T) {
			usage := llmtypes.Usage{MaxContextWindow: tt.capacity, CurrentContextWindow: tt.capacity / 20, InputCost: 0.10}
			assert.Equal(t, tt.want, formatUsage(usage))
		})
	}
	m := newThemeTestModel(t, Config{
		Remote: true, Profile: "deep", Model: "gpt-6-astra",
		ReasoningEffort: "xhigh", ReasoningEffortOptions: []string{"high", "xhigh"},
	})
	m.usage = llmtypes.Usage{CurrentContextWindow: 13_600, MaxContextWindow: 272_000, InputCost: 0.10}
	label := "ctx 5%/272k · $0.10 · deep/gpt-6-astra · xhigh"
	assert.Equal(t, label, m.inputTopRightLabel())
	border := xansi.Strip(m.renderInputTopBorder())
	assert.True(t, strings.HasSuffix(border, " "+label+" ─╮"))
	start, end, ok := m.modelLabelBoundsInBlock()
	require.True(t, ok)
	assert.Equal(t, "deep/gpt-6-astra", xansi.Cut(border, start, end))
	assert.Contains(t, renderExitSummary("saved", m.usage), "Context window: 13.6K/272.0K (5%)")
}

func TestShortcutsDialogIncludesExtensionShortcuts(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	t.Cleanup(func() { assert.NoError(t, m.extensionRuntimes.Close()) })
	m.width = 100
	m.height = 40
	m.extensionShortcuts = []extensions.Shortcut{{
		Key:         "ctrl+alt+r",
		Description: "Refresh project context",
		ExtensionID: "workspace",
	}}

	dialog := m.renderShortcutsDialog()

	assert.Contains(t, dialog, "Ctrl+Alt+R")
	assert.Contains(t, dialog, "Refresh project context")
	assert.NotContains(t, dialog, "workspace")
}

func TestRemoteShortcutsDialogDescribesDetachAndExplicitStop(t *testing.T) {
	m := newModel(context.Background(), Config{Remote: true})
	t.Cleanup(m.cancel)
	t.Cleanup(func() { assert.NoError(t, m.extensionRuntimes.Close()) })
	m.width = 100
	m.height = 40

	dialog := m.renderShortcutsDialog()

	assert.Contains(t, dialog, "/stop")
	assert.Contains(t, dialog, "Stop active turn")
	assert.Contains(t, dialog, "Detach and quit")
	assert.NotContains(t, dialog, "Cancel run or quit")
}

func TestShortcutsDialogShowsEffectiveOverrideOnce(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	t.Cleanup(func() { assert.NoError(t, m.extensionRuntimes.Close()) })
	m.width = 100
	m.height = 40
	m.extensionShortcuts = []extensions.Shortcut{{
		Key:         "ctrl+r",
		Description: "Refresh project context",
		ExtensionID: "workspace",
	}}

	dialog := m.renderShortcutsDialog()

	assert.Equal(t, 1, strings.Count(dialog, "Ctrl+R"))
	assert.NotContains(t, dialog, "Search previous sent messages")
	assert.Contains(t, dialog, "Refresh project context")
}

func TestInitialMessageRendersCenteredWithShortcutHint(t *testing.T) {
	for _, style := range AvailableWelcomeStyles() {
		t.Run(style, func(t *testing.T) {
			m := newWelcomeTestModel(t, Config{WelcomeStyle: style, WelcomeEffect: "none"})

			view := xansi.Strip(m.View().Content)
			assert.Contains(t, view, "Ask kodelet...")
			lines := strings.Split(view, "\n")
			hintIndex := welcomeShortcutRow(t, m)
			assert.Equal(t, tuiLeftMargin+(m.viewport.Width()-len("? for shortcuts"))/2, strings.Index(lines[hintIndex], "? for shortcuts"))
			assert.Empty(t, strings.TrimSpace(lines[hintIndex-1]), "a blank row separates logo and hint")
			assert.NotEmpty(t, strings.TrimSpace(lines[hintIndex-2]), "the logo is directly above the hint")
			assert.Less(t, hintIndex, m.viewport.Height())
			assert.Contains(t, lines[m.height-inputHeight-2], "╭", "composer stays at the bottom")
			assert.Contains(t, lines[m.height-1], "╰")
			assert.Equal(t, m.height, len(lines))

			assistantStart, _ := styleSequences(assistantStyle)
			assert.Contains(t, m.View().Content, assistantStart+"?")
		})
	}
}

func TestShortcutsDialogRendersWithThemeColors(t *testing.T) {
	for _, themeName := range []string{DefaultThemeName, LightThemeName, "tokyo-night"} {
		t.Run(themeName, func(t *testing.T) {
			m := newModel(context.Background(), Config{Theme: themeName})
			t.Cleanup(m.cancel)
			m.width = 96
			m.height = 24
			m.resize()
			m.openShortcutsDialog()

			rawView := m.View().Content
			view := xansi.Strip(rawView)

			assert.Contains(t, view, "Shortcuts")
			assert.Contains(t, view, "Ctrl+G")
			assert.Contains(t, view, "Edit draft in $EDITOR")
			assert.Contains(t, view, "Ctrl+L")
			assert.Contains(t, view, "Browse and switch conversations")
			assert.Contains(t, view, "Press Esc, Enter, ?, or q to close.")
			dialogLines := strings.Split(xansi.Strip(m.renderShortcutsDialog()), "\n")
			require.GreaterOrEqual(t, len(dialogLines), 3)
			blankLine := strings.TrimSuffix(strings.TrimPrefix(dialogLines[2], "│"), "│")
			assert.Empty(t, strings.TrimSpace(blankLine))
			borderStart, _ := styleSequences(uiDialogBorderStyle)
			buttonStart, _ := styleSequences(uiDialogButtonStyle)
			assert.Contains(t, rawView, borderStart+"╭")
			assert.Contains(t, rawView, uiDialogTitleStyle.Render("Shortcuts"))
			assert.Contains(t, rawView, buttonStart+"Ctrl+G")
		})
	}
}

func TestNotificationLeavesTranscriptVisibleOutsideItsBox(t *testing.T) {
	m := newModel(t.Context(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.uiNotifications = []uiNotification{{title: "Warning", message: "Check config"}}
	width := m.contentWidth()
	leftWidth := width - m.uiNotificationWidth()
	// A wide character straddles the edge of the box; it must not shift the border.
	prefix := strings.Repeat("x", leftWidth-1)
	lines := m.overlayUINotifications([]string{"Reply", prefix + "界hidden text"})
	assert.True(t, strings.HasPrefix(xansi.Strip(lines[0]), padVisible("Reply", leftWidth)+"╭"))
	assert.True(t, strings.HasPrefix(xansi.Strip(lines[1]), prefix+" │ Warning"))
	assert.NotContains(t, lines[1], "hidden text")
	assert.Equal(t, width, lipgloss.Width(lines[1]))
}

func TestNotificationSeverityUsesThemeColors(t *testing.T) {
	for _, themeName := range []string{DefaultThemeName, LightThemeName, "tokyo-night"} {
		t.Run(themeName, func(t *testing.T) {
			m := newModel(context.Background(), Config{Theme: themeName})
			t.Cleanup(m.cancel)
			m.width = 96
			m.height = 24
			m.resize()

			info := m.renderUINotification(uiNotification{level: uiNotificationInfo, title: "Info", message: "Done"})
			warning := m.renderUINotification(uiNotification{level: uiNotificationWarning, title: "Warning", message: "Check config"})
			errorBox := m.renderUINotification(uiNotification{level: uiNotificationError, title: "Error", message: "Launch failed"})

			infoBorderStart, _ := styleSequences(uiNotificationBorderStyle)
			infoTitleStart, _ := styleSequences(uiNotificationTitleStyle)
			warningBorderStart, _ := styleSequences(uiNotificationWarningBorderStyle)
			warningTitleStart, _ := styleSequences(uiNotificationWarningTitleStyle)
			errorBorderStart, _ := styleSequences(uiNotificationErrorBorderStyle)
			errorTitleStart, _ := styleSequences(uiNotificationErrorTitleStyle)

			assert.Contains(t, info, infoBorderStart+"╭")
			assert.Contains(t, info, infoTitleStart+"Info")
			assert.Contains(t, warning, warningBorderStart+"╭")
			assert.Contains(t, warning, warningTitleStart+"Warning")
			assert.Contains(t, errorBox, errorBorderStart+"╭")
			assert.Contains(t, errorBox, errorTitleStart+"Error")
		})
	}
}

func TestProfileModelPickerRendersAboveComposerWithThemeColors(t *testing.T) {
	m := newModel(context.Background(), Config{
		Remote:         true,
		Profile:        "work",
		ProfileOptions: []string{"default", "work", "prod"},
		ProfileSettings: map[string]ProfileSettings{
			"default": {Model: "default-model"},
			"work":    {Model: "work-model"},
			"prod":    {Model: "prod-model"},
		},
		Theme: "tokyo-night",
	})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.handleModelCommand("")
	m.modelPickerIndex = 1
	m.resize()
	m.refreshViewport(true)

	rawView := m.View().Content
	view := xansi.Strip(rawView)
	lines := strings.Split(view, "\n")
	pickerLine := lines[m.viewport.Height()+2]
	composerTop := lines[m.viewport.Height()+m.modelPickerHeight()]

	assert.Contains(t, pickerLine, "prod/prod-model")
	assert.NotContains(t, view, "(Default)")
	assert.Contains(t, composerTop, "$0.00 · work/work-model · medium")
	profileStart, _ := styleSequences(m.profileStyle(m.profileIndex))
	selectedStart, _ := styleSequences(inputLabelStyle.Background(themeColor(m.theme.ProfileSelected)))
	assert.Contains(t, rawView, profileStart+"work/work-model")
	assert.Contains(t, rawView, selectedStart)
	assert.NotContains(t, view, "→")
	assert.NotContains(t, view, "ACTIVE")
	assert.NotContains(t, view, "repo")

	m.handleModelCommand("default/default-model")
	assert.Equal(t, "default", m.profile)
	m.handleModelCommand("")
	assert.Contains(t, xansi.Strip(m.renderModelPicker()), "prod/prod-model")
}

func TestReasoningPickerRendersBesideModel(t *testing.T) {
	m := newModel(context.Background(), Config{
		Profile:                "work",
		Model:                  "model-a",
		ProfileOptions:         []string{"default", "work"},
		ReasoningEffort:        "medium",
		ReasoningEffortOptions: []string{"low", "medium", "high"},
		Theme:                  "tokyo-night",
	})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 24
	m.resize()
	m.openReasoningPicker()
	m.reasoningPickerIndex = 2
	m.resize()
	m.refreshViewport(true)

	view := xansi.Strip(m.View().Content)
	lines := strings.Split(view, "\n")
	pickerLine := lines[m.viewport.Height()+2]
	composerTop := lines[m.viewport.Height()+m.reasoningPickerHeight()]

	assert.Contains(t, pickerLine, "high")
	assert.Contains(t, composerTop, "work")
	assert.Contains(t, composerTop, "$0.00 · work/model-a · medium")
}

func TestComposerTopLabelVisibilityAndClickBounds(t *testing.T) {
	for _, tt := range []struct {
		name          string
		profile       string
		selectedModel string
		outerWidth    int
		want          string
		modelShown    bool
		effortShown   bool
	}{
		{"full", "flair", "claude-opus-5", 80, "$0.00 · flair/claude-opus-5 · medium", true, true},
		{"same names visible", "medium", "medium", 60, "$0.00 · medium/medium · medium", true, true},
		{"same names with effort hidden", "medium", "medium", 27, "$0.00 · medium/medium", true, false},
		{"same names with model hidden", "medium", "medium", 20, "$0.00 · medium", false, true},
		{"model hidden but effort visible", "medium", "a-very-long-model-name", 29, "$0.00 · medium", false, true},
		{"no profile and effort hidden", "", "medium", 20, "$0.00 · medium", true, false},
		{"no profile and effort visible", "", "medium", 29, "$0.00 · medium · medium", true, true},
		{"only cost fits", "medium", "medium", 11, "$0.00", false, false},
		{"wide characters", "开发", "模型", 40, "$0.00 · 开发/模型 · medium", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := newThemeTestModel(t, Config{
				Remote:                 true,
				Profile:                tt.profile,
				ProfileOptions:         []string{tt.profile, "other"},
				Model:                  tt.selectedModel,
				ReasoningEffort:        "medium",
				ReasoningEffortOptions: []string{"low", "medium", "high"},
				Theme:                  "tokyo-night",
			})
			m.width = tt.outerWidth + tuiLeftMargin + tuiRightMargin
			m.resize()
			assert.Equal(t, tt.want, m.inputTopRightLabel())
			assert.Equal(t, tt.want, xansi.Strip(m.renderInputTopLabel(tt.want)), "hidden values must not be rendered through matching text")
			border := xansi.Strip(m.renderInputTopBorder())
			assert.Equal(t, tt.outerWidth, lipgloss.Width(border))
			assert.Equal(t, border, strings.Split(xansi.Strip(m.renderInputBox()), "\n")[0], "cost and settings remain on the top border")
			visible := fitVisible(tt.want, tt.outerWidth-4)
			assert.Contains(t, border, visible)
			if visible == tt.want {
				assert.True(t, strings.HasSuffix(border, " "+tt.want+" ─╮"), "cost and settings stay right-aligned")
			}
			modelStart, modelEnd, modelOK := m.modelLabelBoundsInBlock()
			effortStart, effortEnd, effortOK := m.reasoningEffortLabelBoundsInBlock()
			assert.Equal(t, tt.modelShown, modelOK)
			assert.Equal(t, tt.effortShown, effortOK)

			var expectedModelStart, expectedModelEnd, expectedEffortStart, expectedEffortEnd int
			if tt.modelShown {
				label := (modelOption{profile: tt.profile, model: tt.selectedModel}).label()
				labelStart := strings.Index(border, "$0.00")
				expectedModelStart = lipgloss.Width(border[:labelStart] + "$0.00 · ")
				expectedModelEnd = expectedModelStart + lipgloss.Width(label)
				assert.Equal(t, expectedModelStart, modelStart)
				assert.Equal(t, expectedModelEnd, modelEnd)
				assert.Equal(t, label, xansi.Cut(border, modelStart, modelEnd))
				assert.Contains(t, m.renderInputTopBorder(), renderPersistentStyle(m.profileStyle(m.profileIndex), label))
			}
			if tt.effortShown {
				effortByteIndex := strings.LastIndex(border, "medium")
				expectedEffortStart = lipgloss.Width(border[:effortByteIndex])
				expectedEffortEnd = expectedEffortStart + len("medium")
				assert.Equal(t, expectedEffortStart, effortStart)
				assert.Equal(t, expectedEffortEnd, effortEnd)
				assert.Equal(t, "medium", xansi.Cut(border, effortStart, effortEnd))
				assert.Contains(t, m.renderInputTopBorder(), renderPersistentStyle(m.reasoningEffortStyle(m.reasoningEffortIndex), "medium"))
			}
			// Exercise actual mouse routing, including separators, model text, and
			// duplicate names that must not acquire a hidden setting's click region.
			for x := 0; x < tt.outerWidth; x++ {
				updated, _ := m.Update(tea.MouseClickMsg{
					Button: tea.MouseLeft,
					X:      tuiLeftMargin + x,
					Y:      m.viewport.Height(),
				})
				*m = updated.(model)
				assert.Equal(t, tt.modelShown && x >= expectedModelStart && x < expectedModelEnd, m.modelPickerOpen, "model click at column %d", x)
				assert.Equal(t, tt.effortShown && x >= expectedEffortStart && x < expectedEffortEnd, m.reasoningPickerOpen, "effort click at column %d", x)
				m.modelPickerOpen = false
				m.closeReasoningPicker()
				m.resize()
			}
		})
	}
}

func TestComposerSettingsKeyboardShortcutsWithHiddenLabels(t *testing.T) {
	m := newThemeTestModel(t, Config{
		Remote:                 true,
		Profile:                "medium",
		ProfileOptions:         []string{"medium", "work"},
		Model:                  "medium",
		ReasoningEffort:        "medium",
		ReasoningEffortOptions: []string{"low", "medium", "high"},
	})
	m.width = 20 + tuiLeftMargin + tuiRightMargin
	m.resize()
	assert.Equal(t, "$0.00 · medium", m.inputTopRightLabel())
	updated, _ := m.Update(keyPressWithMod('t', tea.ModCtrl))
	*m = updated.(model)
	assert.True(t, m.modelPickerOpen)
	updated, _ = m.Update(keyPressWithMod('y', tea.ModCtrl))
	*m = updated.(model)
	assert.False(t, m.modelPickerOpen)
	assert.True(t, m.reasoningPickerOpen)
}

func TestSlashCommandSuggestionsRenderAboveComposerWithThemeColors(t *testing.T) {
	m := newModel(context.Background(), Config{Theme: "tokyo-night", Profile: "flair", Model: "test-model"})
	t.Cleanup(m.cancel)
	m.width = 160
	m.height = 24
	m.resize()
	m.slashCommands = []slashcommands.Command{
		{Name: "goal", Description: "Set the active goal", Hint: "objective"},
		{Name: "review", Description: "Review changes", Hint: "target", Placeholder: "/review target"},
	}
	m.textarea.SetValue("/")
	m.slashCommandIndex = 1
	m.resize()
	m.refreshViewport(true)

	rawView := m.View().Content
	view := xansi.Strip(rawView)
	lines := strings.Split(view, "\n")
	suggestionsTop := lines[m.viewport.Height()]
	composerTop := lines[m.viewport.Height()+m.slashCommandSuggestionsHeight()]

	assert.Contains(t, suggestionsTop, "/goal")
	assert.Contains(t, suggestionsTop, "Set the active goal")
	assert.NotContains(t, suggestionsTop, "objective")
	assert.Contains(t, view, "/review")
	assert.NotContains(t, view, "target")
	assert.Contains(t, composerTop, "flair/test-model")
	assert.Equal(t, tuiLeftMargin+m.inputOuterWidth(), lipgloss.Width(suggestionsTop))
	nameStart, _ := styleSequences(slashCommandNameStyle)
	selectedStart, _ := styleSequences(slashCommandSelectedStyle)
	assert.Contains(t, rawView, nameStart+"/review")
	assert.Contains(t, rawView, selectedStart)
	assert.NotContains(t, suggestionsTop, "│")
	assert.NotContains(t, suggestionsTop, "╰")
}

func TestSlashCommandUsageHintRendersInComposerPlaceholder(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 100
	m.height = 24
	m.resize()
	m.slashCommands = []slashcommands.Command{{
		Name:        "review",
		Description: "Review changes",
		Placeholder: "/review [target=HEAD] additional instructions",
	}}
	m.textarea.SetValue("/review ")
	m.resize()

	view := xansi.Strip(m.View().Content)

	assert.Contains(t, view, "/review [target=HEAD] additional instructions")
	assert.NotContains(t, view, "/review \n")
}

func TestSlashCommandSuggestionsUseCompactRowLimits(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 120
	m.height = 40
	m.resize()
	for i := 0; i < 10; i++ {
		m.slashCommands = append(m.slashCommands, slashcommands.Command{Name: fmt.Sprintf("cmd-%d", i), Description: "Command description"})
	}
	m.textarea.SetValue("/")
	m.resize()

	assert.Equal(t, slashCommandBareQueryMaxRows, m.slashCommandSuggestionsHeight())

	m.textarea.SetValue("/cmd")
	m.resize()

	assert.Equal(t, slashCommandFilteredQueryMaxRows, m.slashCommandSuggestionsHeight())
}

func TestUISelectDialogRendersVisibleWindowAndScrollMarkers(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 14
	m.resize()
	options := []string{"one", "two", "three", "four", "five", "six"}
	m.openUIPrompt(uiPromptState{
		mode:        uiPromptSelect,
		title:       "Pick one",
		message:     "Choose carefully",
		options:     options,
		selectIndex: 4,
		response:    make(chan extensions.UIInputResponse, 1),
	})
	m.resize()

	plain := xansi.Strip(m.renderUIDialog())

	assert.Equal(t, 4, m.maxUISelectRows())
	assert.Equal(t, 1, visibleUISelectStart(len(options), 4, m.maxUISelectRows()))
	assert.Contains(t, plain, "↑ more")
	assert.Contains(t, plain, "› five")
	assert.Contains(t, plain, "↓ more")
	assert.NotContains(t, plain, "│   one")
}

func TestRunningIndicatorRendersInComposerBottomBorder(t *testing.T) {
	m := newModel(context.Background(), Config{CWD: "/tmp/kodelet-workspace"})
	t.Cleanup(m.cancel)
	m.width = 72
	m.height = 12
	m.resize()
	m.running = true
	m.entries = []chatEntry{{kind: entryUser, content: "hello"}}
	m.refreshViewport(true)

	transcript := xansi.Strip(m.viewport.View())
	rawView := m.View().Content
	view := xansi.Strip(rawView)
	lines := strings.Split(view, "\n")
	bottomBorder := lines[len(lines)-1]
	rawLines := strings.Split(rawView, "\n")
	rawBottomBorder := rawLines[len(rawLines)-1]

	assert.NotContains(t, transcript, "Following the thread…")
	assert.NotContains(t, transcript, "working…")
	assert.Contains(t, bottomBorder, "~ Following the thread…")
	assert.Contains(t, bottomBorder, "Following the thread…")
	assert.NotContains(t, bottomBorder, "working…")
	assert.Contains(t, bottomBorder, displayCWD(m.cwd))
	assert.Equal(t, 1, lipgloss.Width(m.flowingWaterFrame()))
	assert.Equal(t, 1, utf8.RuneCountInString(m.flowingWaterFrame()))
	flowStart, _ := styleSequences(composerFlowStyle)
	labelStart, _ := styleSequences(composerLabelStyle)
	assert.Contains(t, rawBottomBorder, flowStart+"~")
	assert.Contains(t, rawBottomBorder, labelStart+" Following the thread…")
	assert.Contains(t, rawBottomBorder, labelStart+" "+displayCWD(m.cwd))

	m.workingFrame = 8
	view = xansi.Strip(m.View().Content)
	lines = strings.Split(view, "\n")
	bottomBorder = lines[len(lines)-1]

	assert.Contains(t, bottomBorder, "≈ Following the thread…")
	assert.Equal(t, 1, lipgloss.Width(m.flowingWaterFrame()))
	assert.Equal(t, 1, utf8.RuneCountInString(m.flowingWaterFrame()))

	m.workingFrame = 16
	view = xansi.Strip(m.View().Content)
	lines = strings.Split(view, "\n")
	bottomBorder = lines[len(lines)-1]

	assert.Contains(t, bottomBorder, "≋ Following the thread…")
	assert.Equal(t, 1, lipgloss.Width(m.flowingWaterFrame()))
	assert.Equal(t, 1, utf8.RuneCountInString(m.flowingWaterFrame()))

	m.workingFrame = 36
	view = xansi.Strip(m.View().Content)
	lines = strings.Split(view, "\n")
	bottomBorder = lines[len(lines)-1]

	assert.Contains(t, bottomBorder, "Gathering the next clue…")
	assert.Contains(t, bottomBorder, displayCWD(m.cwd))

	m.running = false
	m.refreshViewport(true)
	view = xansi.Strip(m.View().Content)
	lines = strings.Split(view, "\n")
	bottomBorder = lines[len(lines)-1]

	assert.NotContains(t, bottomBorder, "Following the thread…")
	assert.NotContains(t, bottomBorder, "Gathering the next clue…")
	assert.NotContains(t, bottomBorder, "working…")
	assert.Contains(t, bottomBorder, displayCWD(m.cwd))
}

func TestReadinessLabelPreservesActivityPriority(t *testing.T) {
	m := newModel(t.Context(), Config{})
	t.Cleanup(m.cancel)
	m.readyDuration = 1200 * time.Millisecond
	assert.Equal(t, "Ready · 1.2 s", m.inputBottomLeftLabel())
	m.status = "editing"
	assert.Equal(t, "Editing…", m.inputBottomLeftLabel())
	m.status = "ready"
	m.resourcesLoading = true
	assert.Equal(t, m.spinnerGlyph()+" Loading extensions…", m.inputBottomLeftLabel())
	m.err = assert.AnError
	assert.Equal(t, "Error", m.inputBottomLeftLabel())
	m.running = true
	assert.Contains(t, m.inputBottomLeftLabel(), "Following the thread…")
}

func TestStartupAndReloadLabelsUseExistingSpinner(t *testing.T) {
	for _, label := range []string{"Starting…", "Loading extensions…", "Reloading extensions…"} {
		t.Run(label, func(t *testing.T) {
			m := newModel(t.Context(), Config{})
			t.Cleanup(m.cancel)
			m.width, m.height = 80, 12
			m.resize()
			m.startupPending = label == "Starting…"
			m.resourceReload = label == "Reloading extensions…"
			m.resourcesLoading = label == "Loading extensions…" || m.resourceReload
			firstGlyph := m.spinnerGlyph()
			assert.Equal(t, firstGlyph+" "+label, m.inputBottomLeftLabel())
			assert.Contains(t, xansi.Strip(m.View().Content), firstGlyph+" "+label)
			updated, command := m.Update(spinner.TickMsg{})
			m = updated.(model)
			assert.NotNil(t, command)
			assert.NotEqual(t, firstGlyph, m.spinnerGlyph())
			assert.Equal(t, m.spinnerGlyph()+" "+label, m.inputBottomLeftLabel())
			assert.Contains(t, xansi.Strip(m.View().Content), m.spinnerGlyph()+" "+label)
			if m.resourceReload {
				m.running = true
				assert.Contains(t, m.inputBottomLeftLabel(), "Reloading extensions")
				m.resourcesLoading = false
				assert.NotContains(t, m.inputBottomLeftLabel(), "Reloading extensions", "agent continues after discovery refresh")
			}
		})
	}
}

func TestTranscriptSpinnerAnimatesWithoutViewportRefresh(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 40
	m.resize()
	m.running = true
	result := tooltypes.StructuredToolResult{
		ToolName: "code_execute",
		Success:  true,
		Metadata: tooltypes.CodeExecutionMetadata{
			Status: "running",
			Calls: []tooltypes.CodeExecutionCall{
				{CallID: "one", ToolName: "bash", Status: "queued"},
				{CallID: "two", ToolName: "web_fetch", Status: "running"},
				{CallID: "three", ToolName: "file_read", Status: "completed"},
			},
		},
	}
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind:     blockThoughts,
			thoughts: []thoughtBlock{{text: "working"}},
		}, {
			kind:  blockTools,
			tools: []toolCall{{name: "code_execute", structured: &result}},
		}},
	}}
	m.refreshViewport(true)

	viewportContent := m.viewport.View()
	firstGlyph := m.spinnerGlyph()
	firstView := xansi.Strip(m.View().Content)
	require.Equal(t, 1, lipgloss.Width(transcriptSpinnerPlaceholder))
	assert.Contains(t, viewportContent, transcriptSpinnerPlaceholder)
	labels := []string{"Thinking…", "Code execution", "bash · queued… ▸", "web_fetch · running… ▸"}
	for _, label := range labels {
		assert.Contains(t, firstView, firstGlyph+" "+label)
	}

	updated, _ := m.Update(spinner.TickMsg{})
	m = updated.(model)
	secondGlyph := m.spinnerGlyph()
	secondView := xansi.Strip(m.View().Content)

	assert.NotEqual(t, firstGlyph, secondGlyph)
	assert.Equal(t, viewportContent, m.viewport.View())
	for _, label := range labels {
		assert.Contains(t, secondView, secondGlyph+" "+label)
	}
	assert.Contains(t, secondView, "✓ file_read · completed")
	assert.NotContains(t, secondView, "Child tool details", "spinners do not expand child rows")
	assert.NotContains(t, secondView, transcriptSpinnerPlaceholder)
}

func TestElapsedPlaceholdersUpdateMultipleToolsWithoutViewportRefresh(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.running = true
	observedAt := time.Now().Add(time.Hour)
	taskResult := &tooltypes.StructuredToolResult{
		ToolName:  "code_search",
		Success:   true,
		Timestamp: observedAt,
		Metadata: &tooltypes.ExtensionToolMetadata{
			ToolName: "code_search",
			Data: map[string]any{"taskRun": map[string]any{
				"version": 1, "revision": 1, "kind": "code_search", "status": "running", "phase": "working", "title": "Searching code", "elapsedMs": 60000,
				"counts": map[string]any{"succeeded": 0, "failed": 0, "running": 1}, "activities": []any{},
			}},
		},
	}
	bashResult := &tooltypes.StructuredToolResult{
		ToolName:  "bash",
		Success:   true,
		Timestamp: observedAt,
		Metadata: &tooltypes.BashMetadata{
			Command:       "mise run test",
			ExecutionTime: 7 * time.Second,
		},
	}
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockTools,
			tools: []toolCall{
				{name: "code_search", structured: taskResult},
				{name: "bash", structured: bashResult},
			},
		}},
	}}
	m.refreshViewport(true)

	require.Len(t, m.transcriptElapsedClocks, 2)
	cachedTranscript := m.viewport.View()
	initialView := xansi.Strip(m.View().Content)
	require.Contains(t, initialView, "1 running · 1m 00s")
	require.Contains(t, initialView, "$ mise run test  ·  7s")

	taskResult.Timestamp = time.Now().Add(-10 * time.Second)
	bashResult.Timestamp = time.Now().Add(-2 * time.Second)
	updated, _ := m.Update(spinner.TickMsg{})
	m = updated.(model)
	updatedView := xansi.Strip(m.View().Content)

	assert.Equal(t, cachedTranscript, m.viewport.View())
	assert.Contains(t, updatedView, "1 running · 1m 10s")
	assert.Contains(t, updatedView, "$ mise run test  ·  9s")
}

func TestElapsedPlaceholderSurvivesWrapping(t *testing.T) {
	m := model{captureTranscriptElapsed: true}
	placeholder := m.transcriptElapsedPlaceholder(func(time.Time) string { return "7s" })
	require.Len(t, m.transcriptElapsedClocks, 1)
	clock := m.transcriptElapsedClocks[0]

	wrapped := wrapPreservingWhitespace(strings.Repeat("x", 9)+placeholder, 10)
	for _, marker := range clock.markers {
		token := transcriptElapsedMarker(marker)
		assert.Equal(t, 1, lipgloss.Width(token))
		assert.Equal(t, 1, strings.Count(wrapped, token))
	}

	rendered := m.renderTranscriptPlaceholders(wrapped, time.Time{})
	assert.Contains(t, rendered, "xxxxxxxxx7\ns")
	assert.NotContains(t, rendered, transcriptElapsedPlaceholderSuffix)
}

func TestElapsedPlaceholderOverflowRebuildsTranscriptAtWiderValue(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	m.running = true
	taskResult := &tooltypes.StructuredToolResult{
		ToolName:  "code_search",
		Success:   true,
		Timestamp: time.Now().Add(time.Hour),
		Metadata: &tooltypes.ExtensionToolMetadata{
			ToolName: "code_search",
			Data: map[string]any{"taskRun": map[string]any{
				"version": 1, "revision": 1, "kind": "code_search", "status": "running", "phase": "working", "title": "Searching code", "elapsedMs": int64((99*time.Hour + 59*time.Minute) / time.Millisecond),
				"counts": map[string]any{"succeeded": 0, "failed": 0, "running": 1}, "activities": []any{},
			}},
		},
	}
	m.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind:  blockTools,
			tools: []toolCall{{name: "code_search", structured: taskResult}},
		}},
	}}
	m.refreshViewport(true)

	require.Len(t, m.transcriptElapsedClocks, 1)
	require.Equal(t, 7, m.transcriptElapsedClocks[0].width)
	cachedTranscript := m.viewport.View()

	taskResult.Timestamp = time.Now().Add(-2 * time.Minute)
	updated, _ := m.Update(spinner.TickMsg{})
	m = updated.(model)

	require.Len(t, m.transcriptElapsedClocks, 1)
	assert.Equal(t, 8, m.transcriptElapsedClocks[0].width)
	assert.NotEqual(t, cachedTranscript, m.viewport.View())
	assert.Contains(t, xansi.Strip(m.View().Content), "1 running · 100h 01m")
}

func TestElapsedPlaceholdersResetWhenSwitchingConversations(t *testing.T) {
	m := newModel(context.Background(), Config{})
	t.Cleanup(m.cancel)
	m.width = 80
	m.height = 24
	m.resize()
	first := m.conversationState
	first.running = true
	first.entries = []chatEntry{{
		kind: entryAssistant,
		blocks: []assistantBlock{{
			kind: blockTools,
			tools: []toolCall{{
				name:      "bash",
				input:     `{"command":"sleep 10"}`,
				startedAt: time.Now().Add(-2 * time.Second),
			}},
		}},
	}}
	m.refreshViewport(true)
	require.Len(t, m.transcriptElapsedClocks, 1)

	second := newConversationState("second", "second", false, m.conversationDefaults)
	second.entries = []chatEntry{{kind: entryUser, content: "second transcript"}}
	m.conversations[second.key] = second
	activated, _ := m.activateConversation(second.key)
	require.True(t, activated)
	assert.Empty(t, m.transcriptElapsedClocks)
	assert.Contains(t, xansi.Strip(m.View().Content), "second transcript")

	activated, _ = m.activateConversation(first.key)
	require.True(t, activated)
	require.Len(t, m.transcriptElapsedClocks, 1)
	assert.Contains(t, xansi.Strip(m.View().Content), "$ sleep 10  ·  ")
}

func TestComposerLabelThemeColors(t *testing.T) {
	t.Cleanup(func() { applyTheme(themes[DefaultThemeName]) })
	for _, theme := range themes {
		assert.Equal(t, theme.ThoughtBody, theme.ComposerLabel)
		assert.NotEmpty(t, theme.ComposerFlow)
		assert.NotEmpty(t, theme.SlashCommand.Selected)
		assert.Equal(t, theme.ThoughtBody, theme.SlashCommand.Description)
		assert.Equal(t, theme.ThoughtBody, theme.SlashCommand.Hint)
		applyTheme(theme)
		label := renderComposerBottomLeftLabel("9 extensions · 627 ms")
		assert.Equal(t, themeColor(theme.ComposerFlow), composerFlowStyle.GetForeground())
		assert.Equal(t, themeColor(theme.ComposerLabel), composerLabelStyle.GetForeground())
		accent, _ := styleSequences(composerFlowStyle)
		muted, _ := styleSequences(composerLabelStyle)
		assert.Contains(t, label, accent+"9", theme.Name)
		assert.Contains(t, label, muted+" extensions · 627 ms", theme.Name)
	}
	assert.Equal(t, themes[DefaultThemeName].Markdown.Code, themes[DefaultThemeName].SlashCommand.Command)
}

func TestNewModelUsesConfiguredTheme(t *testing.T) {
	m := newModel(context.Background(), Config{Theme: " tokyo-night "})
	t.Cleanup(m.cancel)

	assert.Equal(t, "tokyo-night", m.theme.Name)
}

func TestValidateThemeName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	assert.NoError(t, ValidateThemeName(DefaultThemeName))
	assert.NoError(t, ValidateThemeName(LightThemeName))
	assert.NoError(t, ValidateThemeName(AutoThemeName))
	assert.NoError(t, ValidateThemeName(""))
	assert.ErrorContains(t, ValidateThemeName("missing-theme"), "unknown TUI theme")
}

func TestRenderExitSummary(t *testing.T) {
	summary := renderExitSummary(" conversation-123 ", llmtypes.Usage{
		InputTokens:              1200,
		OutputTokens:             300,
		CacheCreationInputTokens: 40,
		CacheReadInputTokens:     60,
		InputCost:                0.01,
		OutputCost:               0.02,
		CacheCreationCost:        0.003,
		CacheReadCost:            0.001,
		CurrentContextWindow:     1600,
		MaxContextWindow:         3200,
	})

	assert.Contains(t, summary, "Conversation ID: conversation-123")
	assert.Contains(t, summary, "Token usage: 1.2K input · 300 output · 40 cache write · 60 cache read · 1.6K total")
	assert.Contains(t, summary, "Context window: 1.6K/3.2K (50%)")
	assert.Contains(t, summary, "Cost: $0.0340")
	assert.Contains(t, summary, "Resume: kodelet chat -r conversation-123")
	assert.Empty(t, renderExitSummary(" ", llmtypes.Usage{}))
}
