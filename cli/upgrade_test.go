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

// The gmux of another host runs the newest gmux this host has. A server that started from an older one comes up to
// it with its sessions, and a server of a newer release stays.
func TestTheGmuxOfAnotherHostBringsAnOlderServerUpToItsRelease(t *testing.T) {
	h := newHarness(t)
	h.version = "52"
	next := h.replacing("53")
	h.ok("session", "new", "-d", "-s", "live")
	h.ok("pane", "send", "-t", "live", "kept=across; echo before-$kept", "Enter")
	require.Eventually(t, func() bool {
		return strings.Contains(h.ok("pane", "capture", "-t", "live"), "before-across")
	}, ttytest.Wait, 20*time.Millisecond)

	// The input of the keeper is at its end, so it leaves once the server answered.
	_, said, _ := h.run("server", "control")
	assert.Empty(t, said)
	var second *server.Server
	select {
	case second = <-next:
	case <-time.After(ttytest.Wait):
		t.Fatal("the keeper of another host never brought the older server up")
	}
	resp, err := server.Ask(h.socket, server.Request{Op: server.OpVersion})
	require.NoError(t, err)
	assert.Equal(t, "53", resp.Output)
	h.ok("pane", "send", "-t", "live", "echo after-$kept", "Enter")
	require.Eventually(t, func() bool {
		return strings.Contains(h.ok("pane", "capture", "-t", "live"), "after-across")
	}, ttytest.Wait, 20*time.Millisecond, "the shell did not come across")

	// A gmux of an older release leaves a newer server as it is.
	h.stamped("51 (older)")
	h.run("server", "control")
	select {
	case srv := <-next:
		next <- srv
		t.Fatal("an older gmux replaced a newer server")
	case <-time.After(300 * time.Millisecond):
	}
	resp, err = server.Ask(h.socket, server.Request{Op: server.OpVersion})
	require.NoError(t, err)
	assert.Equal(t, "53", resp.Output)
	next <- second
}

func TestTheReleaseOfAVersionIsItsNumber(t *testing.T) {
	for version, want := range map[string]int{"309 (a6ddb40)": 309, "54": 54, "0": 0} {
		got, ok := release(version)
		assert.True(t, ok, version)
		assert.Equal(t, want, got, version)
	}
	for _, version := range []string{"", "dev", "(abc) 12"} {
		_, ok := release(version)
		assert.False(t, ok, "%q is no release", version)
	}
}
