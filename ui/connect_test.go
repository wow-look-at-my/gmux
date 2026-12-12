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

// A mirror ends nothing on its host, so its line says so and is no step away.
func TestTheSessionMenuClosesAMirrorAndSaysItsProgramsKeepRunning(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	made, err := fake.MirrorAll(r.mux, "web")
	require.NoError(t, err)
	r.client.show(made[0])

	r.keys(prefixKey, "s")
	assert.Contains(t, r.menuLabels(), "Close here, keep it running on web")
	assert.NotContains(t, r.menuLabels(), "End this session")
	r.pick("Close here, keep it running on web")
	assert.Len(t, r.mux.List(), 2, "the mirror is gone from here")
	r.send(endedMsg{session: made[0]})
	assert.NotSame(t, made[0], r.client.Session())
}
