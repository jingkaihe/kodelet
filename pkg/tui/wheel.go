package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// wheelBatch holds the wheel events that follow a scroll until the next redraw.
// A trackpad sends them faster than the screen can be redrawn, and later input
// would wait behind them.
type wheelBatch struct {
	pending bool // A wheelBatchMsg is on its way.
	held    []tea.MouseWheelMsg
}

type wheelBatchMsg struct{}

// filterMessage withholds messages that need no redraw of their own, because
// each message Bubble Tea handles redraws the whole screen.
func filterMessage(current tea.Model, msg tea.Msg) tea.Msg {
	wheel, ok := msg.(tea.MouseWheelMsg)
	if !ok {
		return skipIdleHover(current, msg)
	}
	m := current.(model)
	if !m.wheel.pending {
		return msg
	}
	m.wheel.held = append(m.wheel.held, wheel)
	*m.pointer = wheel.Mouse()
	return nil
}

// Update handles msg after any held wheel events, which arrived before it.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	held := m.wheel.held
	m.wheel.held = nil
	var heldCmds []tea.Cmd
	pointer := *m.pointer // It may have moved since the held events.
	for _, wheel := range held {
		next, cmd := m.update(wheel)
		m = next.(model)
		heldCmds = append(heldCmds, cmd)
	}
	*m.pointer = pointer

	var next tea.Model = m
	var cmd, batchCmd tea.Cmd
	switch msg.(type) {
	case wheelBatchMsg:
		m.wheel.pending = false
		if len(held) > 0 {
			batchCmd = m.wheel.open()
		}
	case tea.MouseWheelMsg:
		batchCmd = m.wheel.open()
		next, cmd = m.update(msg)
	default:
		next, cmd = m.update(msg)
	}
	// Extension surfaces expect their input in order.
	return next, tea.Batch(tea.Sequence(heldCmds...), cmd, batchCmd)
}

// open holds further wheel events until the returned command's message.
func (b *wheelBatch) open() tea.Cmd {
	if b.pending {
		return nil
	}
	b.pending = true
	return tea.Tick(wheelBatchDelay, func(time.Time) tea.Msg { return wheelBatchMsg{} })
}
