package hosts

import _ "embed"

import (
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// sessionsOn names the sessions on the test's tmux server, sorted. A session a server marked as its own is named by
// that server. A server that does not run has none.
func sessionsOn(srv *tmuxtest.Server) []string {
	out, err := srv.Run("list-sessions", "-F", "#{?#{@gmux_keeper},keeper-#{@gmux_keeper},#{session_name}}")
	if err != nil {
		return nil
	}
	names := strings.Fields(out)
	sort.Strings(names)
	return names
}

// holds waits until the test's tmux server has exactly these sessions.
func holds(t *testing.T, srv *tmuxtest.Server, want []string, why string) {
	t.Helper()
	require.Eventually(t, func() bool { return slices.Equal(sessionsOn(srv), want) }, wait, tick,
		"%s: the sessions are %q", why, sessionsOn(srv))
}

// owned counts the windows of a server's programs on the test's tmux server.
func owned(srv *tmuxtest.Server, owner string) int {
	return strings.Count(tagged(srv), owner+"/")
}

// keeperOf is the name of the session that a server marked as its own on the test's tmux server.
func keeperOf(t *testing.T, srv *tmuxtest.Server, owner string) string {
	t.Helper()
	for _, line := range strings.Split(srv.Must("list-sessions", "-F", "#{@gmux_keeper} #{session_name}"), "\n") {
		if name, ok := strings.CutPrefix(line, owner+" "); ok {
			return name
		}
	}
	t.Fatalf("the server %s marked no session as its own", owner)
	return ""
}

func TestLookingAtAHostMakesNothingThere(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		srv.Must("new-session", "-d", "-s", "logs", "cat")
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)
		theirs := []string{"logs", "work"}

		names, err := manager.Sessions("t")
		require.NoError(t, err)
		assert.ElementsMatch(t, theirs, names)
		assert.Equal(t, theirs, sessionsOn(srv), "a listing makes no session")
		assert.Empty(t, manager.Status(), "a listing keeps no link")
		assert.Empty(t, manager.Up())

		require.NoError(t, manager.Connect("t"))
		assert.Equal(t, theirs, sessionsOn(srv), "a connect to a host with no program of ours makes no session")
		assert.Empty(t, manager.Status(), "a connect to a host with no program of ours keeps no link")

		made, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 2)
		for _, s := range made {
			require.Eventually(t, func() bool { return len(m.View(s).Panes) > 0 }, wait, tick)
		}
		require.Eventually(t, func() bool { return slices.Equal(manager.Up(), []string{"t"}) }, wait, tick,
			"a host with a mirror that is up is up")
		assert.Equal(t, theirs, sessionsOn(srv), "a mirror makes no session")
		status := manager.Status()
		require.Len(t, status, 1)
		assert.Equal(t, 2, status[0].Mirrors)
		assert.Zero(t, status[0].Programs)
		require.Eventually(t, func() bool { return strings.HasSuffix(manager.Describe("t"), "· connected · 2 mirrors") }, wait, tick,
			"the host's line is %q", manager.Describe("t"))
		assert.Contains(t, manager.Describe("t"), "· tmux ", "the line names the version of tmux there")
		assert.NotContains(t, manager.Describe("t"), "program")

		// The menus ask a host that is up for its sessions again, and that makes nothing either.
		names, err = manager.Sessions("t")
		require.NoError(t, err)
		assert.ElementsMatch(t, theirs, names)
		assert.Equal(t, theirs, sessionsOn(srv))
	})
}

func TestAHostWhoseTmuxRunsNoServerHasNoSessions(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		manager := newManager(t, srv, "one", 0)
		names, err := manager.Sessions("t")
		require.NoError(t, err)
		assert.Empty(t, names)
		require.NoError(t, manager.Connect("t"))
		_, err = srv.Run("list-sessions")
		assert.Error(t, err, "looking at the host started no tmux server there")
		assert.Empty(t, manager.Status())
	})
}

// idle starts a tmux server on the socket that flags name, and ends its last session. The server stays.
func idle(t *testing.T, bin string, flags ...string) {
	t.Helper()
	tm := func(args ...string) {
		cmd := exec.Command(bin, append(slices.Clone(flags), args...)...)
		cmd.Env = tmuxtest.Environ()
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%v: %s", args, out)
	}
	t.Cleanup(func() { tm("kill-server") })
	tm("-f", "/dev/null", "new-session", "-d", "-s", "old", ";", "set-option", "-s", "exit-empty", "off")
	tm("kill-session", "-t", "old")
	tm("list-sessions")
}

func TestAHostWhoseTmuxServerHasNoSessionRunsPrograms(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		idle(t, bin, "-S", srv.Socket)
		manager := newManager(t, srv, "one", 0)
		names, err := manager.Sessions("t")
		require.NoError(t, err)
		assert.Empty(t, names)
		require.NoError(t, manager.Connect("t"))
		_, p := remoteSession(t, newMux(t, manager), "echo it-runs; exec cat")
		shows(t, p, "it-runs")
	})
}

// A host can run gmux with sessions, beside a tmux server whose last session ended.
func TestATmuxServerWithNoSessionHidesNoSessionOfTheGmuxBesideIt(t *testing.T) {
	t.Serial("every tmux this process starts reads TMUX_TMPDIR, and the test puts servers of its own there")
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		path, said := farPath(t, map[string]string{"gmux": farGmux, "tmux": "exec " + bin + ` "$@"`})
		manager := autoManager(t, path)
		// The path of a socket has a small limit.
		dir, err := os.MkdirTemp("/tmp", "tm")
		require.NoError(t, err)
		t.Cleanup(func() { os.RemoveAll(dir) })
		t.Setenv("TMUX_TMPDIR", dir)
		for _, socket := range []string{"default", sharedSocket, keeperPrefix + "one"} {
			idle(t, bin, "-L", socket)
		}
		names, err := manager.Sessions("far")
		require.NoError(t, err)
		assert.Equal(t, []string{"work", "both"}, names)
		require.NoError(t, manager.Connect("far"))

		// The keeper of a pane whose program ran on this host goes on to the gmux.
		keeper := autoKeeper("gmux", "one", 0, []string{"abc"}, true, false)
		out, err := exec.Command(keeper[0], keeper[1:]...).CombinedOutput()
		require.NoError(t, err, "%s", out)
		calls, err := os.ReadFile(said)
		require.NoError(t, err)
		assert.Contains(t, string(calls), "gmux server control\n")
		assert.Empty(t, string(out), "nothing failed")
	})
}

func TestAHostThatDoesNotAnswerSaysWhy(t *testing.T) {
	manager := New(Options{
		Registry: func() (Registry, error) {
			return Registry{Hosts: []Host{{Name: "t", Kind: "local", Tmux: []string{"sh", "-c", "echo 'the account is locked' >&2; exit 3", "sh"}}}}, nil
		},
		Owner: "one", Logf: t.Logf,
	})
	t.Cleanup(func() { manager.Shutdown(time.Second) })
	_, err := manager.Sessions("t")
	assert.ErrorContains(t, err, "t did not answer: the account is locked")
	assert.ErrorContains(t, manager.Connect("t"), "t did not answer: the account is locked")
	assert.Empty(t, manager.Status())
}

// olderGmux is a host whose gmux is from before `session list --names`. plain is what its plain listing does.
func olderGmux(t *testing.T, plain string) *Manager {
	t.Helper()
	script := `case "$*" in
*--names*) echo "Error: unknown flag: --names" >&2; exit 1 ;;
"session list") ` + plain + ` ;;
*) echo "unexpected: $*" >&2; exit 2 ;;
esac`
	manager := New(Options{
		Registry: func() (Registry, error) {
			return Registry{Hosts: []Host{{Name: "old", Kind: "local", Gmux: true, Tmux: []string{"sh", "-c", script, "sh"}}}}, nil
		},
		Owner: "one", ID: "me", Logf: t.Logf,
	})
	t.Cleanup(func() { manager.Shutdown(time.Second) })
	return manager
}

func TestAHostWithAnOlderGmuxStillListsItsSessions(t *testing.T) {
	manager := olderGmux(t, testAHostWithAnOlderGmuxStillListsItsSessionsSh)
	names, err := manager.Sessions("old")
	require.NoError(t, err)
	assert.Equal(t, []string{"work", "at @web", "odd: name"}, names,
		"the names come from the plain listing of a gmux with no --names, and a line that ends in @HOST is a mirror")
	require.NoError(t, manager.Connect("old"), "and the host answers a connect")

	none := olderGmux(t, `echo "Error: no server is running" >&2; exit 1`)
	names, err = none.Sessions("old")
	require.NoError(t, err, "an older gmux that runs no server has no sessions")
	assert.Empty(t, names)

	broken := olderGmux(t, `echo "Error: the disk is full" >&2; exit 1`)
	_, err = broken.Sessions("old")
	assert.ErrorContains(t, err, "the disk is full")
}

func TestTheKeeperSessionLastsWhileAProgramRuns(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)

		first, p := remoteSession(t, m, "exec cat")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		holds(t, srv, []string{"keeper-one", "work"}, "a program on the host makes the keeper session")
		second, q := remoteSession(t, m, "exec cat")
		require.Eventually(t, func() bool { return q.Info().Link == mux.LinkUp && owned(srv, "one") == 2 }, wait, tick)

		m.KillSession(first)
		require.Eventually(t, func() bool { return owned(srv, "one") == 1 }, wait, tick)
		assert.Never(t, func() bool { return !slices.Contains(sessionsOn(srv), "keeper-one") }, 500*time.Millisecond, tick,
			"the keeper session stays while a second program runs")
		assert.Equal(t, []string{"t"}, manager.Up())

		m.KillSession(second)
		holds(t, srv, []string{"work"}, "the keeper session goes with the last program, and the user's session stays")
		require.Eventually(t, func() bool { return len(manager.Status()) == 0 }, wait, tick, "the link goes with the last program")
		assert.Empty(t, manager.Up())
		assert.Equal(t, 2, panesOf(srv, "work"), "the user's session is as it was")

		// A program that starts later makes the session again.
		_, r := remoteSession(t, m, "stty -echo; echo again; exec cat")
		shows(t, r, "again")
		holds(t, srv, []string{"keeper-one", "work"}, "a new program makes the keeper session again")
	})
}

func TestAProgramThatEndsLeavesNoTmuxServerBehind(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)
		_, p := remoteSession(t, m, "echo bye; sleep 0.5")
		shows(t, p, "bye")
		require.Eventually(t, m.Empty, wait, tick)
		holds(t, srv, nil, "the session gmux made goes, and tmux with it")
		require.Eventually(t, func() bool { return len(manager.Status()) == 0 }, wait, tick)
	})
}

func TestAKeeperSessionThatHoldsAnotherServersProgramStays(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		ha := newManager(t, srv, "aaa", 100*time.Millisecond)
		hb := newManager(t, srv, "bbb", 100*time.Millisecond)
		ma, mb := newMux(t, ha), newMux(t, hb)
		sa, a := remoteSession(t, ma, "stty -echo; echo ready-a; exec cat")
		shows(t, a, "ready-a")
		sb, b := remoteSession(t, mb, "stty -echo; echo ready-b; exec cat")
		shows(t, b, "ready-b")

		ma.KillSession(sa)
		require.Eventually(t, func() bool { return owned(srv, "aaa") == 0 && len(ha.Status()) == 0 }, wait, tick)
		// The session goes a moment after the host does.
		require.Eventually(t, func() bool { return assert.ObjectsAreEqual([]string{"keeper-bbb"}, sessionsOn(srv)) }, wait, tick,
			"each server has a session of its own, and the other one stays: %q", sessionsOn(srv))
		b.Input([]byte("still-b\r"))
		shows(t, b, "still-b")

		mb.KillSession(sb)
		holds(t, srv, nil, "the last program of the last server takes the session away")
	})
}

func TestAKeptProgramKeepsItsSessionForTheNextServer(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		state := leave(t, srv, "one")
		assert.Equal(t, []string{"keeper-one", "work"}, sessionsOn(srv), "a released program keeps its session")

		second := newManager(t, srv, "one", 0)
		m := newMux(t, second)
		second.Hold()
		n, err := m.Restore(state, nil)
		second.Resume()
		require.NoError(t, err)
		require.Equal(t, 1, n)
		s, err := m.Find(state.Sessions[0].Name)
		require.NoError(t, err)
		p := m.ActivePane(s)
		shows(t, p, "before")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)

		m.KillSession(s)
		holds(t, srv, []string{"work"}, "the program taken back ended, and its session went")
	})
}

func TestShuttingDownTakesTheKeeperSessionAway(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		manager := New(Options{Registry: tmuxRegistry(srv), Owner: "one", Scrollback: 2000, Logf: t.Logf})
		m := mux.New(mux.Config{Shell: "/bin/sh", Scrollback: 2000, Hosts: manager})
		_, p := remoteSession(t, m, "exec cat")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		holds(t, srv, []string{"keeper-one", "work"}, "the program has its session")
		m.Close()
		manager.Shutdown(time.Second)
		assert.Equal(t, []string{"work"}, sessionsOn(srv), "a server that ends its programs leaves no session of its own")
	})
}

//go:embed testdata/test-a-host-with-an-older-gmux-still-lists-its-sessions.sh
var testAHostWithAnOlderGmuxStillListsItsSessionsSh string
