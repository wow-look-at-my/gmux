package link

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sshRig is a link whose ssh is the script that plays it. status is what the script's control master answers.
// life is how many seconds the script's ssh waits before it ends with status 255 and no word.
func sshRig(t *testing.T, status, dir, life string) *rig {
	r := &rig{t: t}
	r.link = New(Options{
		Transport: Transport{Kind: "ssh", SSH: script(t, "ssh.sh", status, dir, life), Dest: "t"},
		Driver:    &lineDriver{argv: []string{"true"}},
		Notify: func(s State) {
			r.mu.Lock()
			r.states = append(r.states, s)
			r.mu.Unlock()
		},
		Retry: retry, Patience: 50 * time.Millisecond,
	})
	t.Cleanup(r.link.Close)
	return r
}

func TestASilentSSHThatSignsInIsNotEnded(t *testing.T) {
	dir := t.TempDir()
	r := sshRig(t, "255", dir, "600")
	r.link.Connect()
	r.waitFor("waiting for the user", prompting)
	assert.Equal(t, signInMessage, r.link.State().Message)
	assert.Contains(t, r.link.Console().Text(), "touch of a security key")
	pid := r.link.pid()
	require.Positive(t, pid)

	require.Never(t, func() bool { return r.count(phase(Retrying)) > 0 }, 500*time.Millisecond, tick,
		"the link ended an ssh that may wait for a touch")
	assert.Equal(t, pid, r.link.pid())
	assert.Equal(t, 1, starts(dir))

	// Ctrl-C in the console ends ssh, and the next try is the user's.
	r.link.Console().Input([]byte{3})
	r.waitFor("stopped", func(s State) bool { return s.Phase == Idle && s.Failure != None })
	assert.Equal(t, 1, starts(dir))
}

// stoppedAfterSignIn is a link that waits for the user after a sign-in that got no answer.
func stoppedAfterSignIn(s State) bool { return s.Phase == Idle && s.Failure != None }

func TestASignInThatEndsWithNoAnswerWaitsForTheUser(t *testing.T) {
	dir := t.TempDir()
	r := sshRig(t, "255", dir, "0.3")
	r.link.Connect()
	r.waitFor("stopped", stoppedAfterSignIn)
	assert.Equal(t, signInEndedMessage, r.link.State().Message)
	assert.Contains(t, r.link.Console().Text(), "Enter tries again")
	require.Never(t, func() bool { return starts(dir) > 1 }, 500*time.Millisecond, tick,
		"the link started a sign-in nobody asked for")

	// Enter in the console is the user's next try.
	r.link.Console().Input([]byte("\r"))
	require.Eventually(t, func() bool { return starts(dir) == 2 }, wait, tick, "Enter never started ssh again")
	require.Eventually(t, func() bool { return r.count(stoppedAfterSignIn) == 2 }, wait, tick)

	// A link of the same host that came up starts this again. A link the user stopped stays stopped.
	r.link.Resume()
	require.Eventually(t, func() bool { return starts(dir) == 3 }, wait, tick, "Resume never started ssh again")
	r.link.Disconnect()
	r.link.Resume()
	assert.Equal(t, None, r.link.State().Failure)
	require.Never(t, func() bool { return starts(dir) > 3 }, 500*time.Millisecond, tick, "Resume started a link the user stopped")
}

func TestASilentSSHOnAMasterIsNoAnswer(t *testing.T) {
	dir := t.TempDir()
	r := sshRig(t, "0", dir, "600")
	r.link.Connect()
	require.Eventually(t, func() bool { return starts(dir) >= 2 }, wait, tick, "the link never retried")

	retrying, ok := r.first(phase(Retrying))
	require.True(t, ok)
	assert.Equal(t, Network, retrying.Failure)
	assert.Equal(t, "no answer", retrying.Message)
	assert.Zero(t, r.count(func(s State) bool { return s.Prompt }))
}
