package mux

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

func TestPanesListsEveryPaneWithItsWindowAndItsProgram(t *testing.T) {
	m := newMux(t)
	a := newSession(t, m, SessionOptions{Name: "a"})
	require.NoError(t, m.Split(a, layout.Columns, Spawn{}))
	require.NoError(t, m.NewWindow(a, Spawn{}))
	newSession(t, m, SessionOptions{Name: "b"})

	lines := m.PaneList()
	require.Len(t, lines, 4)
	var at []string
	active := 0
	for _, line := range lines {
		at = append(at, line.Session+":"+string(rune('0'+line.Window)))
		assert.Positive(t, line.Pid, "a local pane says its process")
		assert.Positive(t, line.Cols)
		if line.Active {
			active++
		}
	}
	assert.Equal(t, []string{"a:0", "a:0", "a:1", "b:0"}, at)
	assert.Equal(t, 2, active, "each session has one active pane")
	assert.True(t, lines[2].Active, "the new window of a is its active one")
}

func TestATargetNamesASessionAWindowOrAPane(t *testing.T) {
	m := newMux(t)
	a := newSession(t, m, SessionOptions{Name: "a"})
	first := m.ActivePane(a)
	require.NoError(t, m.Split(a, layout.Columns, Spawn{}))
	second := m.ActivePane(a)
	require.NoError(t, m.NewWindow(a, Spawn{}))
	third := m.ActivePane(a)
	colon := newSession(t, m, SessionOptions{Name: "x:1"})

	find := func(target string) *Pane {
		p, _, err := m.FindPane(target)
		require.NoError(t, err, target)
		return p
	}
	assert.Same(t, third, find("a"), "a session is its active pane")
	assert.Same(t, second, find("a:0"), "a window is the pane in focus there")
	assert.Same(t, third, find("a:1"))
	assert.Same(t, first, find("%"+strconv.Itoa(first.ID)), "a pane out of focus has its id")
	assert.Same(t, m.ActivePane(colon), find("x:1"), "a whole name wins over a window")

	_, _, err := m.FindPane("a:7")
	assert.EqualError(t, err, `session "a" has no window 7`)
	_, _, err = m.FindPane("%999")
	assert.EqualError(t, err, "no pane %999")
	_, _, err = m.FindPane("ghost")
	assert.EqualError(t, err, `no session named "ghost"`)
}


func TestCaptureHistoryAddsTheTextAboveTheScreen(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{Cols: 40, Rows: 5})
	typeLine(m, s, "for i in 1 2 3 4 5 6 7 8 9; do echo line-$i; done; echo done-$((6*7))")
	shows(t, m, s, "done-42")
	p := m.ActivePane(s)

	assert.NotContains(t, p.Capture(), "line-1\n", "the first lines left the screen")
	assert.Equal(t, p.Capture(), p.CaptureHistory(0))
	all := p.CaptureHistory(-1)
	assert.Contains(t, all, "line-1\n")
	assert.True(t, strings.HasSuffix(all, p.Capture()), "the screen comes after its history")
	one := p.CaptureHistory(1)
	assert.Equal(t, strings.Count(p.Capture(), "\n")+1, strings.Count(one, "\n"), "one line of history is one more line")
	assert.Equal(t, all, p.CaptureHistory(100000), "a count past the history is all of it")
}

func TestPanesCountsTheBellsOfAProgram(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	assert.Zero(t, m.PaneList()[0].Bells)
	typeLine(m, s, `printf '\a\a'; echo rang`)
	shows(t, m, s, "rang")
	require.Eventually(t, func() bool { return m.PaneList()[0].Bells == 2 }, wait, 5*time.Millisecond)
	assert.True(t, m.PaneList()[0].Bell, "nobody looked at the pane")
}
