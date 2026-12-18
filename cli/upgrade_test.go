package cli

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/server"
)

// replacing makes the harness's server hand over to a new server in this
// process, the way an exec does: the new one reads the handoff. The one
// never runs again. It returns where each new server arrives.
func (h *harness) replacing(version string) chan *server.Server {
	next := make(chan *server.Server, 4)
	h.exec = func(argv, env []string) error {
		for _, entry := range env {
			if path, ok := strings.CutPrefix(entry, server.HandoffEnv+"="); ok {
				os.Setenv(server.HandoffEnv, path)
			}
		}
		srv := server.New(server.Options{
			Socket: h.socket, NoStats: true, NoPRs: true, Mux: mux.Config{Shell: "/bin/sh"}, Exec: h.exec, Version: version,
		})
		if err := srv.Listen(); err != nil {
			return err
		}
		go srv.Serve()
		next <- srv
		// An exec does not return.
		select {}
	}
	h.t.Cleanup(func() {
		for {
			select {
			case srv := <-next:
				srv.Close()
			default:
				return
			}
		}
	})
	return next
}

// shows waits until one client shows the session of that name.
func (h *harness) shows(name string) {
	h.t.Helper()
	require.Eventually(h.t, func() bool {
		resp, err := server.Ask(h.socket, server.Request{Op: server.OpList})
		if err != nil {
			return false
		}
		for _, s := range resp.Sessions {
			if s.Name == name && s.Attached == 1 {
				return true
			}
		}
		return false
	}, ttytest.Wait, 20*time.Millisecond, "no client ever showed %s", name)
}

func TestAnUpgradeShowsTheSessionTheTerminalShowedLast(t *testing.T) {
	h := newHarness(t)
	next := h.replacing("54")
	starts, err := executable()
	require.NoError(t, err)

	h.ok("session", "new", "-d", "-s", "first")
	h.ok("session", "new", "-d", "-s", "second")
	done := h.background("session", "attach", "-t", "first")
	// A terminal with no program on it yet repeats what is typed, so the test asks the server who is attached.
	h.shows("first")
	// The session the terminal attached to ends, and the terminal moves to the other.
	_, err = server.Ask(h.socket, server.Request{Op: server.OpKillSession, Target: "first"})
	require.NoError(t, err)
	h.shows("second")

	_, err = server.Ask(h.socket, server.Request{Op: server.OpUpgrade, Exe: starts})
	require.NoError(t, err)
	var second *server.Server
	select {
	case second = <-next:
	case <-time.After(ttytest.Wait):
		t.Fatal("the server never handed over")
	}
	if !assert.Eventually(t, func() bool {
		resp, err := server.Ask(h.socket, server.Request{Op: server.OpList})
		return err == nil && len(resp.Sessions) == 1 && resp.Sessions[0].Attached == 1
	}, ttytest.Wait, 20*time.Millisecond, "the terminal never attached to the next server") {
		resp, err := server.Ask(h.socket, server.Request{Op: server.OpList})
		ended := "the attach still runs"
		select {
		case out := <-done:
			ended = "the attach ended with: " + out
		default:
		}
		t.Fatalf("the server lists %+v (%v), and %s", resp.Sessions, err, ended)
	}
	h.reading("after-upgrade")
	h.term.Send("\x02d")
	assert.Equal(t, "[detached (from session second)]\n", h.await(done))
	next <- second
}

func TestAnUpgradeKeepsTheSessionsAndTheAttachedTerminal(t *testing.T) {
	h := newHarness(t)
	h.version = "52"
	next := h.replacing("54")
	// A program that starts stands in for the next gmux: the test puts a server of its own in its place.
	starts, err := executable()
	require.NoError(t, err)
	// The harness's binary says it is release 53, so its attach follows a server of another release.

	h.ok("session", "new", "-d", "-s", "live")
	h.ok("pane", "send", "-t", "live", "kept=across; echo before-$kept", "Enter")
	require.Eventually(t, func() bool {
		return strings.Contains(h.ok("pane", "capture", "-t", "live"), "before-across")
	}, ttytest.Wait, 20*time.Millisecond)
	old := h.srv

	// An attach from another release makes the server replace itself first, and then shows the session.
	done := h.background("session", "attach", "-t", "live")
	h.term.Shows("before-across")
	var second *server.Server
	select {
	case second = <-next:
	case <-time.After(ttytest.Wait):
		t.Fatal("the attach of another release never upgraded the server")
	}
	resp, err := server.Ask(h.socket, server.Request{Op: server.OpVersion})
	require.NoError(t, err)
	assert.Equal(t, "54", resp.Output)

	// The same shell answers, on the server that took over.
	if !assert.Eventually(t, func() bool {
		h.term.Send("echo after-$kept\r")
		return strings.Contains(h.term.Text(), "after-across")
	}, ttytest.Wait, 20*time.Millisecond, "the shell did not come across") {
		pane, err := server.Ask(h.socket, server.Request{Op: server.OpCapture, Target: "live"})
		t.Fatalf("the terminal shows:\n%s\nthe pane holds (%v):\n%s", h.term.Text(), err, pane.Output)
	}
	require.NotSame(t, old, second)

	// An upgrade under an attached terminal: the terminal shows its session again by itself.
	_, err = server.Ask(h.socket, server.Request{Op: server.OpUpgrade, Exe: starts})
	require.NoError(t, err)
	var third *server.Server
	select {
	case third = <-next:
	case <-time.After(ttytest.Wait):
		t.Fatal("the server never handed over")
	}
	require.Eventually(t, func() bool {
		resp, err := server.Ask(h.socket, server.Request{Op: server.OpList})
		return err == nil && len(resp.Sessions) == 1 && resp.Sessions[0].Attached == 1
	}, ttytest.Wait, 20*time.Millisecond, "the terminal never attached to the next server")
	h.reading("third-$kept")
	h.term.Shows("third-across")
	h.term.Send("\x02d")
	assert.Equal(t, "[detached (from session live)]\n", h.await(done))
	next <- third

	// A program that does not start is refused, and the server runs on with its sessions.
	_, err = server.Ask(h.socket, server.Request{Op: server.OpUpgrade, Exe: "/nonexistent/gmux"})
	require.ErrorContains(t, err, "does not start")
	assert.Contains(t, h.ok("session", "list"), "live: 1 windows")
}
