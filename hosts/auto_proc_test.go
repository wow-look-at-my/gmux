package hosts

import (
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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
		_, _ = tmux("-L", keeperSocket, "kill-server")
		os.RemoveAll(dir)
	})
	out, err := tmux("-f", "/dev/null", "new-session", "-d", "-s", "work")
	require.NoError(t, err, "%s", out)
	out, err = tmux("-L", keeperSocket, "-f", "/dev/null", "new-session", "-d", "-s", "other")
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
	assert.Contains(t, line(t, path, dir, (&host{cfg: cfg, mirror: &mirrorTarget{target: "work"}}).Command()), "%begin",
		"the mirror speaks control mode with the server")

	line(t, path, dir, (&host{m: &Manager{o: Options{Owner: "one"}}, cfg: cfg}).Command())
	anchor, err := tmux("-L", keeperSocket, "list-panes", "-t", "=gmux", "-F", "#{pane_start_command}")
	require.NoError(t, err, "the keeper made its session: %s", anchor)
	assert.Contains(t, anchor, program+" wait-for gmux-anchor")
	names, err = m.Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"work"}, names, "gmux's own session is not a user's")

	require.NoError(t, unanchor(cfg, "", sessionsWait))
	out, err := tmux("-L", keeperSocket, "has-session", "-t", "=gmux")
	require.Error(t, err, "the session with only its anchor window is gone: %s", out)
	_, err = tmux("has-session", "-t", "=work")
	require.NoError(t, err)
}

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
			_, _ = tmux("-L", keeperSocket, "kill-server")
		})
		served(t, dir, "/exe", tmux)
	})
}

func TestASessionAnEarlierKeeperLeftOnTheDefaultSocketStaysThere(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		dir, tmux := defaultServer(t, bin)
		out, err := tmux("new-session", "-d", "-s", "gmux", "-n", "kept")
		require.NoError(t, err, "%s", out)
		path, _ := farPath(t, nil)
		require.NoError(t, os.Symlink(bin, filepath.Join(path, "tmux")))

		cfg := Host{Name: "far", Kind: "local"}
		line(t, path, dir, (&host{m: &Manager{o: Options{Owner: "one"}}, cfg: cfg}).Command())
		out, err = tmux("-L", keeperSocket, "has-session", "-t", "=gmux")
		require.Error(t, err, "the keeper made no second session: %s", out)
		windows := line(t, path, dir, autoWindows("gmux", "one"))
		assert.Equal(t, 1, strings.Count(windows, "\n"), "the keeper took the session it had: %q", windows)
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
	socket := filepath.Join(dir, "s.sock")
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
