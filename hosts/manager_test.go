package hosts

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/mux"
)

const (
	wait = tmuxtest.Wait
	tick = 10 * time.Millisecond
)

// newManager is a manager whose host t is the test's tmux server, reached with no network.
func newManager(t *testing.T, srv *tmuxtest.Server, owner string, retry time.Duration) *Manager {
	m := New(Options{
		Registry: func() (Registry, error) {
			return Registry{Hosts: []Host{{Name: "t", Kind: "local", Tmux: srv.Tmux()}}}, nil
		},
		Owner: owner, Scrollback: 2000, Retry: retry, Logf: t.Logf,
	})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	return m
}

func newMux(t *testing.T, hosts *Manager) *mux.Mux {
	m := mux.New(mux.Config{Shell: "/bin/sh", Scrollback: 2000, Hosts: hosts})
	t.Cleanup(m.Close)
	return m
}

func remoteSession(t *testing.T, m *mux.Mux, script string) (*mux.Session, *mux.Pane) {
	s, err := m.NewSession(mux.SessionOptions{
		Cols: 60, Rows: 20, Spawn: mux.Spawn{Host: "t", Command: []string{"sh", "-c", script}},
	})
	require.NoError(t, err)
	return s, m.ActivePane(s)
}

func shows(t *testing.T, p *mux.Pane, text string) {
	t.Helper()
	require.Eventually(t, func() bool { return strings.Contains(p.Capture(), text) }, wait, tick,
		"the pane never showed %q", text)
}

// tagged lists the tags of the windows on the server.
func tagged(srv *tmuxtest.Server) string {
	out, _ := srv.Run("list-windows", "-a", "-F", "#{@gmux} #{window_width}x#{window_height}")
	return out
}

func TestARemotePaneRunsItsProgramUnderTmux(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 0))
		_, p := remoteSession(t, m, "stty -echo; echo up-$((1+2)) $TERM $COLORTERM; exec cat")
		shows(t, p, "up-3 xterm-256color truecolor")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		assert.Equal(t, "t", p.Info().Host)
		p.Input([]byte("typed\r"))
		shows(t, p, "typed")
		assert.Contains(t, tagged(srv), "one/")
		assert.Contains(t, tagged(srv), "60x20", "the window has the pane's size")
	})
}

func TestInputBeforeTheHostAnswersReachesTheProgram(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 0))
		_, p := remoteSession(t, m, "stty -echo; exec cat")
		p.Input([]byte("early\r"))
		shows(t, p, "early")
	})
}

func TestAResizeReachesTheHost(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 0))
		s, p := remoteSession(t, m, "exec cat")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		m.Attach(s, 1, 47, 13)
		require.Eventually(t, func() bool { return strings.Contains(tagged(srv), "47x13") }, wait, tick)
	})
}

func TestTheProgramEndingTakesThePaneAway(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 0))
		remoteSession(t, m, "echo bye; sleep 0.3")
		require.Eventually(t, m.Empty, wait, tick, "the session ends with its program")
	})
}

func TestEndingASessionEndsItsPrograms(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 0))
		s, p := remoteSession(t, m, "exec cat")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		require.Eventually(t, func() bool { return strings.Contains(tagged(srv), "one/") }, wait, tick)
		m.KillSession(s)
		require.Eventually(t, func() bool { return !strings.Contains(tagged(srv), "one/") }, wait, tick)
	})
}

// counter prints numbered lines, slowly, then stops.
const counter = `i=0; while [ $i -lt 60 ]; do echo n$i; i=$((i+1)); sleep 0.05; done; exec sleep 600`

func TestADroppedLinkComesBackWithTheScreen(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 300*time.Millisecond))
		_, p := remoteSession(t, m, counter)
		shows(t, p, "n10")

		require.Equal(t, 1, srv.KillControlClients())
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkStale }, wait, tick,
			"a link that worked and dropped is stale")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick,
			"the link comes back by itself")
		shows(t, p, "n59")

		// What ran while the link was down is on the screen, line for line as tmux has it.
		want := strings.TrimRight(srv.Must("capture-pane", "-p", "-t", windowOf(t, srv, "one")), "\n ")
		require.Eventually(t, func() bool { return trimmed(p.Capture()) == trimmed(want) }, wait, tick)
	})
}

func trimmed(text string) string {
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

// windowOf is the window of the server's programs that an owner tagged.
func windowOf(t *testing.T, srv *tmuxtest.Server, owner string) string {
	for _, line := range strings.Split(srv.Must("list-windows", "-a", "-F", "#{window_id} #{@gmux}"), "\n") {
		if id, tag, ok := strings.Cut(line, " "); ok && strings.HasPrefix(tag, owner+"/") {
			return id
		}
	}
	t.Fatalf("no window of %s", owner)
	return ""
}

func TestServersOnOneHostKeepTheirOwnPrograms(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		ma := newMux(t, newManager(t, srv, "aaa", 100*time.Millisecond))
		mb := newMux(t, newManager(t, srv, "bbb", 100*time.Millisecond))
		_, pa := remoteSession(t, ma, "stty -echo; echo ready-a; exec cat")
		_, pb := remoteSession(t, mb, "stty -echo; echo ready-b; exec cat")
		shows(t, pa, "ready-a")
		shows(t, pb, "ready-b")

		// Both links drop and come back. Each finds its own window again by its tag.
		require.Equal(t, 2, srv.KillControlClients())
		require.Eventually(t, func() bool { return pa.Info().Link == mux.LinkUp && pb.Info().Link == mux.LinkUp }, wait, tick)
		pa.Input([]byte("only-a\r"))
		shows(t, pa, "only-a")
		pb.Input([]byte("only-b\r"))
		shows(t, pb, "only-b")
		assert.NotContains(t, pa.Capture(), "only-b")
		assert.NotContains(t, pb.Capture(), "only-a")
	})
}

func TestAPaneClosedWhileTheLinkIsDownEndsItsProgramAtTheNextConnect(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 500*time.Millisecond))
		s, p := remoteSession(t, m, "exec cat")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		require.Equal(t, 1, srv.KillControlClients())
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkStale }, wait, tick)
		m.KillSession(s)
		require.Eventually(t, m.Empty, wait, tick, "the pane leaves at once")
		require.Eventually(t, func() bool { return !strings.Contains(tagged(srv), "one/") }, wait, tick,
			"the host ends the program once the link is back")
	})
}

func TestAProgramStartsInItsDirectory(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 0))
		dir := t.TempDir()
		s, err := m.NewSession(mux.SessionOptions{
			Cols: 60, Rows: 20, Spawn: mux.Spawn{Host: "t", Dir: dir, Command: []string{"sh", "-c", "pwd; exec cat"}},
		})
		require.NoError(t, err)
		shows(t, m.ActivePane(s), dir)
	})
}

func TestSupportedVersions(t *testing.T) {
	for version, want := range map[string]bool{
		"3.2": true, "3.2a": true, "3.4": true, "3.10": true, "4.0": true, "next-3.6": true, "master": true,
		"3.1c": false, "3.0": false, "2.9a": false, "": false, "junk": false,
	} {
		assert.Equal(t, want, supported(version), version)
	}
}

func TestStatusNamesEachHost(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		hm := newManager(t, srv, "one", 0)
		m := newMux(t, hm)
		_, p := remoteSession(t, m, "exec cat")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		status := hm.Status()
		require.Len(t, status, 1)
		assert.Equal(t, "t", status[0].Name)
		assert.Equal(t, "local", status[0].Kind)
		assert.Equal(t, 1, status[0].Programs)
		version := strings.TrimPrefix(strings.TrimSpace(srv.Must("display-message", "-p", "#{version}")), "next-")
		assert.Equal(t, version, strings.TrimPrefix(status[0].Version, "next-"))
		_, err := strconv.Atoi(version[:1])
		assert.NoError(t, err)
	})
}
