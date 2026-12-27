package tui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// receive passes msg through the filter as Bubble Tea does, reporting whether
// it reached Update and so redrew the screen.
func (m *model) receive(msg tea.Msg) (tea.Cmd, bool) {
	if msg = filterMessage(*m, msg); msg == nil {
		return nil, false
	}
	return m.step(msg), true
}

func newWheelTestModel(t *testing.T) model {
	t.Helper()
	m := newSizedTestModel(t, Config{}, 80, 24)
	m.entries = []chatEntry{{
		kind:   entryAssistant,
		blocks: []assistantBlock{{kind: blockText, text: numberedLines(200)}},
	}}
	m.refreshViewport(true)
	return m
}

func TestWheelEventsShareRedraws(t *testing.T) {
	m := newWheelTestModel(t)
	up := tea.MouseWheelMsg{X: 5, Y: 5, Button: tea.MouseWheelUp}
	down := tea.MouseWheelMsg{X: 5, Y: 5, Button: tea.MouseWheelDown}
	bottom, step := m.viewport.YOffset(), m.viewport.MouseWheelDelta

	cmd, redrawn := m.receive(up)
	assert.True(t, redrawn, "the first event scrolls at once")
	assert.Equal(t, bottom-step, m.viewport.YOffset())
	require.NotNil(t, cmd)
	assert.Equal(t, wheelBatchMsg{}, cmd())

	for _, wheel := range []tea.Msg{up, up, up, down} {
		_, redrawn = m.receive(wheel)
		assert.False(t, redrawn)
	}
	assert.Equal(t, bottom-step, m.viewport.YOffset())

	cmd, _ = m.receive(wheelBatchMsg{})
	assert.Equal(t, bottom-3*step, m.viewport.YOffset())
	assert.False(t, m.autoFollow)
	require.NotNil(t, cmd, "scrolling may continue")
	assert.Equal(t, wheelBatchMsg{}, cmd())

	cmd, _ = m.receive(wheelBatchMsg{})
	assert.Nil(t, cmd, "scrolling has stopped")
	_, redrawn = m.receive(up)
	assert.True(t, redrawn)
	assert.Equal(t, bottom-4*step, m.viewport.YOffset())
}

func TestHeldWheelEventsPrecedeLaterMessages(t *testing.T) {
	m := newWheelTestModel(t)
	bottom, step := m.viewport.YOffset(), m.viewport.MouseWheelDelta
	up := tea.MouseWheelMsg{X: 5, Y: 5, Button: tea.MouseWheelUp}
	m.receive(up)
	m.receive(up)

	m.receive(textKeyPress("x"))
	assert.Equal(t, bottom-2*step, m.viewport.YOffset())
	assert.Equal(t, "x", m.textarea.Value())
	assert.Equal(t, -1, m.pointer.Y, "typing still hides the copy label")

	cmd, _ := m.receive(wheelBatchMsg{})
	assert.Nil(t, cmd)
	assert.Equal(t, bottom-2*step, m.viewport.YOffset(), "events are handled once")
}

func TestHeldWheelEventsKeepTheLatestPointer(t *testing.T) {
	m := newWheelTestModel(t)
	m.receive(tea.MouseWheelMsg{X: 5, Y: 5, Button: tea.MouseWheelUp})
	m.receive(tea.MouseWheelMsg{X: 5, Y: 6, Button: tea.MouseWheelUp})
	assert.Equal(t, 6, m.pointer.Y)

	_, redrawn := m.receive(tea.MouseMotionMsg{X: 9, Y: 7, Button: tea.MouseNone})
	assert.False(t, redrawn)
	m.receive(wheelBatchMsg{})
	assert.Equal(t, 9, m.pointer.X)
	assert.Equal(t, 7, m.pointer.Y)
}

func TestExtensionSurfaceReceivesEveryHeldWheelEvent(t *testing.T) {
	m := newWheelTestModel(t)
	source := &fakeExtensionUISource{owner: extensions.UIExtensionOwner{ExtensionID: "game", Generation: 1}}
	_, err := m.extensionUI.OpenSurface(context.Background(), source, extensions.UISurfaceOpenRequest{ID: "board", Frame: extensionTestFrame(1, "board")})
	require.NoError(t, err)
	applyPendingExtensionUI(t, &m)
	surface := m.extensionSurfaces[m.extensionSurfaceOrder[0]]
	before, sequence := m.viewport.YOffset(), surface.eventSequence

	wheel := tea.MouseWheelMsg{X: tuiLeftMargin + surface.layout.x, Y: surface.layout.y, Button: tea.MouseWheelUp}
	for range 4 {
		m.receive(wheel)
	}
	m.receive(wheelBatchMsg{})
	assert.Equal(t, sequence+4, m.extensionSurfaces[surface.key].eventSequence)
	assert.Equal(t, before, m.viewport.YOffset())
}
