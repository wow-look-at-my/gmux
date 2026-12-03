package mux

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-containers/set"
)

func TestAHandoffCarriesTheProgramsToTheNextMultiplexer(t *testing.T) {
	// The first multiplexer is never closed: a close ends its programs, and the next one has them by then.
	first := New(Config{Shell: "/bin/sh", Scrollback: 500, Socket: "/tmp/test.sock", TabRows: 1})
	s := newSession(t, first, SessionOptions{Name: "work", Cols: 80, Rows: 24})
	typeLine(first, s, "kept=across; echo before-$kept")
	shows(t, first, s, "before-across")
	require.NoError(t, first.NewTab(s, nil, Spawn{}))
	typeLine(first, s, "echo second-tab")
	shows(t, first, s, "second-tab")
	require.NoError(t, first.NewWindow(s, Spawn{}))
	typeLine(first, s, "echo second-window")
	shows(t, first, s, "second-window")
	first.SelectWindow(s, 0)
	shown := first.ActivePane(s).Info().ID

	h := first.Handoff()
	h.Freeze()
	h.Late()
	// The state crosses to the next server as a file.
	data, err := json.Marshal(h.State)
	require.NoError(t, err)
	var state State
	require.NoError(t, json.Unmarshal(data, &state))

	next := New(Config{Shell: "/bin/sh", Scrollback: 500, Socket: "/tmp/test.sock", TabRows: 1})
	t.Cleanup(next.Close)
	n, err := next.Restore(state, os.Environ())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	back, err := next.Find("work")
	require.NoError(t, err)
	info, _ := next.Info(back)
	require.Len(t, info.Windows, 2)
	assert.True(t, info.Windows[0].Active)
	assert.Equal(t, shown, next.ActivePane(back).Info().ID, "a pane keeps the id its program knows it by")
	require.Len(t, next.View(back).Panes[0].Tabs, 2)

	// The screen is as it was, and the same shell answers.
	assert.Contains(t, screenText(next, back), "second-tab")
	typeLine(next, back, "echo still-$((40+2))")
	shows(t, next, back, "still-42")
	next.StepTab(back, 1)
	assert.Contains(t, screenText(next, back), "before-across")
	typeLine(next, back, "echo first-$kept")
	shows(t, next, back, "first-across")
	next.SelectWindow(back, 1)
	assert.Contains(t, screenText(next, back), "second-window")

	// A new pane gets an id no carried pane has.
	require.NoError(t, next.Split(back, 0, Spawn{}))
	ids := set.New[int]()
	for _, p := range next.Panes(back) {
		assert.False(t, ids.Contains(p.Info().ID), "two panes have the id %d", p.Info().ID)
		ids.Add(p.Info().ID)
	}
}

func TestAHandoffThatDoesNotHappenLeavesTheProgramsRunning(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	typeLine(m, s, "echo before")
	shows(t, m, s, "before")
	h := m.Handoff()
	h.Freeze()
	typeLine(m, s, "echo while-frozen")
	h.Thaw()
	shows(t, m, s, "while-frozen")
	typeLine(m, s, "echo after-thaw")
	shows(t, m, s, "after-thaw")
}
