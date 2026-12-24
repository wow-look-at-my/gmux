package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/client"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/server"
	"github.com/wow-look-at-my/go-tmux/terminfo"
	"github.com/wow-look-at-my/go-tmux/ui"
	"github.com/wow-look-at-my/tml/input"
	"github.com/wow-look-at-my/tml/term"
)

// harness runs the command line against a server in this process.
type harness struct {
	t      *testing.T
	socket string
	srv    *server.Server
	term   *ttytest.Screen
	// exec stands in for the exec of an upgrade, and version is the release the server says it is.
	exec    func(argv, env []string) error
	version string
	// startErr makes starting the server fail.
	startErr error
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	t.Serial("the command line keeps its flags and its seams in package variables")
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	h := &harness{t: t, socket: filepath.Join(dir, "s.sock"), term: ttytest.Open(t, 100, 24)}

	oldVersion := Version
	Version = "53 (test-commit)"
	t.Cleanup(func() { Version = oldVersion })
	// A test writes nothing into the terminfo database of the host it runs on.
	oldInstall := installEntry
	installEntry = func() (string, error) { return "", errors.New("a test installs no entry") }
	t.Cleanup(func() { installEntry = oldInstall })
	oldStart, oldTerminal, oldNest, oldPS1 := start, terminal, os.Getenv(client.NestEnv), os.Getenv("PS1")
	// An upgrade names this program, and the test binary is no gmux: a program that starts stands in for it.
	oldExecutable := executable
	executable = func() (string, error) { return exec.LookPath("true") }
	t.Cleanup(func() { executable = oldExecutable })
	os.Unsetenv(client.NestEnv)
	os.Setenv("PS1", "$ ")
	start = func(socket string) error {
		if h.startErr != nil {
			return h.startErr
		}
		if h.srv != nil {
			return nil
		}
		h.srv = server.New(server.Options{
			Socket: socket, NoStats: true, NoPRs: true, Mux: mux.Config{Shell: "/bin/sh"}, Exec: h.exec, Version: h.version,
		})
		if err := h.srv.Listen(); err != nil {
			return err
		}
		go h.srv.Serve()
		return nil
	}
	terminal = func() client.Terminal { return client.Terminal{In: h.term.TTY, Out: h.term.TTY} }
	t.Cleanup(func() {
		start, terminal = oldStart, oldTerminal
		os.Setenv(client.NestEnv, oldNest)
		os.Setenv("PS1", oldPS1)
		if h.srv != nil {
			h.srv.Close()
		}
		os.RemoveAll(dir)
	})
	return h
}

// unstamped makes the binary one that no release build filled. The harness already made the test serial.
func (h *harness) unstamped() { Version = "" }

// stamped makes the binary one of a release. The harness already made the test serial.
func (h *harness) stamped(version string) { Version = version }

// run executes one command line and returns what it printed.
func (h *harness) run(args ...string) (stdout, stderr string, code int) {
	var out, errOut bytes.Buffer
	code = Execute(append([]string{"-S", h.socket}, args...), &out, &errOut)
	return out.String(), errOut.String(), code
}

func (h *harness) ok(args ...string) string {
	h.t.Helper()
	stdout, stderr, code := h.run(args...)
	require.Zero(h.t, code, "gmux %s: %s", strings.Join(args, " "), stderr)
	return stdout
}

func (h *harness) fails(want string, args ...string) {
	h.t.Helper()
	_, stderr, code := h.run(args...)
	require.Equal(h.t, 1, code)
	require.Contains(h.t, stderr, want)
}

// background runs a command line that attaches, and returns where its output arrives when it ends.
func (h *harness) background(args ...string) chan string {
	done := make(chan string, 1)
	go func() {
		stdout, stderr, _ := h.run(args...)
		done <- stdout + stderr
	}()
	return done
}

func (h *harness) await(done chan string) string {
	h.t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(ttytest.Wait):
		h.t.Fatal("the command never returned")
		return ""
	}
}

// reading waits until the pane answers what it is told to print.
func (h *harness) reading(probe string) {
	h.t.Helper()
	require.Eventually(h.t, func() bool {
		h.term.Send("echo " + probe + "\r")
		return strings.Contains(h.term.Text(), probe)
	}, ttytest.Wait, 20*time.Millisecond, "the pane never showed %q", probe)
}

func TestCommandsThatNeedNoTerminal(t *testing.T) {
	h := newHarness(t)
	h.fails("no server is running", "session", "ls")
	h.fails("no server is running", "server", "kill")

	h.ok("session", "new", "-d", "-s", "work", "-c", t.TempDir())
	h.ok("session", "new", "-d")
	h.fails("already exists", "session", "new", "-d", "-s", "work")

	listing := h.ok("session", "list")
	lines := strings.Split(strings.TrimSpace(listing), "\n")
	require.Len(t, lines, 2)
	assert.Regexp(t, `^work: 1 windows \(created .+\) \[\d+x\d+\]$`, lines[0])
	assert.True(t, strings.HasPrefix(lines[1], "cli: 1 windows"), "a session with no name takes its directory's: %s", lines[1])

	h.ok("pane", "send", "-t", "work", "echo cli-$((3+4))", "Enter")
	require.Eventually(t, func() bool {
		return strings.Contains(h.ok("pane", "capture", "-p", "-t", "work"), "cli-7")
	}, ttytest.Wait, 20*time.Millisecond)
	h.ok("pane", "send", "-l", "-t", "work", "Enter")
	require.Eventually(t, func() bool {
		return strings.Contains(h.ok("pane", "capture", "-t", "work"), " Enter")
	}, ttytest.Wait, 20*time.Millisecond)

	h.ok("session", "rename", "-t", "work", "job")
	h.fails("no session named", "pane", "capture", "-t", "work")
	h.ok("session", "kill", "-t", "job")
	listing = h.ok("session", "list")
	assert.NotContains(t, listing, "job")
	assert.Equal(t, listing, h.ok("session", "ls"), "ls is another name of list")

	h.ok("server", "kill")
	select {
	case <-h.srv.Done():
	case <-time.After(ttytest.Wait):
		t.Fatal("the server outlived its kill")
	}
}

func TestAttachingCommands(t *testing.T) {
	h := newHarness(t)
	h.fails("no server is running", "session", "attach")

	done := h.background("session", "new", "-s", "live")
	h.term.Shows(" local ")
	h.reading("here")
	h.term.Send("\x02d")
	assert.Equal(t, "[detached (from session live)]\n", h.await(done))
	assert.Contains(t, h.ok("session", "list"), "live: 1 windows")

	done = h.background("session", "attach", "-t", "live")
	// The command line is one at a time, so the listing is asked of the server directly while the attach runs. The
	// test's terminal reads behind the program, so it can still show the last attach's frame: the count is awaited.
	require.Eventually(t, func() bool {
		resp, err := server.Ask(h.socket, server.Request{Op: server.OpList})
		return err == nil && len(resp.Sessions) == 1 && resp.Sessions[0].Attached == 1
	}, ttytest.Wait, 20*time.Millisecond, "the server never counted the attached client")
	// The attach draws what the screen already shows, so the pane must answer before a key goes to it.
	h.reading("ready")
	h.term.Send("\x02d")
	assert.Contains(t, h.await(done), "detached")

	// With -A, a session that exists is joined and not made again.
	done = h.background("session", "new", "-A", "-s", "live")
	h.reading("joined")
	h.term.Send("exit\r")
	assert.Equal(t, "[exited]\n", h.await(done))
}

func TestNoCommandStartsASessionAndAttaches(t *testing.T) {
	h := newHarness(t)
	done := h.background()
	h.term.Shows(" local ")
	h.srv.Close()
	assert.Equal(t, "[server exited]\n", h.await(done))
}

func TestAnAttachFromInsideASessionIsRefused(t *testing.T) {
	h := newHarness(t)
	os.Setenv(client.NestEnv, "/some/socket")
	h.fails("already inside a gmux session", "session", "attach")
	h.fails("already inside a gmux session", "session", "new")
	h.fails("already inside a gmux session")
	// A session nobody attaches to can still be started from inside one.
	h.ok("session", "new", "-d")
}

func TestTheServerCommandServesUntilKilled(t *testing.T) {
	h := newHarness(t)
	done := h.background("server", "run", "--socket", h.socket, "--no-stats")
	require.Eventually(t, func() bool {
		_, err := server.Ask(h.socket, server.Request{Op: server.OpList})
		return err == nil
	}, ttytest.Wait, 10*time.Millisecond)

	// A second server on the socket has nothing to do, and says so by ending cleanly.
	_, _, code := h.run("server", "run", "--no-stats")
	assert.Zero(t, code)

	h.ok("server", "kill")
	assert.Contains(t, h.await(done), "listening on "+h.socket)
}

func TestTheServerCommandReportsASocketItCannotTake(t *testing.T) {
	h := newHarness(t)
	h.fails("cannot create", "server", "run", "--socket", "/proc/nope/s.sock", "--no-stats")
}

func TestVersionAndUsage(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, "gmux version 53 (test-commit)\n", h.ok("--version"))
	assert.Equal(t, "gmux version 53 (test-commit)\n", h.ok("version"))
	h.fails("unknown command", "dance")
	h.fails("requires at least 1 arg", "pane", "send")
}

func TestABuildWithNoReleaseHasNoVersion(t *testing.T) {
	h := newHarness(t)
	h.unstamped()
	stdout, stderr, code := h.run("version")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "not built for a release")
}

func TestTheGroupsHoldTheCommands(t *testing.T) {
	h := newHarness(t)
	help := h.ok("--help")
	for _, name := range []string{"session", "server", "pane", "version"} {
		assert.Regexp(t, `(?m)^  `+name+` `, help)
	}
	for group, names := range map[string][]string{
		"session": {"new", "attach", "rename", "kill", "list"},
		"server":  {"kill"},
		"pane":    {"send", "capture"},
	} {
		// A group with no command after it prints its help.
		help := h.ok(group)
		for _, name := range names {
			assert.Regexp(t, `(?m)^  `+name+` `, help, "gmux %s", group)
		}
		h.fails(`unknown command "dance" for "gmux `+group+`"`, group, "dance")
	}
	assert.NotContains(t, h.ok("server", "--help"), "  run ")

	// The names the commands had before the groups are gone.
	for _, old := range []string{"new-session", "attach-session", "rename-session", "kill-session", "list-sessions",
		"kill-server", "send-keys", "capture-pane", "new", "attach", "ls"} {
		h.fails("unknown command", old)
	}
}

func TestThePanesTermIsOneEveryHostHas(t *testing.T) {
	t.Serial("the test replaces the seam that builds the terminfo entry")
	newHarness(t)
	var logged []string
	logf := func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }

	term, entries := paneTerm(logf)
	assert.Equal(t, mux.DefaultTerm, term)
	assert.Equal(t, mux.DefaultTerm, terminfo.Name, "the entry gmux adds to is the one a pane names")
	assert.Empty(t, entries)
	require.Len(t, logged, 1, "a host whose entry gmux could not add to is told why")
	assert.Contains(t, logged[0], "panes read the xterm-256color entry of this host as it is, because gmux could not add to it: a test installs no entry")

	installEntry = func() (string, error) { return "/the/richer/entry", nil }
	term, entries = paneTerm(logf)
	assert.Equal(t, "xterm-256color", term, "the name stays the one a host gmux only reaches has too")
	assert.Equal(t, "/the/richer/entry", entries)
	assert.Len(t, logged, 1)

	t.Setenv(TermEnv, "screen-256color")
	installEntry = func() (string, error) { panic("a TERM the user set builds nothing") }
	term, entries = paneTerm(logf)
	assert.Equal(t, "screen-256color", term)
	assert.Empty(t, entries)
}

func TestTheIdleTimeOfAClientComesFromTheEnvironment(t *testing.T) {
	t.Serial("the test sets IdleEnv, which every client of this package reads as its idle time")
	t.Setenv(IdleEnv, "")
	idle, err := idleTime()
	require.NoError(t, err)
	assert.Equal(t, mux.DefaultIdle, idle)

	t.Setenv(IdleEnv, "30s")
	idle, err = idleTime()
	require.NoError(t, err)
	assert.Equal(t, 30*time.Second, idle)

	t.Setenv(IdleEnv, "0")
	idle, err = idleTime()
	require.NoError(t, err)
	assert.Zero(t, idle, "zero lets every client size the session")

	for _, bad := range []string{"soon", "-1m"} {
		t.Setenv(IdleEnv, bad)
		_, err = idleTime()
		assert.ErrorContains(t, err, "GMUX_IDLE=")
	}
}

func TestGhosttyConfigPrintsTheBindingsTheClientReads(t *testing.T) {
	h := newHarness(t)
	assert.Regexp(t, `(?m)^  config `, h.ok("ghostty"))
	out := h.ok("ghostty", "config")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	assert.True(t, strings.HasPrefix(lines[0], "# gmux:"))
	for _, want := range []string{
		"# new window\nkeybind = super+t=csi:116;9u\n",
		"# split down\nkeybind = shift+super+d=csi:100;10u\n",
		"keybind = alt+super+left=csi:1;11D\n",
		"keybind = shift+super+enter=csi:13;10u\n",
		"keybind = ctrl+super+equal=csi:61;13u\n",
		"keybind = super+[=csi:91;9u\n",
		"keybind = super+9=csi:57;9u\n",
	} {
		assert.Contains(t, out, want)
	}
	assert.NotContains(t, out, "meta", "the key has the name Ghostty gives it")
	assert.NotContains(t, out, "\x1b")
	assert.Equal(t, len(ui.DirectKeys()), strings.Count(out, "keybind = "))

	// Every sequence the command prints is one the client reads back as the key it names.
	for _, key := range ui.DirectKeys() {
		var decoder term.Decoder
		values := decoder.Feed([]byte(key.Sequence))
		require.Len(t, values, 1, key.Key)
		assert.Equal(t, key.Key, values[0].(input.Key).Keystroke())
	}
}

func TestStartingTheServerFailsLoudly(t *testing.T) {
	h := newHarness(t)
	h.startErr = assert.AnError
	h.fails(assert.AnError.Error(), "session", "new", "-d")
	h.fails(assert.AnError.Error(), "session", "new")
}
