package ui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml/input"
)

// whole requires every item of the menu that opened last on screen: a menu cuts what its screen has no rows for.
func (r *rig) whole(name string) {
	r.t.Helper()
	target := r.menuAt(r.client.menu.Depth() - 1)
	labels := r.menuLabels()
	assert.Equal(r.t, len(labels)+2, target.Rect.H, "the %s shows each of %q in a row of its own", name, labels)
	assert.GreaterOrEqual(r.t, target.Rect.Y, 0, "the %s starts on screen", name)
	assert.LessOrEqual(r.t, target.Rect.Y+target.Rect.H, r.height, "the %s ends on screen; it holds %q", name, labels)
}

// The main menu has a line that keeps the out-of-memory killer off the server, while the server needs it. The line
// runs the command of the server in a new window, where sudo can ask.
func TestTheMainMenuKeepsTheMemoryKillerOffTheServer(t *testing.T) {
	r := newRig(t, 100, 24)
	r.clickOn(idMainMenu)
	assert.NotContains(t, r.menuLabels(), shieldLabel, "a server that needs nothing from root has no line")
	r.keys("escape")

	needed := true
	r.client.shield = func() []string {
		if !needed {
			return nil
		}
		return []string{"/bin/sh", "-c", "echo shield-ran; exec cat"}
	}
	info, _ := r.mux.Info(r.session)
	before := len(info.Windows)
	r.clickOn(idMainMenu)
	r.pick(shieldLabel)
	info, _ = r.mux.Info(r.session)
	require.Len(t, info.Windows, before+1, "the command runs in a window of its own")
	r.eventually(func() bool { return strings.Contains(strings.Join(r.window(), "\n"), "shield-ran") },
		"the window never showed the command")

	needed = false
	r.clickOn(idMainMenu)
	assert.NotContains(t, r.menuLabels(), shieldLabel, "the line goes once the killer passes the server over")
}

func TestTheMenusFitAShortTerminalAtTheirLongest(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 80, 24, mux.Config{Hosts: fake}, fake)
	r.client.stopServer = func(bool) {}
	r.client.shield = func() []string { return []string{"true"} }

	// Every item that comes and goes is there: a second pane, a pane shown twice, panes typed into, a copied text.
	require.NoError(t, r.mux.Split(r.session, layout.Columns, mux.Spawn{}))
	pane := r.mux.ActivePane(r.session)
	require.NoError(t, r.mux.SharePane(pane, r.session, -1))
	require.NoError(t, r.mux.Split(r.session, layout.Columns, mux.Spawn{}))
	r.mux.FocusPane(r.session, pane)
	r.mux.SetTyping(pane, true)
	r.client.clip = "copied"
	rang := r.ringer("build")
	r.eventually(func() bool { info, _ := r.mux.Info(rang); return sessionNeed(info) == needAlert }, "the session never rang")

	r.clickOn(idMainMenu)
	assert.Equal(t, []string{
		"Window", "Pane", "Tab", "Session", "Stopped panes", "Hosts", "Keyboard shortcuts", shieldLabel, "Stop gmux",
	}, r.menuLabels())
	r.whole("main menu")
	for _, line := range []string{"Window", "Tab", "Session", "Stopped panes", "Hosts", "Stop gmux"} {
		r.pick(line)
		r.whole("submenu of " + line)
	}
	r.pick("Pane")
	labels := r.menuLabels()
	for _, item := range []string{
		"Split down on host", "Float a new pane on host", "Float this pane", "Move to", "Also show in", "Remove from here",
		"Stop typing into all", "Paste",
	} {
		assert.Contains(t, labels, item, "the pane menu is at its longest")
	}
	r.whole("pane menu")
	for _, line := range []string{"Split right on host", "Move to", "Also show in"} {
		r.pick(line)
		r.whole("submenu of " + line)
	}
	r.keys("esc")

	// The menu of a pane and the menu of the sessions open by themselves too.
	r.click(input.ButtonRight, 10, r.client.top())
	assert.Contains(t, r.menuLabels(), "Close pane", "the right button in a pane opens the lines of the pane")
	r.whole("pane menu")
	r.keys("esc")
	r.keys(prefixKey, "s")
	r.whole("session menu")
}
