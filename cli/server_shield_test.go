package cli

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/pty"
)

func TestShieldHasRootSetTheScoreOfTheServer(t *testing.T) {
	h := newHarness(t)
	var ran [][]string
	old := asRoot
	asRoot = func(argv ...string) error {
		ran = append(ran, argv)
		return nil
	}
	t.Cleanup(func() { asRoot = old })
	h.ok("session", "new", "-d", "-s", "work")

	score, shielded, ok := pty.Score()
	if !ok {
		h.fails("no out-of-memory killer", "server", "shield")
		assert.Empty(t, ran)
		return
	}
	if shielded {
		assert.Contains(t, h.ok("server", "shield"), "never takes the server")
		assert.Empty(t, ran, "a server that is never taken needs nothing from root")
		return
	}
	// The root of the test sets nothing, so the command says what the kernel still counts.
	h.fails("still counts the server at "+strconv.Itoa(score), "server", "shield")
	// The server of the harness runs in this process.
	want := "echo -1000 > /proc/" + strconv.Itoa(os.Getpid()) + "/oom_score_adj"
	require.Equal(t, [][]string{{"sh", "-c", want}}, ran)
}
