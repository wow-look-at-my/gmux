package mux

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

func TestAFloatingPaneSitsOverTheWindow(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{Cols: 90, Rows: 30})
	tiled := m.ActivePane(s)
	require.NoError(t, m.FloatPane(s, Spawn{}))
	float := m.ActivePane(s)
	require.NotSame(t, tiled, float)

	view := m.View(s)
	require.Len(t, view.Panes, 1, "a floating pane takes no share of the tiled layout")
	require.Len(t, view.Floats, 1)
	assert.True(t, view.Floats[0].Active)
	assert.Equal(t, layout.Rect{X: 15, Y: 5, W: 60, H: 20}, view.Floats[0].Rect, "a new floating pane takes the middle two thirds")
	assert.Equal(t, 90, tiled.Info().Cols)
	assert.Equal(t, 60-2*FloatBorder, float.Info().Cols, "the frame takes a cell on each side")
	assert.Equal(t, 20-2*FloatBorder, float.Info().Rows)
	info, _ := m.Info(s)
	assert.Equal(t, 2, info.Windows[0].Panes)

	m.MoveFloat(s, float, layout.Rect{X: 80, Y: -3, W: 30, H: 10})
	assert.Equal(t, layout.Rect{X: 60, Y: 0, W: 30, H: 10}, m.View(s).Floats[0].Rect, "a place partly outside the window moves inside it")
	assert.Equal(t, 28, float.Info().Cols)
	m.ResizePane(s, layout.Left, 5)
	assert.Equal(t, layout.Rect{X: 60, Y: 0, W: 25, H: 10}, m.View(s).Floats[0].Rect, "the keys that resize a pane move a floating pane's right edge")

	m.StepPane(s, 1)
	assert.Same(t, tiled, m.ActivePane(s), "a step goes on from the floating pane to the tiled ones")
	m.StepPane(s, 1)
	assert.Same(t, float, m.ActivePane(s))
	m.FocusSide(s, layout.Left)
	assert.Same(t, tiled, m.ActivePane(s), "an arrow from a floating pane goes back to the tiled ones")

	m.SelectPane(s, float)
	require.NoError(t, m.Split(s, layout.Columns, Spawn{}))
	view = m.View(s)
	assert.Len(t, view.Panes, 2, "a split with a floating pane in focus splits the tiled pane")
	assert.Len(t, view.Floats, 1)

	m.SelectPane(s, float)
	require.NoError(t, m.ToggleFloat(s))
	view = m.View(s)
	assert.Len(t, view.Panes, 3, "a floating pane goes back among the tiled ones")
	assert.Empty(t, view.Floats)
	assert.Same(t, float, m.ActivePane(s))
	require.NoError(t, m.ToggleFloat(s))
	assert.Len(t, m.View(s).Panes, 2)

	m.ToggleZoom(s)
	zoomed := m.View(s)
	require.Len(t, zoomed.Panes, 1)
	assert.Same(t, float, zoomed.Panes[0].Pane, "a zoomed floating pane takes the whole window")
	assert.Empty(t, zoomed.Floats, "a zoomed window shows only its active pane")
	assert.Equal(t, 90, float.Info().Cols)
	m.ToggleZoom(s)
	require.Len(t, m.View(s).Floats, 1)

	m.KillPane(s)
	require.Eventually(t, func() bool { return len(m.View(s).Floats) == 0 }, wait, 5*time.Millisecond)
	assert.Len(t, m.View(s).Panes, 2)
	assert.NotNil(t, m.ActivePane(s))
}

func TestTheFrontFloatingPaneTakesTheWindowFromTheLastTiledPane(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	tiled := m.ActivePane(s)
	require.ErrorContains(t, m.ToggleFloat(s), "keeps one tiled pane")
	require.NoError(t, m.FloatPane(s, Spawn{}))
	back := m.ActivePane(s)
	require.NoError(t, m.FloatPane(s, Spawn{}))
	front := m.ActivePane(s)
	floats := m.View(s).Floats
	require.Len(t, floats, 2)
	assert.Same(t, front, floats[1].Pane, "the pane with the focus is in front")

	m.SelectPane(s, back)
	floats = m.View(s).Floats
	assert.Same(t, back, floats[1].Pane, "a pane that takes the focus comes to the front")

	m.SelectPane(s, tiled)
	m.KillPane(s)
	require.Eventually(t, func() bool {
		view := m.View(s)
		return len(view.Panes) == 1 && view.Panes[0].Pane == back
	}, wait, 5*time.Millisecond, "the front floating pane takes the window")
	view := m.View(s)
	require.Len(t, view.Floats, 1)
	assert.Same(t, front, view.Floats[0].Pane)
	assert.Equal(t, 80, back.Info().Cols)
}
