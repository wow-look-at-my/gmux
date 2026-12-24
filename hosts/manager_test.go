package hosts

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/vt"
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

func TestATmuxThatExitsBeforeItAnswersShowsItsReason(t *testing.T) {
	// The tmux finds the session of the server, and fails once it speaks control mode.
	finds := `case "$*" in *-C*) ;; *list-windows*) echo '$1 kone w'; exit 0 ;; *) exit 0 ;; esac; `
	for name, c := range map[string]struct{ script, want string }{
		"exit":    {"echo '%exit server exited unexpectedly'; exit 1", "tmux exited: server exited unexpectedly"},
		"refused": {"printf '%s\\n' '%begin 1 1 0' 'no space left' '%error 1 1 0' '%exit'; exit 1", "tmux refused to start: no space left"},
		"stray":   {"echo 'this account is locked'; exit 1", "tmux did not start: this account is locked"},
	} {
		t.Run(name, func(t *testing.T) {
			manager := New(Options{
				Registry: func() (Registry, error) {
					return Registry{Hosts: []Host{{Name: "t", Kind: "local", Tmux: []string{"sh", "-c", finds + c.script, "sh"}}}}, nil
				},
				Owner: "one", Scrollback: 2000, Logf: t.Logf,
			})
			t.Cleanup(func() { manager.Shutdown(time.Second) })
			_, p := remoteSession(t, newMux(t, manager), "exec cat")
			require.Eventually(t, func() bool {
				info := p.Info()
				return info.Link == mux.LinkStale && info.Message == c.want
			}, wait, tick, "the pane never showed why tmux exited")
		})
	}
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

// shows waits for a text on the pane's screen. A long line that wrapped at the pane's edge is whole in the text it
// searches.
func shows(t *testing.T, p *mux.Pane, text string) {
	t.Helper()
	require.Eventually(t, func() bool { return strings.Contains(strings.ReplaceAll(p.Capture(), "\n", ""), text) }, wait, tick,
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

func TestARemoteProgramRunsATmuxOfItsOwn(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 0))
		// A socket path has a small limit, so the directory is short.
		dir, err := os.MkdirTemp("", "tm")
		require.NoError(t, err)
		inner := tmuxtest.On(t, bin, filepath.Join(dir, "s"))
		t.Cleanup(func() {
			_, _ = inner.Run("kill-server")
			os.RemoveAll(dir)
		})
		// The shell of the pane writes its TMUX into the command of the inner session, whose screen stays.
		_, p := remoteSession(t, m, "exec "+strings.Join(inner.Tmux(), " ")+` new-session -s mine "echo in-tmux:${TMUX:-no}:inner-up; exec cat"`)
		shows(t, p, "in-tmux:no:inner-up")
	})
}

func TestARemoteProgramReadsTheNameOfTheTerminal(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 0))
		_, plain := remoteSession(t, m, "echo :${TERM_PROGRAM-none}:; exec cat")
		shows(t, plain, ":")
		assert.NotContains(t, plain.Capture(), ":ghostty", "a terminal nobody named gives no name")

		m.SetTerminal([]string{"TERM=xterm-ghostty", "TERM_PROGRAM=ghostty", "TERM_PROGRAM_VERSION=1.3.9"})
		_, named := remoteSession(t, m, "echo :$TERM_PROGRAM $TERM_PROGRAM_VERSION:; exec cat")
		shows(t, named, ":ghostty 1.3.9:")
	})
}

func TestARemoteProgramReadsTheClipboard(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		// tmux keeps a program's question to itself, so the pane takes it to the clients' terminals.
		srv := tmuxtest.NewServer(t, bin)
		m := newMux(t, newManager(t, srv, "one", 0))
		asked := make(chan *mux.Pane, 4)
		defer m.Watch(func(e mux.Event) {
			if e.Kind == mux.ClipboardAsk {
				asked <- e.Pane
			}
		})()
		_, p := remoteSession(t, m, `stty raw -echo; printf '\033]52;c;?\007'; exec cat -v`)
		select {
		case from := <-asked:
			assert.Same(t, p, from)
		case <-time.After(wait):
			t.Fatal("the question of the remote program never reached a client")
		}
		require.True(t, p.AnswerClipboard("held"))
		shows(t, p, "^[]52;c;aGVsZA==^G")
	})
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		// A tmux that is set to answer does, from its own buffer. A second answer would be typed into the program.
		srv := tmuxtest.NewServer(t, bin)
		_, err := srv.Run("new-session", "-d", "-s", "theirs", "sleep 600")
		require.NoError(t, err)
		_, err = srv.Run("set-option", "-s", "set-clipboard", "on")
		require.NoError(t, err)
		_, err = srv.Run("set-buffer", "hello")
		require.NoError(t, err)
		m := newMux(t, newManager(t, srv, "one", 0))
		asked := make(chan *mux.Pane, 4)
		defer m.Watch(func(e mux.Event) {
			if e.Kind == mux.ClipboardAsk {
				asked <- e.Pane
			}
		})()
		_, p := remoteSession(t, m, `stty raw -echo; printf '\033]52;c;?\007'; exec cat -v`)
		shows(t, p, "aGVsbG8=^G")
		assert.Empty(t, asked, "the pane leaves the question to tmux")
		assert.False(t, p.AnswerClipboard("held"))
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

		// What ran while the link was down is in the pane, line for line, history and all.
		want := make([]string, 60)
		for i := range want {
			want[i] = "n" + strconv.Itoa(i)
		}
		require.Eventually(t, func() bool { return slices.Equal(lines(p), want) }, wait, tick,
			"the pane holds every line once")
		assert.Equal(t, want, lines(p))
	})
}

// lines is a pane's history and screen, a line each, with blank lines at the end left out.
func lines(p *mux.Pane) []string {
	var out []string
	p.Draw(func(f mux.Frame) {
		s := f.Screen
		row := func(cells []vt.Cell) string {
			var b strings.Builder
			for _, c := range cells {
				b.WriteString(s.Text(c))
			}
			return strings.TrimRight(b.String(), " ")
		}
		for i := range s.HistoryLen() {
			out = append(out, row(s.HistoryRow(i)))
		}
		_, rows := s.Size()
		for y := range rows {
			out = append(out, row(s.Row(y)))
		}
	})
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

func TestServersOnOneHostKeepTheirOwnPrograms(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		ha := newManager(t, srv, "aaa", 100*time.Millisecond)
		hb := newManager(t, srv, "bbb", 100*time.Millisecond)
		ma, mb := newMux(t, ha), newMux(t, hb)
		state := func() string {
			windows, _ := srv.Run("list-windows", "-a", "-F", "#{window_id} #{pane_id} #{@gmux}")
			return fmt.Sprintf("a: %s %+v\nb: %s %+v\nwindows:\n%s", describe(ma), ha.Status(), describe(mb), hb.Status(), windows)
		}
		// One server at a time starts tmux on the host: clients that start one server in the same moment race.
		_, a := remoteSession(t, ma, "stty -echo; echo ready-a; exec cat")
		showsOr(t, a, "ready-a", state)
		_, b := remoteSession(t, mb, "stty -echo; echo ready-b; exec cat")
		showsOr(t, b, "ready-b", state)

		// Both links drop and come back. Each finds its own window again by its tag.
		sinceA, sinceB := a.Info().Since, b.Info().Since
		require.Equal(t, 2, srv.KillControlClients())
		back := func(p *mux.Pane, since time.Time) bool {
			info := p.Info()
			return info.Link == mux.LinkUp && info.Since.After(since)
		}
		require.Eventually(t, func() bool { return back(a, sinceA) && back(b, sinceB) }, wait, tick)
		a.Input([]byte("only-a\r"))
		showsOr(t, a, "only-a", state)
		b.Input([]byte("only-b\r"))
		showsOr(t, b, "only-b", state)
		assert.NotContains(t, a.Capture(), "only-b")
		assert.NotContains(t, b.Capture(), "only-a")
	})
}

// describe says what the panes of a multiplexer know about their links.
func describe(m *mux.Mux) string {
	var out []string
	for _, info := range m.List() {
		if s, err := m.Find(info.Name); err == nil {
			if p := m.ActivePane(s); p != nil {
				out = append(out, fmt.Sprintf("%+v", p.Info()))
			}
		}
	}
	if len(out) == 0 {
		return "no pane"
	}
	return strings.Join(out, "; ")
}

// showsOr waits for a pane to show a text, and says what state everything is in when it never does.
func showsOr(t *testing.T, p *mux.Pane, text string, state func() string) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for !strings.Contains(p.Capture(), text) {
		if time.Now().After(deadline) {
			require.FailNow(t, "the pane never showed "+text, "It shows:\n%s\n%s", p.Capture(), state())
		}
		time.Sleep(tick)
	}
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
		"3.1c": true, "3.0": true, "3.0a": true, "2.9a": false, "": false, "junk": false,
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

func TestUpNamesTheHostsWhoseLinkIsUp(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		hm := newManager(t, srv, "one", 0)
		assert.Empty(t, hm.Up(), "a host nobody reached is not up")
		m := newMux(t, hm)
		_, p := remoteSession(t, m, "exec cat")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		assert.Equal(t, []string{"t"}, hm.Up())
		require.NoError(t, hm.Disconnect("t"))
		require.Eventually(t, func() bool { return len(hm.Up()) == 0 }, wait, tick, "a host that disconnected is not up")
	})
}
