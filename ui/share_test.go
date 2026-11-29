package ui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/tml/input"
)

func TestThePaneInFocusShowsInMoreWindowsWithAMark(t *testing.T) {
	r := newRig(t, 80, 20)
	pane := r.mux.ActivePane(r.session)
	r.keys("ctrl+b", "L")
	r.clickItem(indexOf(r.menuLabels(), "A new window"))
	assert.Equal(t, "sh [sh]", r.windows())
	assert.Same(t, pane, r.mux.ActivePane(r.session), "the new window shows the same pane")
	assert.True(t, strings.HasPrefix(r.window()[0], sharedMark), "a pane that more windows show carries the mark")
	r.typeLine("echo both-$((5+5))")
	r.shows("both-10")
	r.mux.SelectWindow(r.session, 0)
	r.shows("both-10")

	r.click(input.ButtonRight, 10, 5)
	labels := r.menuLabels()
	require.Contains(t, labels, "Remove from here")
	r.clickItem(indexOf(labels, "Remove from here"))
	assert.Equal(t, "[sh]", r.windows(), "the window that only showed the pane went, and the other keeps it")
	assert.Same(t, pane, r.mux.ActivePane(r.session))
	assert.False(t, strings.HasPrefix(r.window()[0], sharedMark))
}
