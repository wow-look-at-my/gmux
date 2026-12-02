package mux

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

// windowPanes counts the panes of each window of a session, tiled and floating.
func windowPanes(m *Mux, s *Session) []int {
	info, _ := m.Info(s)
	var counts []int
	for _, w := range info.Windows {
		counts = append(counts, w.Panes)
	}
	return counts
}

func TestAPaneMovesToAnotherWindowAndKeepsItsProgram(t *testing.T) {
	m := newPlainMux(t)
	s := newSession(t, m, SessionOptions{Cols: 90, Rows: 30})
	require.NoError(t, m.Split(s, layout.Columns, Spawn{}))
	moved := m.ActivePane(s)
	typeLine(m, s, "echo before-$((1+1))")
	shows(t, m, s, "before-2")

	require.NoError(t, m.MovePane(moved, s, -1))
	assert.Equal(t, []int{1, 1}, windowPanes(m, s), "the pane took a new window of its own")
	assert.Same(t, moved, m.ActivePane(s), "the new window is on screen, with the pane in focus")
	assert.Equal(t, 90, moved.Info().Cols)
	typeLine(m, s, "echo after-$((2+1))")
	shows(t, m, s, "after-3")
	shows(t, m, s, "before-2")

	require.ErrorContains(t, m.MovePane(moved, s, -1), "alone in its window")
	require.ErrorContains(t, m.MovePane(moved, s, 1), "in that window already")
	require.ErrorContains(t, m.MovePane(moved, s, 5), "no such window")

	require.NoError(t, m.MovePane(moved, s, 0))
	assert.Equal(t, []int{2}, windowPanes(m, s), "the pane went back beside the other, and its empty window went")
	assert.Same(t, moved, m.ActivePane(s))
	assert.Len(t, m.View(s).Panes, 2)
}

func TestAPaneMovesToAnotherSessionAndTheEmptySessionEnds(t *testing.T) {
	m := newMux(t)
	a := newSession(t, m, SessionOptions{Name: "a"})
	b := newSession(t, m, SessionOptions{Name: "b"})
	require.NoError(t, m.FloatPane(a, Spawn{}))
	float := m.ActivePane(a)

	require.NoError(t, m.MovePane(float, b, 0))
	assert.Equal(t, []int{1}, windowPanes(m, a))
	assert.Equal(t, []int{2}, windowPanes(m, b), "a floating pane joins the tiled panes of the window it moves to")
	assert.Empty(t, m.View(a).Floats)
	assert.Same(t, float, m.ActivePane(b))

	ended := make(chan *Session, 4)
	stop := m.Watch(func(e Event) {
		if e.Kind == Ended {
			ended <- e.Session
		}
	})
	defer stop()
	require.NoError(t, m.MovePane(m.ActivePane(a), b, -1))
	select {
	case s := <-ended:
		assert.Same(t, a, s, "a session whose last pane left ends")
	case <-time.After(wait):
		t.Fatal("the empty session never ended")
	}
	assert.Equal(t, []int{2, 1}, windowPanes(m, b))
	_, err := m.Find("a")
	assert.Error(t, err)

	kept := newSession(t, m, SessionOptions{Name: "kept", Kept: true})
	require.ErrorContains(t, m.MovePane(m.ActivePane(kept), b, -1), "keeps that session's program")
	require.ErrorContains(t, m.MovePane(m.ActivePane(b), kept, 0), "keeps that session's program")
}
