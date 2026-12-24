package ui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
)

func TestAConnectToAHostWithNoSessionStartsOneThere(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 80, 12, mux.Config{Hosts: fake}, fake)
	here := r.client.Session()

	// The host answered, and has no session to show.
	r.send(mirroredMsg{host: "web"})
	there := r.client.Session()
	require.NotSame(t, here, there, "the client is on the host")
	info, ok := r.mux.Info(there)
	require.True(t, ok)
	assert.Equal(t, []string{"web"}, info.Windows[0].Hosts, "the session's program runs on the host")
	assert.NotContains(t, r.lines()[r.height-1], "already", "a connect that worked has nothing to say")
	// The host has a cell of its own on the group row. Its session is no second session of this machine.
	assert.Equal(t, "web", info.On)
	assert.Contains(t, r.groupRow(), " local ")
	assert.Contains(t, r.groupRow(), " web ")
	assert.Equal(t, 2, r.client.top(), "one session of the host makes no session row")

	// A program on this machine makes it a session of this machine again.
	require.NoError(t, r.mux.NewWindow(there, mux.Spawn{Host: mux.LocalHost}))
	info, _ = r.mux.Info(there)
	assert.Empty(t, info.On)
	r.mux.KillWindow(there, 1)

	// A second connect goes to the session that is on the host, and starts no other.
	r.client.show(here)
	r.send(mirroredMsg{host: "web"})
	assert.Same(t, there, r.client.Session())
	assert.Len(t, r.mux.List(), 2)
}

func TestAConnectToAHostWhoseSessionsAllShowGoesToOne(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 80, 12, mux.Config{Hosts: fake}, fake)
	here := r.client.Session()
	made, err := fake.MirrorAll(r.mux, "web")
	require.NoError(t, err)

	r.send(mirroredMsg{host: "web"})
	assert.Same(t, made[0], r.client.Session())
	assert.Len(t, r.mux.List(), 3, "the host got no session it did not have")
	assert.NotSame(t, here, r.client.Session())
}

// A session that shows a session of a host closes alone. Its host stays connected, and the line ends nothing there.
func TestTheMenuOfASessionOfAHostClosesThatViewAlone(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	made, err := fake.MirrorAll(r.mux, "web")
	require.NoError(t, err)
	r.client.show(made[0])

	r.keys(prefixKey, "s")
	assert.NotContains(t, r.menuLabels(), "Disconnect")
	assert.NotContains(t, r.menuLabels(), "End this session", "the session is the host's, and nothing here ends it")
	assert.Contains(t, r.menuLabels(), "Close this view")
	r.keys("esc")

	x, y := r.at(hostTabPrefix + sessionID(t, r, "logs"))
	r.rightClick(x, y)
	assert.Equal(t, []string{"Show", "Rename…", "Move left", "Move right", "Close this view"}, r.menuLabels(),
		"the tab of another session of the host")
	r.keys("esc")

	r.client.act(r.program, "kill-session:"+sessionID(t, r, "logs"))
	assert.Len(t, r.mux.List(), 2, "the view of that one session is gone")
	assert.Empty(t, fake.left(), "the host is still connected")
}

func TestDisconnectOnTheCellOfTheHostOnScreenLeavesTheWholeHost(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	here := r.client.Session()
	made, err := fake.MirrorAll(r.mux, "web")
	require.NoError(t, err)
	r.client.show(made[0])

	x, y := r.at(idSession)
	r.rightClick(x, y)
	require.Equal(t, "menu", r.client.overlay())
	assert.Equal(t, []string{"Move left", "Move right", "Host"}, r.menuLabels(), "the menu of the host, which is on screen already")
	r.pick("Host")
	r.pick("Disconnect")
	assert.Equal(t, []string{"web"}, fake.left(), "the host was disconnected, and no session of it alone")
	assert.Len(t, r.mux.List(), 1, "every session of the host is gone from here")
	for _, s := range made {
		r.send(endedMsg{session: s})
	}
	assert.Same(t, here, r.client.Session())
	assert.NotContains(t, r.groupRow(), "web")
	assert.Contains(t, r.lines()[r.height-1], "disconnected from web")
}

func TestTheCellOfAnotherHostHasTheSameLinesAndShowsIt(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	_, err := fake.MirrorAll(r.mux, "web")
	require.NoError(t, err)

	x, y := r.at(groupPrefix + sessionID(t, r, "work"))
	r.rightClick(x, y)
	assert.Equal(t, []string{"Show", "Move left", "Move right", "Host"}, r.menuLabels())
	r.pick("Host")
	r.pick("Disconnect")
	assert.Equal(t, []string{"web"}, fake.left())
	assert.Len(t, r.mux.List(), 1)
}

// The cell of this machine has no host to leave, and keeps the list of sessions.
func TestTheCellOfThisMachineOnScreenListsTheSessions(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	x, y := r.at(idSession)
	r.rightClick(x, y)
	assert.Contains(t, r.menuLabels(), "End this session")
	assert.NotContains(t, r.menuLabels(), "Host")
}
