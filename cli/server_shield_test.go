package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/server"
)

// rootRuns puts a root that does nothing in the place of sudo, and returns what it was asked to run. The harness
// made the test serial.
func (h *harness) rootRuns() *[][]string {
	ran := &[][]string{}
	old := asRoot
	asRoot = func(argv ...string) error {
		*ran = append(*ran, argv)
		return nil
	}
	h.t.Cleanup(func() { asRoot = old })
	return ran
}

// TestMain lets the test binary stand in for gmux as the program that runs a server. A test has a server in a
// process of its own.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "server" && os.Args[2] == "run" {
		os.Exit(Execute(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// A server in a process of its own, with a program in a pane. Root sets the score of the server, and the program
// keeps the score of a pane. Where root sets no score, the command fails and says so.
func TestRootMakesTheKillerNeverTakeTheServer(t *testing.T) {
	t.Serial("the command line keeps its flags and its seams in package variables")
	if _, _, ok := pty.Score(); !ok {
		t.Skip("this system keeps no out-of-memory score")
	}
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket, wrote := filepath.Join(dir, "s.sock"), filepath.Join(dir, "score")

	srv := exec.Command(os.Args[0], "server", "run", "--socket", socket, "--no-stats")
	srv.Env = append(os.Environ(), PRsEnv+"=off", "XDG_STATE_HOME="+dir, hosts.FileEnv+"="+filepath.Join(dir, "hosts.json"))
	srv.Stderr = os.Stderr
	require.NoError(t, srv.Start())
	t.Cleanup(func() {
		_ = srv.Process.Kill()
		_, _ = srv.Process.Wait()
	})
	require.Eventually(t, func() bool {
		_, err := server.Ask(socket, server.Request{Op: server.OpVersion})
		return err == nil
	}, ttytest.Wait, 20*time.Millisecond, "the server never answered")

	// The shell waits until its score is set. What it starts then writes the score it took from the shell.
	_, err = server.Ask(socket, server.Request{Op: server.OpNew, Name: "work", Env: os.Environ(), Cols: 80, Rows: 24,
		Command: []string{"/bin/sh", "-c", "sleep 0.3; cat /proc/self/oom_score_adj >" + wrote + "; sleep 600"}})
	require.NoError(t, err)

	// A root that asks nobody for a password: sudo with no terminal to ask on fails at once.
	old := asRoot
	asRoot = func(argv ...string) error {
		if os.Getuid() != 0 {
			argv = append([]string{"sudo", "-n"}, argv...)
		}
		return exec.Command(argv[0], argv[1:]...).Run()
	}
	t.Cleanup(func() { asRoot = old })
	var out, errOut bytes.Buffer
	code := Execute([]string{"-S", socket, "server", "shield"}, &out, &errOut)

	score, err := os.ReadFile(pty.ScoreFile(srv.Process.Pid))
	require.NoError(t, err)
	pane := "300\n"
	if code == 0 {
		assert.Equal(t, "-1000\n", string(score), "the kernel never takes the server")
		assert.Contains(t, out.String(), "never takes the server")
	} else {
		// The runners of the project have a root that sets the score. A machine with none says so and changes nothing.
		require.NotEqual(t, "true", os.Getenv("GITHUB_ACTIONS"), "root set no score here: %s", errOut.String())
		assert.Regexp(t, "root did not set the score|still counts the server", errOut.String())
		assert.NotEqual(t, "-1000\n", string(score))
		now, err := strconv.Atoi(strings.TrimSpace(string(score)))
		require.NoError(t, err)
		pane = strconv.Itoa(min(1000, max(now, 0)+300)) + "\n"
	}
	require.Eventually(t, func() bool {
		data, _ := os.ReadFile(wrote)
		return string(data) == pane
	}, ttytest.Wait, 20*time.Millisecond, "the program of the pane never had the score %q", pane)
}

func TestShieldHasRootSetTheScoreOfTheServer(t *testing.T) {
	h := newHarness(t)
	ran := h.rootRuns()
	h.ok("session", "new", "-d", "-s", "work")

	score, shielded, ok := pty.Score()
	if !ok {
		h.fails("no out-of-memory killer", "server", "shield")
		assert.Empty(t, *ran)
		return
	}
	if shielded {
		assert.Contains(t, h.ok("server", "shield"), "never takes the server")
		assert.Empty(t, *ran, "a server that is never taken needs nothing from root")
		return
	}
	// The root of the test sets nothing, so the command says what the kernel still counts.
	h.fails("still counts the server at "+strconv.Itoa(score), "server", "shield")
	// The server of the harness runs in this process.
	want := "echo -1000 > /proc/" + strconv.Itoa(os.Getpid()) + "/oom_score_adj"
	require.Equal(t, [][]string{{"sh", "-c", want}}, *ran)
}
