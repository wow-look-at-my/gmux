package ui

import (
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// upRig is a rig whose host web is up. The host db is known and not up.
func upRig(t *testing.T) (*rig, *fakeHosts) {
	t.Helper()
	fake := &fakeHosts{up: []string{"web"}}
	return newRigOn(t, 100, 24, mux.Config{Hosts: fake}, fake), fake
}

func TestTheSessionMenuListsTheSessionsOfTheHostsThatAreUp(t *testing.T) {
	r, fake := upRig(t)
	r.keys(prefixKey, "s")
	assert.Equal(t, []string{"● main  1 win", "New session"}, r.menuLabels()[:2], "the menu draws at once from an empty cache")
	r.eventually(func() bool { return slices.Contains(fake.wasAsked(), "web") }, "the menu asks each host that is up")
	assert.Equal(t, []string{"web"}, fake.wasAsked(), "a host that is not up is not asked")

	// The mark is on New session when the answer comes.
	r.keys("down", "down")
	require.Equal(t, 1, r.client.menu.Selected(0))
	r.send(remoteListMsg{host: "web", names: []string{"work", "logs"}})
	labels := r.menuLabels()
	assert.Equal(t, []string{"● main  1 win", "  work @web", "  logs @web", "New session"}, labels[:4])
	assert.Equal(t, indexOf(labels, "New session"), r.client.menu.Selected(0), "the mark stays on its line")

	// Picking a line mirrors the session.
	r.pick("  work @web")
	assert.Equal(t, []string{"web/work"}, fake.mirrors())
	info, ok := r.mux.Info(r.client.Session())
	require.True(t, ok)
	assert.Equal(t, "web", info.Host)
	assert.Equal(t, "work", info.Target)

	// The session cell names the host, and the row under it the session.
	assert.Contains(t, r.groupRow(), " web ")
	assert.Contains(t, r.lines()[1], " work ", "the row of the host has a tab for the session")
	tip, _ := r.tooltip("session")
	assert.Equal(t, "The sessions of web. Click for the list of sessions. Drag the cell along the row to move the session", tip)

	// The mirror's own line has the tag, and the session it shows is not listed again.
	r.keys(prefixKey, "s")
	labels = r.menuLabels()
	assert.Contains(t, labels, "● work @web  1 win")
	assert.Contains(t, labels, "  logs @web")
	assert.NotContains(t, labels, "  work @web")
}

func TestAHostThatFailsHasNoLinesAndNoError(t *testing.T) {
	r, _ := upRig(t)
	r.send(remoteListMsg{host: "web", names: []string{"logs"}})
	r.keys(prefixKey, "s")
	assert.Contains(t, r.menuLabels(), "  logs @web", "the menu draws from the cache")
	r.send(remoteListMsg{host: "web", err: errors.New("web did not answer")})
	assert.NotContains(t, r.menuLabels(), "  logs @web")
	_, info := r.bars()
	assert.NotContains(t, info, "did not answer")
}

func TestTheAnswerRedrawsTheSessionLineOfTheMainMenu(t *testing.T) {
	r, _ := upRig(t)
	r.clickOn(idMainMenu)
	r.pick("Session")
	require.Equal(t, 2, r.client.menu.Depth())
	r.send(remoteListMsg{host: "web", names: []string{"logs"}})
	require.Equal(t, 2, r.client.menu.Depth(), "the submenu stays open")
	assert.Equal(t, "Session", r.client.menu.Items(0)[r.client.menu.Selected(0)].Label)
	assert.Contains(t, r.menuLabels(), "  logs @web")
}

func TestAnAnswerWithNoSessionsMenuOpenChangesNothingOnScreen(t *testing.T) {
	r, _ := upRig(t)
	r.send(remoteListMsg{host: "web", names: []string{"logs"}})
	assert.Equal(t, "", r.client.overlay())
	r.clickOn(idMainMenu)
	r.pick("Window")
	r.keys("esc")
	require.Nil(t, r.client.menu)
	r.send(remoteListMsg{host: "web", names: []string{"other"}})
	assert.Nil(t, r.client.menu, "the answer opens no menu")
}
