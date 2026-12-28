package server

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/tml/input"
)

const wait = 10 * time.Second

// startServer runs a server on a socket of its own. The directory is short, because a socket path has a limit.
func startServer(t *testing.T) (*Server, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "nested", "s.sock")
	srv := New(Options{Socket: path, NoStats: true, NoPRs: true, Mux: mux.Config{Shell: "/bin/sh"}})
	require.NoError(t, srv.Listen())
	go srv.Serve()
	t.Cleanup(srv.Close)
	return srv, path
}

func env() []string { return append(os.Environ(), "PS1=$ ", "ENV=") }

func TestRequestsThatNeedNoTerminal(t *testing.T) {
	_, path := startServer(t)

	resp, err := Ask(path, Request{Op: OpNew, Name: "one", Env: env(), Cols: 90, Rows: 20})
	require.NoError(t, err)
	assert.Equal(t, "one", resp.Session)
	_, err = Ask(path, Request{Op: OpNew, Name: "one"})
	require.ErrorContains(t, err, "already exists")
	_, err = Ask(path, Request{Op: OpNew, Env: env()})
	require.NoError(t, err)

	resp, err = Ask(path, Request{Op: OpList})
	require.NoError(t, err)
	require.Len(t, resp.Sessions, 2)
	assert.Equal(t, SessionLine{Name: "one", Windows: 1, Created: resp.Sessions[0].Created, Cols: 90, Rows: 20}, resp.Sessions[0])
	assert.Equal(t, "server", resp.Sessions[1].Name, "the name of the directory the session starts in")

	_, err = Ask(path, Request{Op: OpSendKeys, Target: "one", Keys: []string{"echo sum-$((20+3))", "Enter"}})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		resp, err := Ask(path, Request{Op: OpCapture, Target: "one"})
		return err == nil && strings.Contains(resp.Output, "sum-23")
	}, wait, 10*time.Millisecond)

	_, err = Ask(path, Request{Op: OpSendKeys, Target: "one", Keys: []string{"Enter"}, Literal: true})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		resp, _ := Ask(path, Request{Op: OpCapture, Target: "one"})
		return strings.Contains(resp.Output, " Enter")
	}, wait, 10*time.Millisecond, "a literal key name is typed as text")

	_, err = Ask(path, Request{Op: OpRename, Target: "one", Name: "renamed"})
	require.NoError(t, err)
	_, err = Ask(path, Request{Op: OpRename, Target: "renamed", Name: "server"})
	require.ErrorContains(t, err, "already exists")
	_, err = Ask(path, Request{Op: OpCapture, Target: "missing"})
	require.ErrorContains(t, err, "no session named")
	_, err = Ask(path, Request{Op: "dance", Target: "server"})
	require.ErrorContains(t, err, "unknown request")

	_, err = Ask(path, Request{Op: OpKillSession, Target: "renamed"})
	require.NoError(t, err)
	resp, err = Ask(path, Request{Op: OpList})
	require.NoError(t, err)
	assert.Len(t, resp.Sessions, 1)
}

func TestKeyNames(t *testing.T) {
	keys := map[string]string{
		"Enter": "enter", "enter": "enter", "Escape": "esc", "Tab": "tab", "BTab": "shift+tab", "Space": "space",
		"BSpace": "backspace", "Up": "up", "PageUp": "pgup", "NPage": "pgdown", "F5": "f5", "DC": "delete",
		"C-c": "ctrl+c", "M-x": "alt+x", "C-M-a": "ctrl+alt+a", "ctrl+c": "ctrl+c", "alt+enter": "alt+enter",
		"S-Up": "shift+up", "C-Left": "ctrl+left",
	}
	for name, want := range keys {
		key, ok := parseKey(name)
		require.True(t, ok, name)
		assert.Equal(t, input.ParseKey(want).Keystroke(), key.Keystroke(), name)
	}
	for _, text := range []string{"a", "ls -la", "hello", "C-", "x-y", "echo", "é", ""} {
		_, ok := parseKey(text)
		assert.False(t, ok, "%q is text", text)
	}
}

func TestASecondServerOnASocketIsRefused(t *testing.T) {
	_, path := startServer(t)
	second := New(Options{Socket: path, NoStats: true, NoPRs: true})
	require.ErrorIs(t, second.Listen(), ErrRunning)
}

func TestASocketNobodyAnswersIsReplaced(t *testing.T) {
	first, path := startServer(t)
	// A server that dies leaves its socket file behind.
	first.ln.SetUnlinkOnClose(false)
	first.Close()
	<-first.Done()
	_, err := os.Stat(path)
	require.NoError(t, err)

	second := New(Options{Socket: path, NoStats: true, NoPRs: true})
	require.NoError(t, second.Listen())
	second.Close()
}

func TestListenReportsADirectoryItCannotMake(t *testing.T) {
	srv := New(Options{Socket: "/proc/nope/s.sock", NoStats: true, NoPRs: true})
	require.ErrorContains(t, srv.Listen(), "cannot create")
}

func TestKillServerEndsEverything(t *testing.T) {
	srv, path := startServer(t)
	_, err := Ask(path, Request{Op: OpNew, Env: env()})
	require.NoError(t, err)
	_, err = Ask(path, Request{Op: OpKillServer})
	require.NoError(t, err)
	select {
	case <-srv.Done():
	case <-time.After(wait):
		t.Fatal("the server outlived its kill")
	}
	_, err = Ask(path, Request{Op: OpList})
	require.ErrorContains(t, err, "no server is running")
	assert.True(t, srv.Mux().Empty())
}

func TestTheServerEndsWithItsLastSession(t *testing.T) {
	srv, path := startServer(t)
	_, err := Ask(path, Request{Op: OpNew, Command: []string{"/bin/sh", "-c", "exit 0"}})
	require.NoError(t, err)
	select {
	case <-srv.Done():
	case <-time.After(wait):
		t.Fatal("the server outlived its last session")
	}
}

func TestAnIdleServerCloses(t *testing.T) {
	srv, _ := startServer(t)
	assert.False(t, srv.idle(), "a server just started is given time")
	srv.mu.Lock()
	srv.lastUsed = time.Now().Add(-2 * idleLimit)
	srv.mu.Unlock()
	assert.True(t, srv.idle())
	select {
	case <-srv.Done():
	case <-time.After(wait):
		t.Fatal("the idle server never closed")
	}
}

func TestAnAttachWithoutATerminalIsRefused(t *testing.T) {
	_, path := startServer(t)
	_, err := Ask(path, Request{Op: OpAttach, Create: true})
	require.ErrorContains(t, err, "hands over the terminal")
}

func TestSocketPath(t *testing.T) {
	t.Serial("the test sets the environment and runtimeDirBase of the process")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/7")
	t.Setenv(SocketEnv, "")
	assert.Equal(t, "/explicit.sock", SocketPath("/explicit.sock", "name"))
	assert.Equal(t, "/run/user/7/gmux/default.sock", SocketPath("", ""))
	assert.Equal(t, "/run/user/7/gmux/work.sock", SocketPath("", "work"))
	t.Setenv(SocketEnv, "/from/env.sock")
	assert.Equal(t, "/from/env.sock", SocketPath("", ""))
	assert.Equal(t, "/run/user/7/gmux/work.sock", SocketPath("", "work"), "a name asks for the default directory")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv(SocketEnv, "")
	orig := runtimeDirBase
	t.Cleanup(func() { runtimeDirBase = orig })
	base := t.TempDir()
	runtimeDirBase = base
	assert.Contains(t, SocketPath("", ""), "gmux-")
	uidDir := filepath.Join(base, strconv.Itoa(os.Getuid()))
	require.NoError(t, os.Mkdir(uidDir, 0o700))
	assert.Equal(t, filepath.Join(uidDir, "gmux", "default.sock"), SocketPath("", ""))
}

func TestTheShieldCommandIsTheServersOwnProgramOnItsOwnSocket(t *testing.T) {
	srv := New(Options{Socket: "/the/socket", NoStats: true, NoPRs: true})
	command := srv.shield()
	if _, passed, ok := pty.Score(); !ok || passed && pty.Stand(os.Getpid()).Free() {
		assert.Nil(t, command, "a server nothing ends, or one with no such killer, needs no command")
		return
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	require.Len(t, command, 6)
	assert.Equal(t, []string{"/bin/sh", "-c"}, command[:2])
	assert.Contains(t, command[2], `"$1" -S "$2" server shield`)
	assert.Equal(t, []string{exe, "/the/socket"}, command[4:])
}

// Consider a gmux on another host. That gmux reads where this server stands in the answer to a format: the
// risk, and the shell line that ends it on this host. A server with no risk leaves both empty.
func TestTheServerSaysWhereItStandsToAGmuxOnAnotherHost(t *testing.T) {
	t.Serial("the test replaces stand, the package variable every server of this process reads")
	if _, _, ok := pty.Score(); !ok {
		t.Skip("nothing ends a server on this system")
	}
	old := stand
	t.Cleanup(func() { stand = old })
	srv := New(Options{Socket: "/the/sock'et", NoStats: true, NoPRs: true})

	stand = func() pty.Standing { return pty.Standing{Group: "/"} }
	vars := srv.standing(map[string]string{"version": "gmux"})
	assert.Equal(t, map[string]string{"version": "gmux", hosts.ServerVar: srv.id}, vars, "a server nothing ends with its group says nothing")

	risk := "systemd-oomd can end the control group /app.slice/term.scope whole, and gmux with it"
	stand = func() pty.Standing { return pty.Standing{Group: "/app.slice/term.scope", Risk: risk} }
	vars = srv.standing(map[string]string{"version": "gmux"})
	assert.Equal(t, risk, vars[riskVar])
	exe, err := os.Executable()
	require.NoError(t, err)
	assert.Equal(t, "set -- "+word(exe)+` '/the/sock'\''et'; `+shieldLine, vars[shieldVar], "the line names the gmux and the socket of this host")
	assert.Equal(t, risk, srv.risk())
}

func TestLookupReadsAnEnvironmentList(t *testing.T) {
	get := lookup([]string{"TERM=xterm", "COLORTERM=truecolor", "EMPTY="})
	assert.Equal(t, "xterm", get("TERM"))
	assert.Equal(t, "truecolor", get("COLORTERM"))
	assert.Equal(t, "", get("EMPTY"))
	assert.Equal(t, "", get("MISSING"))
	assert.Equal(t, "xterm", lookup([]string{"TERM=linux", "TERM=xterm"})("TERM"),
		"the last entry of a name stands, as for a program started with the list")
}
