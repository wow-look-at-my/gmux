package ui

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// farID is the id of the tab of a window of another session.
func farID(r *rig, s *mux.Session, window int) string {
	info, _ := r.mux.Info(s)
	return farTabPrefix + strconv.Itoa(info.ID) + "-" + strconv.Itoa(window)
}

func TestTheWindowRowShowsTheWindowsOfEverySession(t *testing.T) {
	r := newRig(t, 100, 12)
	other, err := r.mux.NewSession(mux.SessionOptions{Name: "other"})
	require.NoError(t, err)
	require.NoError(t, r.mux.NewWindow(other, mux.Spawn{}))
	windows, _ := r.bars()
	for _, number := range []string{"1:", "2:", "3:"} {
		assert.Contains(t, windows, number, "each window of each session has a tab, numbered along the row")
	}

	// A click on a tab of another session shows that session and that window.
	r.clickOn(farID(r, other, 0))
	assert.Same(t, other, r.client.Session())
	info, _ := r.mux.Info(other)
	assert.True(t, info.Windows[0].Active)
	x, _ := r.at("tab-0")
	assert.Positive(t, x, "the window on screen has the tab of the session on screen")

	// The keys go along the whole row, and round its ends.
	r.keys(prefixKey, "N")
	assert.Same(t, other, r.client.Session())
	info, _ = r.mux.Info(other)
	assert.True(t, info.Windows[1].Active)
	r.keys(prefixKey, "N")
	assert.Same(t, r.session, r.client.Session(), "the row goes round to its first window")
	r.keys(prefixKey, "P")
	assert.Same(t, other, r.client.Session())

	// The close cell of a tab of another session closes that window.
	r.keys(prefixKey, "P", prefixKey, "P")
	require.Same(t, r.session, r.client.Session())
	r.clickOn(farClosePrefix + farID(r, other, 1)[len(farTabPrefix):])
	r.eventually(func() bool { info, _ := r.mux.Info(other); return len(info.Windows) == 1 }, "the window never closed")
	assert.Same(t, other, r.client.Session(), "the window came on screen before it closed")

	// The list of windows has them all.
	r.keys(prefixKey, "w")
	assert.Len(t, r.menuLabels(), 2)
}

func TestConnectingToAHostFromTheMenuShowsAllItsSessions(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	r.clickOn(idMainMenu)
	r.pick("Hosts")
	r.pick("Connect to a host…")
	require.Equal(t, "prompt", r.client.overlay())
	r.typed("web")
	r.keys("enter")
	r.eventually(func() bool { return len(fake.mirrors()) == 2 }, "the host's sessions were never shown")
	assert.Equal(t, []string{"web/work", "web/logs"}, fake.mirrors())

	// The answer shows the first session, and the row has the windows of both.
	work, err := r.mux.Find("work")
	require.NoError(t, err)
	logs, err := r.mux.Find("logs")
	require.NoError(t, err)
	r.send(mirroredMsg{host: "web", made: []*mux.Session{work, logs}})
	assert.Same(t, work, r.client.Session())
	x, _ := r.at(farID(r, logs, 0))
	assert.Positive(t, x)
	x, _ = r.at(farID(r, r.session, 0))
	assert.Positive(t, x, "the windows that were here stay on the row")

	// The line of a host does the same, and so does the menu of the sessions.
	var lines []string
	for _, line := range r.client.hostItems("web") {
		lines = append(lines, line.Label)
	}
	assert.Contains(t, lines, "Show everything on web")
	r.keys(prefixKey, "s")
	assert.Contains(t, r.menuLabels(), "Connect to a host…")
}
