package mux

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

func TestTheKeysOfOnePaneOfTheSetGoToEveryPaneOfIt(t *testing.T) {
	m := newMux(t)
	a := newSession(t, m, SessionOptions{Name: "a"})
	b := newSession(t, m, SessionOptions{Name: "b"})
	pa, pb := m.ActivePane(a), m.ActivePane(b)
	assert.Equal(t, []*Pane{pa}, m.TypedBy(pa), "a pane outside the set takes only its own keys")

	m.SetTyping(pb, true)
	m.SetTyping(pa, true)
	assert.Equal(t, []*Pane{pa, pb}, m.TypedBy(pb), "the set spans sessions")
	assert.True(t, m.View(a).Panes[0].Typing)
	require.NoError(t, m.Split(a, layout.Columns, Spawn{}))
	other := m.ActivePane(a)
	assert.Equal(t, []*Pane{other}, m.TypedBy(other))
	assert.False(t, m.View(a).Panes[1].Typing)

	m.SetTyping(pb, false)
	assert.Equal(t, []*Pane{pa}, m.Typing())
	m.SetTyping(pb, true)
	m.KillSession(b)
	require.Eventually(t, func() bool { return len(m.Typing()) == 1 }, wait, 5*time.Millisecond,
		"a pane whose program ended leaves the set")
	m.StopTyping()
	assert.Empty(t, m.Typing())
}
