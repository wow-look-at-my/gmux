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

	// Ctrl-C in the console ends ssh, and the link tries again.
	r.link.Console().Input([]byte{3})
	r.waitFor("retrying", phase(Retrying))
}

func TestASignInThatEndedRestsBeforeTheNext(t *testing.T) {
	dir := t.TempDir()
	r := sshRig(t, "255", dir, "0.3")
	r.link.o.SignInRest = 1500 * time.Millisecond
	r.link.Connect()
	r.waitFor("retrying", phase(Retrying))
	ended := time.Now()

	// The link tries again by itself, and its next sign-in starts only after the rest.
	require.Eventually(t, func() bool { return r.count(phase(Connecting)) == 2 }, wait, tick, "the link stopped trying")
	require.Never(t, func() bool { return starts(dir) > 1 }, time.Second, tick, "a new sign-in started inside the rest")
	assert.Contains(t, r.link.Console().Text(), "Enter starts it")
	require.Eventually(t, func() bool { return starts(dir) == 2 }, wait, tick, "the link never signed in again")
	assert.GreaterOrEqual(t, time.Since(ended), 1400*time.Millisecond)

	// Enter in the console starts a sign-in that rests.
	require.Eventually(t, func() bool { return r.count(phase(Connecting)) == 3 }, wait, tick)
	r.link.o.SignInRest = time.Hour
	r.link.Console().Input([]byte("\r"))
	asked := time.Now()
	require.Eventually(t, func() bool { return starts(dir) == 3 }, wait, tick, "Enter never started the sign-in")
	assert.Less(t, time.Since(asked), time.Second)
}

func TestASignInOnAMasterDoesNotRest(t *testing.T) {
	dir := t.TempDir()
	r := sshRig(t, "0", dir, "0.1")
	r.link.o.SignInRest = time.Hour
	r.link.Connect()
	require.Eventually(t, func() bool { return starts(dir) >= 3 }, wait, tick, "a link on a master waited for a rest")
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
