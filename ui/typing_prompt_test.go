package ui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
)

func TestKeysForTheSetStayOutOfASignInPromptAndItsAnswerStaysInIt(t *testing.T) {
	r, hosts, web := remoteRig(t)
	require.NoError(t, r.mux.NewWindow(r.session, mux.Spawn{Host: "db"}))
	db := hosts.last()
	db.sink.Link(mux.LinkInfo{Host: "db", State: mux.LinkUp, Since: r.now})
	r.keys("ctrl+b", "b")
	r.mux.SelectWindow(r.session, 1)
	r.keys("ctrl+b", "b")
	require.Len(t, r.mux.Typing(), 2)

	console := newConsole("user@web's password: ")
	web.sink.Link(mux.LinkInfo{Host: "web", State: mux.LinkWaiting, Prompt: true, Since: r.now, Console: console})
	r.keys("p", "w", "enter")
	assert.Equal(t, "pw\r", console.received())
	assert.Empty(t, db.received(), "an answer to a sign-in prompt goes to no other pane")

	r.mux.SelectWindow(r.session, 2)
	r.keys("l", "s")
	r.eventually(func() bool { return db.received() == "ls" }, "the pane in focus never got its keys")
	assert.Equal(t, "pw\r", console.received(), "keys typed in another pane stay out of the prompt")
	assert.Empty(t, web.received())
}
