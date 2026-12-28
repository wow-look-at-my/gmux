package hosts

import (
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
)

// notTmux is a tmux on the PATH that cannot speak to the server.
const notTmux = `echo "server exited unexpectedly" >&2; exit 1`

// defaultServer starts a tmux server on its default socket in a directory of the test. That defaultServer is with
// the session work, and one on the socket of gmux. It returns the directory, and runs a command of that server.
func defaultServer(t *testing.T, bin string) (dir string, tmux func(args ...string) (string, error)) {
	t.Helper()
	// A socket path has a small limit, so the directory is short.
	dir, err := os.MkdirTemp("", "tm")
	require.NoError(t, err)
	tmux = func(args ...string) (string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(tmuxtest.Environ(), "TMUX_TMPDIR="+dir)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	t.Cleanup(func() {
		_, _ = tmux("kill-server")
		_, _ = tmux("-L", ownSocket, "kill-server")
		_, _ = tmux("-L", sharedSocket, "kill-server")
		os.RemoveAll(dir)
	})
	out, err := tmux("-f", "/dev/null", "new-session", "-d", "-s", "work")
	require.NoError(t, err, "%s", out)
	out, err = tmux("-L", sharedSocket, "-f", "/dev/null", "new-session", "-d", "-s", "other")
	require.NoError(t, err, "%s", out)
	return dir, tmux
}

// line runs a shell line of a host with nothing to read, and returns what it wrote.
func line(t *testing.T, path, tmpdir string, argv []string) string {
	t.Helper()
	outsideBinDirs(t)
	cmd := exec.Command(filepath.Join(path, argv[0]), argv[1:]...)
	cmd.Env = []string{
		"PATH=" + path,
		"HOME=" + t.TempDir(),
		"TMUX_TMPDIR=" + tmpdir,
		"XDG_RUNTIME_DIR=" + t.TempDir(),
		"TMPDIR=" + t.TempDir(),
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	return string(out)
}

// served checks that every command of a host reaches the server of its socket, though the tmux on the
// PATH cannot. program is in the command of the anchor window.
func served(t *testing.T, dir, program string, tmux func(args ...string) (string, error)) {
	t.Helper()
	if _, err := os.Stat("/proc/net/unix"); err != nil {
		t.Skip("only Linux names the program of a socket, and this machine has no /proc/net/unix")
	}
	path, _ := farPath(t, map[string]string{"tmux": notTmux})
	m := autoManager(t, path)
	t.Setenv("TMUX_TMPDIR", dir)

	names, err := m.Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"work"}, names)
	require.NoError(t, m.Connect("far"))

	cfg := Host{Name: "far", Kind: "local"}
	assert.Contains(t, line(t, path, dir, (&host{m: &Manager{}, cfg: cfg, mirror: &mirrorTarget{target: "work"}}).Command()), "%begin",
		"the mirror speaks control mode with the server")

	line(t, path, dir, (&host{m: &Manager{o: Options{Owner: "one"}}, cfg: cfg}).Command())
	anchor, err := tmux("-L", ownSocket, "list-panes", "-a", "-F", "#{pane_start_command}")
	require.NoError(t, err, "the keeper made its session: %s", anchor)
	assert.Contains(t, anchor, program+" wait-for gmux-anchor")
	marks, err := tmux("-L", ownSocket, "list-windows", "-a", "-F", "#{session_id} #{@gmux_keeper} #{@gmux_internal}")
	require.NoError(t, err, "%s", marks)
	id, said, _ := strings.Cut(marks, " ")
	assert.Equal(t, "one 1", said, "the session says whose it is, and its window that it is gmux's own")
	names, err = m.Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"work"}, names, "gmux's own session is not a user's")

	// A second keeper finds the session by its mark, and makes no other.
	line(t, path, dir, (&host{m: &Manager{o: Options{Owner: "one"}}, cfg: cfg}).Command())
	again, err := tmux("-L", ownSocket, "list-sessions", "-F", "#{session_id}")
	require.NoError(t, err)
	assert.Equal(t, id, again)

	require.NoError(t, unanchor(cfg, "two", id, sessionsWait))
	_, err = tmux("-L", ownSocket, "has-session", "-t", id)
	require.NoError(t, err, "a server takes no session of another server away")
	require.NoError(t, unanchor(cfg, "one", id, sessionsWait))
	out, err := tmux("-L", ownSocket, "has-session", "-t", id)
	require.Error(t, err, "the session with only its anchor window is gone: %s", out)
	_, err = tmux("has-session", "-t", "=work")
	require.NoError(t, err)
}

// ownSocket is the socket of the session of the server one.
const ownSocket = keeperPrefix + "one"

func TestAHostNobodyDescribedSpeaksWithTheProgramOfItsRunningServer(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		real, err := filepath.EvalSymlinks(bin)
		require.NoError(t, err)
		dir, tmux := defaultServer(t, bin)
		served(t, dir, real, tmux)
	})
}

func TestAHostNobodyDescribedSpeaksWithAServerWhoseFileIsGone(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		gone := filepath.Join(t.TempDir(), "tmux")
		from, err := os.Open(bin)
		require.NoError(t, err)
		defer from.Close()
		to, err := os.OpenFile(gone, os.O_CREATE|os.O_WRONLY, 0o700)
		require.NoError(t, err)
		_, err = io.Copy(to, from)
		require.NoError(t, err)
		require.NoError(t, to.Close())

		dir, _ := defaultServer(t, gone)
		require.NoError(t, os.Remove(gone))
		// The file of the server is gone, so the test asks through the tmux it was copied from.
		tmux := func(args ...string) (string, error) {
			cmd := exec.Command(bin, args...)
			cmd.Env = append(tmuxtest.Environ(), "TMUX_TMPDIR="+dir)
			out, err := cmd.CombinedOutput()
			return strings.TrimSpace(string(out)), err
		}
		t.Cleanup(func() {
			_, _ = tmux("kill-server")
			_, _ = tmux("-L", ownSocket, "kill-server")
			_, _ = tmux("-L", sharedSocket, "kill-server")
		})
		served(t, dir, "/exe", tmux)
	})
}

// A session of the user's on the user's socket is never the keeper's,
// whatever its name and its windows. Here it has the name and the anchor
// window that a gmux before this gave its own session, and a window of the
// server.
func TestASessionOfTheUsersIsNeverTheKeepers(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		dir, tmux := defaultServer(t, bin)
		out, err := tmux("new-session", "-d", "-s", "gmux", "-n", "gmux", bin, "wait-for", "gmux-anchor")
		require.NoError(t, err, "%s", out)
		out, err = tmux("new-window", "-d", "-t", "=gmux:", "-n", "tmux", "cat")
		require.NoError(t, err, "%s", out)
		out, err = tmux("set-option", "-w", "-t", "=gmux:tmux", "@gmux", "one/abc")
		require.NoError(t, err, "%s", out)
		before, err := tmux("list-windows", "-a", "-F", "#{session_name} #{window_id} #{pane_pid}")
		require.NoError(t, err)
		path, _ := farPath(t, nil)
		require.NoError(t, os.Symlink(bin, filepath.Join(path, "tmux")))

		cfg := Host{Name: "far", Kind: "local"}
		line(t, path, dir, (&host{m: &Manager{o: Options{Owner: "one"}}, cfg: cfg}).Command())
		after, err := tmux("list-windows", "-a", "-F", "#{session_name} #{window_id} #{pane_pid}")
		require.NoError(t, err)
		assert.Equal(t, before, after, "the keeper changed nothing on the user's socket")
		marked, err := tmux("-L", ownSocket, "list-sessions", "-F", "#{@gmux_keeper}")
		require.NoError(t, err, "the keeper made a session on its own socket: %s", marked)
		assert.Equal(t, "one", marked)

		m := autoManager(t, path)
		t.Setenv("TMUX_TMPDIR", dir)
		names, err := m.Sessions("far")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"work", "gmux"}, names, "a session named gmux is the user's, and is listed")

		// A pane of this server holds the program of that window, so the keeper goes where the program is.
		keeper := autoKeeper("gmux", "one", 0, []string{"abc"}, true, false)
		line(t, path, dir, keeper)
		clients, err := tmux("list-clients", "-F", "#{client_control_mode}")
		require.NoError(t, err)
		assert.Empty(t, clients, "the keeper that had nothing to read is gone again")
		still, err := tmux("list-windows", "-a", "-F", "#{session_name} #{window_id} #{pane_pid}")
		require.NoError(t, err)
		assert.Equal(t, before, still)
	})
}

// A socket file that no server listens on is no server. A line asks the tmux of the socket, and goes on.
func TestASocketFileWithNoServerHoldsNothing(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		dir, tmux := defaultServer(t, bin)
		stale := filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()), ownSocket)
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
		require.NoError(t, err)
		ln.SetUnlinkOnClose(false)
		require.NoError(t, ln.Close())
		require.FileExists(t, stale)
		path, _ := farPath(t, nil)
		require.NoError(t, os.Symlink(bin, filepath.Join(path, "tmux")))

		assert.Empty(t, strings.TrimSpace(line(t, path, dir, autoWindows("one"))), "a socket nobody listens on holds no window")
		line(t, path, dir, (&host{m: &Manager{o: Options{Owner: "one"}}, cfg: Host{Name: "far", Kind: "local"}}).Command())
		marked, err := tmux("-L", ownSocket, "list-sessions", "-F", "#{@gmux_keeper}")
		require.NoError(t, err, "the keeper started its tmux where the socket file was: %s", marked)
		assert.Equal(t, "one", marked)
		sessions, err := tmux("list-sessions", "-F", "#{session_name}")
		require.NoError(t, err)
		assert.Equal(t, "work", sessions, "the tmux of the user has the sessions it had")
	})
}

// A program that a loader runs has the loader as its executable. The loader starts no program from the word
// --help, so the program of a socket is the file the process was started as.
func TestTheProgramOfASocketIsTheFileItsProcessWasStartedAs(t *testing.T) {
	if _, err := os.Stat("/proc/net/unix"); err != nil {
		t.Skip("only Linux names the program of a socket, and this machine has no /proc/net/unix")
	}
	dir, err := os.MkdirTemp("", "sb")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(dir, link))
	// One socket has its own path, and the other was made through a link.
	for _, socket := range []string{filepath.Join(dir, "s.sock"), filepath.Join(link, "l.sock")} {
		socketNamesUs(t, socket)
	}
}

// socketNamesUs listens on a socket and checks that this process is found by it.
func socketNamesUs(t *testing.T, socket string) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })

	out, err := exec.Command("/bin/sh", "-c", sockBin+`sockbin "$1"`, "sh", socket).CombinedOutput()
	require.NoError(t, err, "%s", out)
	program := string(out)
	assert.NotContains(t, program, "/proc/", "a process is no file to start: its executable can be a loader")
	info, err := os.Stat(program)
	require.NoError(t, err, "the program of the socket is a file: %q", program)
	assert.True(t, info.Mode().IsRegular())

	// This test is the process that listens, so the program is the one this test runs as.
	cmdline, err := os.ReadFile("/proc/self/cmdline")
	require.NoError(t, err)
	started, _, _ := strings.Cut(string(cmdline), "\x00")
	link, _ := os.Readlink("/proc/self/exe")
	assert.Contains(t, []string{started, link}, program)
}
