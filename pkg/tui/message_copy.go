package tui

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/pkg/errors"
)

const (
	copyText   = "copy"
	copiedText = "copied" // The longer label.
)

// messageRegion locates a copyable message in the rendered transcript. Its first
// line, a panel's padding or the blank line above a reply, holds the copy label.
type messageRegion struct {
	start, end int // end is the line after the last.
	panel      bool
	text       string
}

// copyLabel is the hovered message's label. The zero value is no label.
type copyLabel struct {
	message     messageRegion
	text        string
	row, column int  // Within the viewport.
	hovered     bool // The pointer is on the label itself.
}

// copiedMessage reports a copy. Its pointer tells apart repeated copies.
type copiedMessage struct {
	text    string
	written bool // Otherwise the terminal must write the clipboard.
}

type copiedExpiredMsg struct{ copied *copiedMessage }

func (m model) copyLabel() copyLabel {
	top, height, right := m.viewport.YOffset(), m.viewport.Height(), m.viewport.Width()
	if m.pointer.Y < 0 || m.pointer.Y >= height || m.infoDialogOpen() || m.activeUIPrompt != nil ||
		m.conversationPicker != nil || m.modelPickerOpen || m.reasoningPickerOpen {
		return copyLabel{}
	}
	if _, _, covered := m.extensionSurfaceAt(m.pointer.X, m.pointer.Y); covered {
		return copyLabel{}
	}
	index := slices.IndexFunc(m.messageRegions, func(region messageRegion) bool {
		return region.text != "" && region.start <= top+m.pointer.Y && top+m.pointer.Y < region.end
	})
	if index < 0 {
		return copyLabel{}
	}
	label := copyLabel{message: m.messageRegions[index], text: copyText}
	if m.copied != nil && m.copied.text == label.message.text {
		label.text = copiedText
	}
	if label.message.panel {
		right -= userPanelPadding
	}

	// Use the first visible line with room. If the message's first line has
	// scrolled away and none has, cover the end of the top one.
	first, last := max(label.message.start, top), min(label.message.end, top+height)
	free := slices.IndexFunc(m.transcriptLines[first:last], func(line string) bool {
		return xansi.StringWidth(strings.TrimRight(xansi.Strip(line), " ")) < right-len(copiedText)
	})
	label.row = first - top + max(0, free)
	label.column = max(1, right-len(label.text))

	// The cells either side count, since the label is a small target.
	x := m.pointer.X - tuiLeftMargin
	label.hovered = m.pointer.Y == label.row && x >= label.column-1 && x <= label.column+len(label.text)
	return label
}

// overlayCopyLabel draws the copy label over the visible transcript.
func (m model) overlayCopyLabel(transcript string) string {
	label := m.copyLabel()
	if label.text == "" {
		return transcript
	}
	style := mutedStyle
	if label.text == copiedText {
		style = userBarStyle
	} else if label.hovered {
		style = assistantStyle
	}
	if label.message.panel {
		style = style.Background(m.messageTint())
	}
	lines := strings.Split(transcript, "\n")
	line, start, end := lines[label.row], label.column-1, label.column+len(label.text)
	lines[label.row] = padVisible(xansi.Cut(line, 0, start), start) +
		style.Render(" "+label.text) + xansi.TruncateLeft(line, end, "")
	return strings.Join(lines, "\n")
}

// skipIdleHover drops pointer movement that leaves the copy label unchanged,
// because each message Bubble Tea handles redraws the whole screen.
func skipIdleHover(current tea.Model, msg tea.Msg) tea.Msg {
	motion, ok := msg.(tea.MouseMotionMsg)
	if !ok || motion.Button != tea.MouseNone {
		return msg
	}
	m := current.(model)
	before := m.copyLabel()
	*m.pointer = motion.Mouse()
	if m.copyLabel() == before {
		return nil
	}
	return msg
}

// copyMessage copies a message's original text rather than its wrapped rendering.
func (m *model) copyMessage(text string) tea.Cmd {
	ctx, write := m.ctx, m.writeClipboard
	return func() tea.Msg {
		return &copiedMessage{text: text, written: write(ctx, text) == nil}
	}
}

func (m *model) finishCopy(copied *copiedMessage) tea.Cmd {
	m.copied = copied
	expire := tea.Tick(2*time.Second, func(time.Time) tea.Msg { return copiedExpiredMsg{copied} })
	if copied.written {
		return expire
	}
	return tea.Batch(tea.SetClipboard(copied.text), expire)
}

// writeLocalClipboard writes the clipboard of a local Mac, where Terminal.app
// lacks OSC 52 and iTerm2 disables it by default. Otherwise it fails, leaving
// the terminal to write it.
func writeLocalClipboard(ctx context.Context, text string) error {
	if runtime.GOOS != "darwin" || os.Getenv("SSH_CONNECTION") != "" {
		return errors.New("no local clipboard")
	}
	cmd := exec.CommandContext(ctx, "pbcopy")
	// pbcopy reads its input in the locale's encoding, which may not be UTF-8.
	cmd.Env = append(cmd.Environ(), "LC_ALL=en_US.UTF-8")
	cmd.Stdin = strings.NewReader(text)
	return errors.Wrap(cmd.Run(), "pbcopy")
}
