package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/server"
)

// person says whether somebody is at the terminal of an attach, on a machine where root can be asked.
func person(t *testing.T, there bool) {
	oldTerminal, oldReach := atTerminal, rootInReach
	atTerminal, rootInReach = func() bool { return there }, func() bool { return true }
	t.Cleanup(func() { atTerminal, rootInReach = oldTerminal, oldReach })
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(ShieldEnv, "")
}

// attachAndLeave attaches to a session that exists, leaves it, and returns what the command printed.
func (h *harness) attachAndLeave(name string) string {
	h.t.Helper()
	done := h.background("session", "attach", "-t", name)
	require.Eventually(h.t, func() bool {
		resp, err := server.Ask(h.socket, server.Request{Op: server.OpList})
		return err == nil && len(resp.Sessions) == 1 && resp.Sessions[0].Attached == 1
	}, ttytest.Wait, 20*time.Millisecond, "the server never counted the attached client")
	h.reading("there")
	h.term.Send("\x02d")
	return h.await(done)
}

func TestTheFirstAttachAsksRootForTheHelperOneTime(t *testing.T) {
	h := newHarness(t)
	if score, _, ok := pty.Score(); !ok || shielded(os.Getpid(), score) {
		t.Skip("nothing on this system ends a server of the test")
	}
	helper, _ := helperIn(t, t.TempDir())
	ran := rootWrites(t)
	person(t, true)
	h.ok("session", "new", "-d", "-s", "live")

	out := h.attachAndLeave("live")
	assert.Contains(t, out, "root is asked one time")
	assert.Contains(t, out, "gmux server shield --remove")
	require.Len(t, *ran, 2, "root installs the helper, and the helper shields the server")
	assert.True(t, (*ran)[0].ask, "sudo may ask the person for the password")
	assert.Equal(t, helper, (*ran)[0].argv[4])
	// The server of the harness runs in this process.
	assert.True(t, (*ran)[1].ask)
	assert.Equal(t, []string{helper, strconv.Itoa(os.Getpid())}, (*ran)[1].argv[:2])
	// The root of the test shields nothing, and the attach says so and goes on.
	assert.Contains(t, out, "the server stays as it was")
	assert.Contains(t, out, "detached")

	// An answer stands: with the helper gone again, the next attach asks nothing.
	*ran = nil
	require.NoError(t, os.Remove(helper))
	out = h.attachAndLeave("live")
	assert.Empty(t, *ran)
	assert.NotContains(t, out, "root is asked")

	// A user who was asked about a helper that only set a score is asked one more time, for the one that does more.
	require.NoError(t, os.WriteFile(askedPath(), nil, 0o600))
	assert.Contains(t, h.attachAndLeave("live"), "root is asked one time")
	*ran = nil
	require.NoError(t, os.Remove(helper))
	assert.NotContains(t, h.attachAndLeave("live"), "root is asked")
	assert.Empty(t, *ran)
}

// A gmux uses the helper that an earlier gmux installed, whatever its text, while it does all this gmux asks.
func TestALaterGmuxUsesTheHelperAnEarlierOneInstalled(t *testing.T) {
	helper, _ := helperIn(t, t.TempDir())
	assert.Zero(t, installedDoes(), "no helper does nothing")
	require.NoError(t, os.MkdirAll(filepath.Dir(helper), 0o755))

	// The helper of the first gmux that had one only set a score.
	require.NoError(t, os.WriteFile(helper, []byte("the text of the first helper\n"), 0o755))
	assert.Equal(t, 1, installedDoes())
	assert.False(t, shieldInstalled(), "a helper that moves no process is installed anew, one time")

	require.NoError(t, os.WriteFile(helper, []byte("the text of another gmux\ndoes=2\n"), 0o755))
	assert.True(t, shieldInstalled(), "a helper that does the same is not installed again")
	assert.Equal(t, shieldMoves, helperDoes(shieldScript), "the helper of this gmux says what it does")
}

func TestAnAttachWithNobodyAtTheTerminalAsksRootNothing(t *testing.T) {
	h := newHarness(t)
	helperIn(t, t.TempDir())
	ran := rootWrites(t)
	person(t, false)
	h.ok("session", "new", "-d", "-s", "live")
	assert.NotContains(t, h.attachAndLeave("live"), "root is asked")
	assert.Empty(t, *ran)
	_, err := os.Stat(askedPath())
	assert.ErrorIs(t, err, os.ErrNotExist, "an attach that asked nobody leaves the question for a person")
}

func TestThePackageInstallsTheHelperForEveryUser(t *testing.T) {
	h := newHarness(t)
	helper, rule := helperIn(t, t.TempDir())
	ran := rootWrites(t)
	// No server runs: the install of a package asks none.
	assert.Contains(t, h.ok("server", "shield", "--system"), "every server on this machine shields itself")
	require.Len(t, *ran, 1)
	assert.False(t, (*ran)[0].ask, "the install of a package has no terminal to ask on")
	assert.Equal(t, []string{helper, rule, shieldScript, "ALL ALL=(root) NOPASSWD: " + helper}, (*ran)[0].argv[4:])
}
