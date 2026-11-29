// close_test.go covers the question a close asks while something runs.

package ui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml/input"
)

func TestAClosePaneOrWindowAsksWhileSomethingRuns(t *testing.T) {
	r := newRig(t, 100, 14)
	r.withQuietWindows("logs", "edit")
	require.Equal(t, "[sh] logs edit", r.windows())

	// The middle button on a tab closes its window. The window runs a program, so a menu asks first.
	x, y := r.at(tabPrefix + "1")
	r.click(input.ButtonMiddle, x, y)
	require.Equal(t, "menu", r.client.overlay())
	screen := strings.Join(r.lines(), "\n")
	assert.Contains(t, screen, "sleep still runs")
	assert.Contains(t, screen, "Close, and end sleep")
	assert.Equal(t, "[sh] logs edit", r.windows(), "nothing closed yet")

	// Leaving the menu keeps the window.
	r.keys("escape")
	assert.Equal(t, "", r.client.overlay())
	assert.Equal(t, "[sh] logs edit", r.windows())

	// The key that closes the window on screen asks the same way, and the first item is the second click.
	r.mux.SelectWindow(r.session, 1)
	r.keys("ctrl+b", "&")
	require.Equal(t, "menu", r.client.overlay())
	r.clickItem(0)
	r.eventually(func() bool { return len(strings.Fields(r.windows())) == 2 }, "the window never closed")
	assert.NotContains(t, r.windows(), "logs")

	// So does the key that closes the pane in focus.
	r.mux.SelectWindow(r.session, 1)
	r.frame()
	require.Equal(t, "sh [edit]", r.windows())
	r.keys("ctrl+b", "x")
	require.Equal(t, "menu", r.client.overlay())
	r.clickItem(0)
	r.eventually(func() bool { return r.windows() == "[sh]" }, "the pane never closed")

	// A shell at its prompt has nothing to lose, and closes with no question.
	require.NoError(t, r.mux.NewWindow(r.session, mux.Spawn{}))
	r.frame()
	require.Len(t, strings.Fields(r.windows()), 2)
	r.eventually(func() bool { return len(r.mux.Running(r.session, 1)) == 0 }, "the new shell never came to rest")
	r.keys("ctrl+b", "x")
	assert.Equal(t, "", r.client.overlay(), "no menu asked")
	r.eventually(func() bool { return r.windows() == "[sh]" }, "the idle pane never closed")
}
