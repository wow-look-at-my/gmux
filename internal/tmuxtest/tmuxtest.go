// Package tmuxtest runs tests against real tmux, each on a server of the test's own.
package tmuxtest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Env names extra tmux binaries the tests also drive, separated like PATH.
const Env = "GMUX_TEST_TMUX"

// Wait is how long a test waits for tmux.
const Wait = 15 * time.Second

// Binaries is every tmux a test drives: the one on PATH, then each Env lists.
// A machine with no tmux fails the test.
func Binaries(t testing.TB) []string {
	path, err := exec.LookPath("tmux")
	require.NoError(t, err, "this test drives a real tmux, and none is on PATH")
	bins := []string{path}
	for _, extra := range filepath.SplitList(os.Getenv(Env)) {
		if extra != "" {
			bins = append(bins, extra)
		}
	}
	return bins
}

// Each runs a test once for every tmux, named by its version.
func Each(t *testing.T, test func(t *testing.T, bin string)) {
	for _, bin := range Binaries(t) {
		out, err := exec.Command(bin, "-V").Output()
		require.NoError(t, err, bin)
		t.Run(strings.TrimSpace(string(out)), func(t *testing.T) { test(t, bin) })
	}
}

// Server is the socket of a tmux server of the test's own. The test's end kills whatever server runs there.
type Server struct {
	t      testing.TB
	Bin    string
	Socket string
}

// NewServer picks a socket for a test. Nothing starts until a command does.
func NewServer(t testing.TB, bin string) *Server {
	// A socket path has a small limit, so the directory is short rather than the test's own.
	dir, err := os.MkdirTemp("", "tm")
	require.NoError(t, err)
	s := &Server{t: t, Bin: bin, Socket: filepath.Join(dir, "s")}
	t.Cleanup(func() {
		_, _ = s.Run("kill-server")
		os.RemoveAll(dir)
	})
	return s
}

// On is the tmux server that a test already runs on a socket. The test that started it ends it.
func On(t testing.TB, bin, socket string) *Server { return &Server{t: t, Bin: bin, Socket: socket} }

// Tmux is the command that reaches the server.
func (s *Server) Tmux() []string { return []string{s.Bin, "-S", s.Socket, "-f", "/dev/null"} }

// Environ is the environment with nothing that points tmux at another server.
func Environ() []string {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "TMUX=") && !strings.HasPrefix(entry, "TMUX_PANE=") {
			env = append(env, entry)
		}
	}
	return env
}

// Run runs a tmux command on the server and returns what it printed.
func (s *Server) Run(args ...string) (string, error) {
	cmd := exec.Command(s.Bin, append([]string{"-S", s.Socket}, args...)...)
	cmd.Env = Environ()
	out, err := cmd.Output()
	return string(out), err
}

// Must runs a tmux command that must work.
func (s *Server) Must(args ...string) string {
	s.t.Helper()
	out, err := s.Run(args...)
	require.NoError(s.t, err, "%v", args)
	return out
}

// Watch attaches a client that takes no output to a session, until the test ends. tmux reads a pane on for such a
// client. The output a slower control client does not take then grows old, as it does while somebody on the host
// has the session open.
func (s *Server) Watch(session string) {
	s.t.Helper()
	cmd := exec.Command(s.Bin, "-S", s.Socket, "-C", "attach-session", "-f", "no-output", "-t", "="+session)
	cmd.Env = Environ()
	in, err := cmd.StdinPipe()
	require.NoError(s.t, err)
	require.NoError(s.t, cmd.Start())
	s.t.Cleanup(func() {
		in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	pid := strconv.Itoa(cmd.Process.Pid)
	require.Eventually(s.t, func() bool {
		out, _ := s.Run("list-clients", "-t", "="+session, "-F", "#{client_pid}")
		return slices.Contains(strings.Fields(out), pid)
	}, Wait, 20*time.Millisecond, "a second client attached to the session %s", session)
}

// KillControlClients kills every control-mode client of the server, the way a dropped connection ends one. It
// reports how many it killed.
func (s *Server) KillControlClients() int {
	out, err := s.Run("list-clients", "-F", "#{client_pid} #{client_control_mode}")
	if err != nil {
		return 0
	}
	killed := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var pid, control int
		if n, _ := fmt.Sscan(line, &pid, &control); n == 2 && control == 1 && pid > 0 {
			if syscall.Kill(pid, syscall.SIGKILL) == nil {
				killed++
			}
		}
	}
	return killed
}
