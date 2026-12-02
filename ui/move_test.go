package ui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml/input"
)

func TestThePaneInFocusMovesFromTheKeysTheMenuAndThePointer(t *testing.T) {
	r := newRig(t, 80, 20)
	r.keys("ctrl+b", "%")
	assert.Equal(t, "[sh]", r.windows())
	r.keys("ctrl+b", "!")
	assert.Equal(t, "sh [sh]", r.windows(), "the pane took a new window")
	assert.Len(t, r.mux.View(r.session).Panes, 1)

	r.keys("ctrl+b", "m")
	labels := r.menuLabels()
	require.Contains(t, labels, "1:sh")
	assert.NotContains(t, labels, "2:sh", "the pane's own window is no place to move it to")
	r.clickItem(indexOf(labels, "1:sh"))
	assert.Equal(t, "[sh]", r.windows(), "the pane went back, and its empty window went")
	assert.Len(t, r.mux.View(r.session).Panes, 2)

	// A floating pane let go on a tab moves to that tab's window.
	require.NoError(t, r.mux.NewWindow(r.session, mux.Spawn{}))
	r.keys("ctrl+b", "f")
	rect := r.float()
	x, y := r.at("tab-0")
	r.mouse(input.Press, input.ButtonLeft, rect.X+3, rect.Y+topRows)
	r.mouse(input.Motion, input.ButtonLeft, x, y)
	r.mouse(input.Release, input.ButtonLeft, x, y)
	assert.Empty(t, r.mux.View(r.session).Floats)
	info, _ := r.mux.Info(r.session)
	require.Len(t, info.Windows, 2)
	assert.Equal(t, 3, info.Windows[0].Panes)
	assert.Equal(t, 1, info.Windows[1].Panes)
}
