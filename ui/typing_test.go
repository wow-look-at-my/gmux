package ui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// startReader runs a program in a pane that prints back each line it is sent, and waits until it reads.
func (r *rig) startReader(pane *mux.Pane, name string) {
	r.t.Helper()
	pane.Input([]byte(`stty -echo; echo ` + name + `-is-"up"; cat -v` + "\n"))
	r.eventually(func() bool { return strings.Contains(pane.Capture(), name+"-is-up") }, name+" never read")
}

func TestTheKeysGoToEveryPaneOfTheSet(t *testing.T) {
	r := newRig(t, 100, 20)
	first := r.mux.ActivePane(r.session)
	r.startReader(first, "first")
	r.keys("ctrl+b", "b")
	r.keys("ctrl+b", "%")
	second := r.mux.ActivePane(r.session)
	r.startReader(second, "second")
	r.keys("ctrl+b", "b")

	windows, _ := r.bars()
	assert.Contains(t, windows, "⇉2", "the window row counts the panes that take the keys")
	assert.True(t, strings.HasPrefix(r.window()[0], typingMark), "a pane of the set carries the mark")

	r.keys("q", "z", "enter")
	r.eventually(func() bool {
		return strings.Contains(first.Capture(), "qz") && strings.Contains(second.Capture(), "qz")
	}, "the keys never reached both panes")

	r.clickOn(idTyping)
	windows, _ = r.bars()
	assert.NotContains(t, windows, "⇉")
	r.keys("w", "k", "enter")
	r.eventually(func() bool { return strings.Contains(second.Capture(), "wk") }, "the pane in focus never got its keys")
	assert.NotContains(t, first.Capture(), "wk", "out of the set, a pane takes only its own keys")
}
