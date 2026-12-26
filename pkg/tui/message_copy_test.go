package tui

import (
	"context"
	"image/color"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const copyTestReply = "Run **all** tests with `mise run test`, then check coverage has not dropped."

// copyTestScreen is the transcript of newCopyTestModel, without trailing spaces.
var copyTestScreen = []string{
	" ▎",
	" ▎  Please run every test in the repository and tell me",
	" ▎  what failed",
	" ▎",
	"",
	" ✓ Used 1 tool ▸",
	"",
	" Run all tests with mise run test, then check coverage has",
	" not dropped.",
}

func newCopyTestModel(t *testing.T) (model, *string) {
	t.Helper()
	m := newSizedTestModel(t, Config{}, 60, 24)
	copied := new(string)
	m.writeClipboard = func(_ context.Context, text string) error {
		*copied = text
		return nil
	}
	m.entries = []chatEntry{
		{kind: entryUser, content: "Please run every test in the repository and tell me what failed"},
		{kind: entryAssistant, blocks: []assistantBlock{
			{kind: blockTools, tools: []toolCall{{name: "bash", result: "ok", done: true}}},
			{kind: blockText, text: copyTestReply},
		}},
	}
	m.refreshViewport(false)
	return m, copied
}

func transcriptRows(m model) []string {
	rows := strings.Split(xansi.Strip(m.View().Content), "\n")[:m.viewport.Height()]
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return rows
}

func hover(m *model, y int) copyLabel {
	m.step(tea.MouseMotionMsg{X: 5, Y: y, Button: tea.MouseNone})
	return m.copyLabel()
}

// clickCopy clicks the visible label and delivers the clipboard result.
func clickCopy(t *testing.T, m *model) tea.Cmd {
	t.Helper()
	label := m.copyLabel()
	cmd := m.step(tea.MouseClickMsg{X: tuiLeftMargin + label.column, Y: label.row, Button: tea.MouseLeft})
	require.NotNil(t, cmd)
	return m.step(cmd())
}

func TestCopyLabelFollowsTheHoveredMessage(t *testing.T) {
	m, _ := newCopyTestModel(t)
	for y := range copyTestScreen {
		hover(&m, y)
		want := slices.Clone(copyTestScreen)
		switch {
		case y <= 3:
			want[0] += strings.Repeat(" ", 51) + copyText // Inside the panel.
		case y >= 6:
			want[6] = strings.Repeat(" ", 55) + copyText // Above the reply.
		}
		assert.Equal(t, want, transcriptRows(m)[:len(want)], "pointer on row %d", y)
	}

	m.step(textKeyPress("a"))
	assert.Zero(t, m.copyLabel(), "typing hides the label")
	m.shortcutsOpen = true
	assert.Zero(t, hover(&m, 1), "dialogs cover the transcript")
}

func TestClickingCopyCopiesTheOriginalMessage(t *testing.T) {
	m, copied := newCopyTestModel(t)
	hover(&m, 7)
	assert.Nil(t, m.step(tea.MouseClickMsg{X: 5, Y: m.copyLabel().row, Button: tea.MouseLeft}), "only the label copies")

	clickCopy(t, &m)
	assert.Equal(t, copyTestReply, *copied, "markdown is copied unwrapped")
	assert.Equal(t, copiedText, m.copyLabel().text)
	earlier := m.copied

	assert.Equal(t, copyText, hover(&m, 1).text, "other messages keep their label")
	clickCopy(t, &m)
	assert.Equal(t, m.entries[0].content, *copied)
	m.step(copiedExpiredMsg{earlier})
	assert.Equal(t, copiedText, m.copyLabel().text, "an earlier copy's timer is ignored")
	m.step(copiedExpiredMsg{m.copied})
	assert.Equal(t, copyText, m.copyLabel().text)

	m.writeClipboard = func(context.Context, string) error { return errors.New("no local clipboard") }
	batch, ok := clickCopy(t, &m)().(tea.BatchMsg)
	require.True(t, ok)
	assert.Equal(t, tea.SetClipboard(m.entries[0].content)(), batch[0](), "the terminal writes the clipboard instead")
}

func TestCopyLabelCoversNoTextWhileScrolling(t *testing.T) {
	paragraph := strings.Repeat("word ", 29) // Two full lines and a short one.
	long := strings.TrimSpace(strings.Repeat(paragraph+"\n\n", 20))
	for _, entry := range []chatEntry{
		{kind: entryUser, content: long},
		{kind: entryAssistant, blocks: []assistantBlock{{kind: blockText, text: long}}},
	} {
		m, _ := newCopyTestModel(t)
		m.entries = []chatEntry{entry}
		m.refreshViewport(false)
		for offset := 5; offset < 9; offset++ {
			m.viewport.SetYOffset(offset)
			m.pointer.Y = -1
			rest := transcriptRows(m)
			row := hover(&m, 8).row
			assert.LessOrEqual(t, row, 2, "near the top")
			label, ok := strings.CutPrefix(transcriptRows(m)[row], rest[row])
			assert.True(t, ok && strings.TrimSpace(label) == copyText, "covers %q", rest[row])
		}
	}
}

func TestSkipIdleHoverKeepsOnlyVisibleChanges(t *testing.T) {
	m, _ := newCopyTestModel(t)
	const label = 53 // The first column of the panel's label.
	for _, move := range []struct {
		name    string
		x, y    int
		redraws bool
	}{
		{"nothing to copy", 5, 5, false},
		{"onto a message", 5, 1, true},
		{"within the message", 20, 2, false},
		{"onto the label", label, 0, true},
		{"along the label", label + 1, 0, false},
		{"onto the reply", 5, 7, true},
		{"off every message", 5, 5, true},
	} {
		kept := skipIdleHover(m, tea.MouseMotionMsg{X: move.x, Y: move.y, Button: tea.MouseNone})
		assert.Equal(t, move.redraws, kept != nil, move.name)
	}
	drag := tea.MouseMotionMsg{X: 5, Y: 5, Button: tea.MouseLeft}
	assert.Equal(t, drag, skipIdleHover(m, drag))
}

func TestUserPanelFillsTheTranscriptWidth(t *testing.T) {
	m, _ := newCopyTestModel(t)
	m.step(tea.BackgroundColorMsg{Color: color.White})
	assert.Equal(t, color.RGBA{R: 0xea, G: 0xea, B: 0xea, A: 0xff}, m.messageTint())
	m.step(tea.BackgroundColorMsg{Color: color.RGBA{R: 0x28, G: 0x28, B: 0x28, A: 0xff}})

	screen := uv.NewScreenBuffer(m.width, m.height)
	uv.NewStyledString(m.View().Content).Draw(screen, screen.Bounds())
	for y := range m.viewport.Height() {
		for x := range m.width {
			var want color.Color
			if y <= 3 && x >= tuiLeftMargin && x < tuiLeftMargin+m.inputOuterWidth() {
				want = color.RGBA{R: 0x3c, G: 0x3c, B: 0x3c, A: 0xff}
			}
			assert.Equal(t, want, screen.CellAt(x, y).Style.Bg, "cell %d,%d", x, y)
		}
	}
}

func TestLocalClipboardIsNotUsedOverSSH(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "10.0.0.1 1 10.0.0.2 22")
	assert.Error(t, writeLocalClipboard(t.Context(), "text"))
}
