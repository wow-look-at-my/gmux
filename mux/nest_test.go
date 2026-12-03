package mux

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

func TestAWindowNestsAsATabOfAPane(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	target := m.ActivePane(s)
	require.NoError(t, m.NewWindow(s, Spawn{}))
	moved := m.ActivePane(s)
	m.SelectWindow(s, 0)

	require.NoError(t, m.NestWindow(s, 1, target, PlaceTab, -1))
	assert.Equal(t, []int{2}, windowPanes(m, s), "the window of the moved pane ended")
	places, _ := tabsOf(m, s)
	require.Len(t, places, 1, "a tab adds no place")
	assert.Equal(t, []*Pane{target, moved}, places[0])
	assert.Equal(t, 1, m.View(s).Panes[0].TabRows, "the place of two tabs keeps a row for them")
	assert.Equal(t, 23, moved.Info().Rows)
}

func TestAWindowNestsBesideAPane(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	target := m.ActivePane(s)
	require.NoError(t, m.NewWindow(s, Spawn{}))
	moved := m.ActivePane(s)
	m.SelectWindow(s, 0)

	require.NoError(t, m.NestWindow(s, 1, target, PlaceRight, 0))
	assert.Equal(t, []int{2}, windowPanes(m, s))
	places, _ := tabsOf(m, s)
	require.Len(t, places, 2, "a split adds a place")
	assert.Equal(t, [][]*Pane{{target}, {moved}}, places)
	view := m.View(s)
	assert.Less(t, view.Panes[0].Rect.X, view.Panes[1].Rect.X, "the moved pane is on the right")
	assert.Equal(t, 0, view.Panes[1].TabRows, "a pane alone in its place has no row of tabs")
	assert.Equal(t, 24, moved.Info().Rows)
}

func TestNestWindowRefusesTheWindowOnScreenAndAWindowOfSeveralPanes(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	target := m.ActivePane(s)
	require.ErrorContains(t, m.NestWindow(s, 0, target, PlaceTab, -1), "on screen")

	require.NoError(t, m.NewWindow(s, Spawn{}))
	require.NoError(t, m.Split(s, layout.Columns, Spawn{}))
	m.SelectWindow(s, 0)
	require.ErrorContains(t, m.NestWindow(s, 1, target, PlaceTab, -1), "several panes")
	require.ErrorContains(t, m.NestWindow(s, 5, target, PlaceTab, -1), "no such window")
	assert.Equal(t, []int{1, 2}, windowPanes(m, s), "a refused move changes nothing")
}

func TestAWindowOfOnePaneMovesToAnotherSession(t *testing.T) {
	m := newTabbedMux(t)
	a := newSession(t, m, SessionOptions{Name: "a", Cols: 80, Rows: 24})
	b := newSession(t, m, SessionOptions{Name: "b", Cols: 80, Rows: 24})
	require.NoError(t, m.NewWindow(a, Spawn{}))
	moved := m.ActivePane(a)

	require.NoError(t, m.SendWindow(a, 1, b))
	assert.Equal(t, []int{1}, windowPanes(m, a))
	assert.Equal(t, []int{1, 1}, windowPanes(m, b), "the window is the last of the other session")
	assert.Same(t, moved, m.ActivePane(b))

	require.NoError(t, m.SendWindow(b, 0, b), "a move to its own session does nothing")
	assert.Equal(t, []int{1, 1}, windowPanes(m, b))

	require.NoError(t, m.Split(b, layout.Columns, Spawn{}))
	require.ErrorContains(t, m.SendWindow(b, 1, a), "several panes")
	assert.Equal(t, []int{1}, windowPanes(m, a))
}
