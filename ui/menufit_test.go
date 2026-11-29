package ui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// whole requires every item of the open menu on screen: a menu cuts what its screen has no rows for.
func (r *rig) whole(name string) {
	r.t.Helper()
	r.frame()
	target, ok := r.client.View().UI().Target(menuID)
	require.True(r.t, ok, "the %s is not on screen", name)
	labels := r.menuLabels()
	assert.Equal(r.t, len(labels)+2, target.Rect.H, "the %s shows each of %q in a row of its own", name, labels)
	assert.GreaterOrEqual(r.t, target.Rect.Y, 0, "the %s starts on screen", name)
	assert.LessOrEqual(r.t, target.Rect.Y+target.Rect.H, r.height, "the %s ends on screen; it holds %q", name, labels)
}

func TestTheMenusFitAShortTerminalAtTheirLongest(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 80, 24, mux.Config{Hosts: fake}, fake)
	r.client.stopServer = func(bool) {}

	// Every item that comes and goes is there: a second pane, a pane shown twice, panes typed into, a copied text.
	require.NoError(t, r.mux.Split(r.session, layout.Columns, mux.Spawn{}))
	pane := r.mux.ActivePane(r.session)
	require.NoError(t, r.mux.SharePane(pane, r.session, -1))
	require.NoError(t, r.mux.Split(r.session, layout.Columns, mux.Spawn{}))
	r.mux.FocusPane(r.session, pane)
	r.mux.SetTyping(pane, true)
	r.client.clip = "copied"

	r.clickOn(idMainMenu)
	r.whole("main menu")
	r.pick("Pane…")
	labels := r.menuLabels()
	for _, item := range []string{"Float this pane", "Remove from here", "Stop typing into all", "Paste"} {
		assert.Contains(t, labels, item, "the pane menu is at its longest")
	}
	r.whole("pane menu")
	r.keys("esc")

	r.clickOn(idMainMenu)
	r.pick("On a host…")
	r.whole("menu of what starts on a host")
	r.keys("esc")

	r.keys(prefixKey, "s")
	r.whole("session menu")
}
