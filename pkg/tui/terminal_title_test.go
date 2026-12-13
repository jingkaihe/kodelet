package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSanitizeTerminalTitle(t *testing.T) {
	assert.Equal(t, "Project | Working | Thread", sanitizeTerminalTitle("  Project\t|\nWorking\x1b\x07\u009D\u009C |  Thread  "))
	assert.Equal(t, "Project Title", sanitizeTerminalTitle("Pro\u202Ej\u2066e\u200Fc\u061Ct\u200B \uFEFFT\u2060itle"))
	assert.Equal(t, "reponame", sanitizeTerminalTitle("re\U000E0067po\u0600na\U0001D173me"))
	assert.Equal(t, "abcd", sanitizeTerminalTitle("a\u034Fb\u2065c\uFE0Fd\U000E0100"))

	prefix := strings.Repeat("界", maxTerminalTitleChars-1)
	assert.Equal(t, prefix+"b", sanitizeTerminalTitle(prefix+"bc"))
	assert.Equal(t, prefix+"b", sanitizeTerminalTitle(prefix+" b"), "preserve the last visible character over a pending space")
}

func TestViewDeclaresTerminalTitleState(t *testing.T) {
	m := newTestModel(t, Config{CWD: "/tmp/myproject"})
	m.terminalTitleEpoch = time.Now().Add(time.Hour)
	titleAt := func(elapsed time.Duration) string {
		return m.terminalTitleText(m.terminalTitleEpoch.Add(elapsed))
	}
	assert.Equal(t, "myproject", m.View().WindowTitle)

	m.running = true
	assert.Equal(t, "⠋ myproject", m.View().WindowTitle)
	assert.Equal(t, "⠙ myproject", titleAt(100*time.Millisecond))
	assert.Equal(t, "⠏ myproject", titleAt(950*time.Millisecond))
	assert.Equal(t, "⠋ myproject", titleAt(time.Second))

	m.activeUIPrompt = &uiPromptState{}
	assert.Equal(t, "[ ! ] Action Required | myproject", m.View().WindowTitle)
	assert.Equal(t, "[ ? ] Action Required | myproject", titleAt(time.Second))
	assert.Equal(t, "[ ! ] Action Required | myproject", titleAt(2*time.Second))

	m.cwd = ""
	assert.Equal(t, "[ ! ] Action Required", m.View().WindowTitle)
	m.activeUIPrompt = nil
	assert.Equal(t, "⠋", m.View().WindowTitle)
	m.running = false
	assert.Empty(t, m.View().WindowTitle)
}
