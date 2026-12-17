package ui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// ringer starts a session whose program rings the bell once, after a moment, and then waits.
func (r *rig) ringer(name string) *mux.Session {
	r.t.Helper()
	s, err := r.mux.NewSession(mux.SessionOptions{
		Name: name, Spawn: mux.Spawn{Command: []string{"/bin/sh", "-c", "sleep 0.2; printf 'done\\a'; sleep 600"}},
	})
	require.NoError(r.t, err)
	r.frame()
	return s
}

// A bell in a session that is not on screen goes up to its cell on the group row. And to the cell that counts what
// rang. The key goes to it, and the marks go when it is on screen.
func TestABellInAnotherSessionShowsOnTheGroupRow(t *testing.T) {
	r := newRig(t, 100, 12)
	other := r.ringer("build")
	r.eventually(func() bool { return r.lookOf(groupID(other)) == "tab.alert" },
		"the cell of the session that rang never took the alert look")
	r.frame()
	assert.True(t, r.onScreen(idAlerts), "the cell that counts what rang is on the group row")
	assert.Contains(t, r.groupRow(), "! 1")
	labels := []string{}
	for _, item := range r.client.mainItems() {
		labels = append(labels, item.Label)
	}
	assert.Contains(t, labels, "Stopped panes", "the main menu lists what rang")

	r.keys(prefixKey, "a")
	assert.Same(t, other, r.client.Session(), "the key shows the session that rang")
	r.frame()
	info, _ := r.mux.Info(other)
	assert.Equal(t, needNone, sessionNeed(info), "the session on screen lost its marks")
	assert.False(t, r.onScreen(idAlerts), "nothing else rang, so the cell that counts is gone")
	assert.NotEqual(t, "tab.alert", r.lookOf(groupID(r.session)))
}

// A cell that asks for the user flashes: its text is in the alert colour on one second, and its surface on the next.
func TestACellThatRangFlashes(t *testing.T) {
	r := newRig(t, 100, 12)
	other := r.ringer("build")
	r.eventually(func() bool { return r.lookOf(groupID(other)) == "tab.alert" },
		"the cell of the session that rang never took the alert look")
	alert := r.client.View().Theme()["alert"]
	// The sessions of this machine share one cell of the group row, so the session row names each.
	row := r.lines()[1]
	require.Contains(t, row, "build", "the session row names the session")
	at := len([]rune(row[:strings.Index(row, "build")]))

	plain := r.frame().At(at, 1).Style
	assert.Equal(t, alert, plain.Fg)
	assert.NotEqual(t, alert, plain.Bg)
	r.send(tickMsg{})
	lit := r.frame().At(at, 1).Style
	assert.Equal(t, alert, lit.Bg, "the surface of the cell is in the alert colour on the next second")
	assert.NotEqual(t, alert, lit.Fg)
	r.send(tickMsg{})
	assert.Equal(t, plain, r.frame().At(at, 1).Style, "the cell is as it was on the second after")
	assert.Equal(t, "tab.alert", r.lookOf(groupID(other)), "the cell asks for the same thing all the while")
}

// A cell that stands for cells with no room takes the most that they ask for, so a bell never hides.
func TestTheMoreCellTakesTheMarkOfWhatItHides(t *testing.T) {
	all := []chip{
		{id: "a", label: "aaaaaaaaaa", look: "tab"},
		{id: "b", label: "bbbbbbbbbb", look: "tab", need: needBusy},
		{id: "c", label: "cccccccccc", look: "tab", need: needAlert},
	}
	more := func(hidden int) chip { return chip{id: "more", label: "+1 …", look: "tab"} }
	cut := fitChips(all, 0, 20, more)
	require.Equal(t, "more", cut[len(cut)-1].id)
	assert.Equal(t, "tab.alert", cut[len(cut)-1].look)
	assert.Equal(t, needAlert, cut[len(cut)-1].need)

	group := func(hidden int) chip { return chip{id: "more", label: "+1 …", look: "chip.group"} }
	all[2].need = needBusy
	cut = fitChips(all, 0, 20, group)
	assert.Equal(t, "chip.group.busy", cut[len(cut)-1].look)
}
