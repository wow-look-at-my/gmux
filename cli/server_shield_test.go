package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"os/user"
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

// helperEnv names the helper of root for a test binary that stands in for gmux.
const helperEnv = "GMUX_TEST_SHIELD_HELPER"

// gmuxEnv is set for a test binary that stands in for gmux with every command, where no gmux is built yet.
const gmuxEnv = "GMUX_TEST_AS_GMUX"

// rootEnv is "none" for a test binary that stands in for a gmux with no root to ask, on a machine where it is root.
const rootEnv = "GMUX_TEST_ROOT"

// TestMain lets the test binary stand in for gmux as the program that runs a server. A test has a server in a
// process of its own.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--help" {
		// A server checks that the program it upgrades to starts.
		os.Exit(0)
	}
	if len(os.Args) > 2 && os.Args[1] == "server" && os.Args[2] == "run" || os.Getenv(gmuxEnv) != "" {
		if helper := os.Getenv(helperEnv); helper != "" {
			shieldHelper = helper
		}
		if os.Getenv(rootEnv) == "none" {
			asRoot = func(bool, ...string) error { return errors.New("this server has no root to ask") }
		}
		os.Exit(Execute(os.Args[1:], os.Stdout, os.Stderr))
	}
	// No test asks root for anything but the ones that put a root of their own in the place of sudo.
	os.Setenv(ShieldEnv, "off")
	os.Exit(m.Run())
}

// helperIn puts the helper and the sudo rule in a directory of the test. It returns both paths.
func helperIn(t *testing.T, dir string) (helper, rule string) {
	oldHelper, oldRule := shieldHelper, shieldRule
	shieldHelper, shieldRule = filepath.Join(dir, "libexec", "gmux-shield"), filepath.Join(dir, "sudoers.d", "gmux-shield")
	t.Cleanup(func() { shieldHelper, shieldRule = oldHelper, oldRule })
	return shieldHelper, shieldRule
}

// rootCall is one command root was asked to run, and whether sudo could ask for a password.
type rootCall struct {
	ask  bool
	argv []string
}

// rootWrites puts a root in the place of sudo that installs the helper where the test keeps it and sets no score.
// It returns what root was asked to run.
func rootWrites(t *testing.T) *[]rootCall {
	ran := &[]rootCall{}
	old := asRoot
	asRoot = func(ask bool, argv ...string) error {
		*ran = append(*ran, rootCall{ask, argv})
		if len(argv) > 6 && argv[0] == "sh" && argv[4] == shieldHelper {
			if err := os.MkdirAll(filepath.Dir(shieldHelper), 0o755); err != nil {
				return err
			}
			return os.WriteFile(shieldHelper, []byte(argv[6]), 0o755)
		}
		return nil
	}
	t.Cleanup(func() { asRoot = old })
	return ran
}

// rootNeverAsks puts a root in the place of sudo that asks nobody for a password: sudo with no password to hand
// fails at once.
func rootNeverAsks(t *testing.T) {
	old := asRoot
	asRoot = func(_ bool, argv ...string) error {
		if os.Getuid() != 0 {
			argv = append([]string{"sudo", "-n"}, argv...)
		}
		return exec.Command(argv[0], argv[1:]...).Run()
	}
	t.Cleanup(func() { asRoot = old })
}

func TestShieldInstallsTheHelperOfRootAndHasItShieldTheServer(t *testing.T) {
	h := newHarness(t)
	helper, rule := helperIn(t, t.TempDir())
	ran := rootWrites(t)
	h.ok("session", "new", "-d", "-s", "work")

	score, passed, ok := pty.Score()
	if !ok {
		h.fails("no out-of-memory killer", "server", "shield")
		assert.Empty(t, *ran)
		return
	}
	who, err := user.Current()
	require.NoError(t, err)
	// The server of the harness runs in this process, and the shell of its pane descends from it.
	pid := strconv.Itoa(os.Getpid())
	safe := shielded(os.Getpid(), score)
	// The root of the test shields nothing, so the command says what still stands.
	stands := "still in the control group " + pty.Stand(os.Getpid()).Group
	if !passed {
		stands = "still counts the server at " + strconv.Itoa(score)
	}
	shields := func(call rootCall) {
		assert.True(t, call.ask)
		require.Greater(t, len(call.argv), 2, "the helper is given the server and the programs of its panes")
		assert.Equal(t, []string{helper, pid}, call.argv[:2], "the server is the first process the helper is given")
	}
	if safe {
		assert.Contains(t, h.ok("server", "shield"), "every server you start from now on shields itself")
		require.Len(t, *ran, 1, "a server that nothing ends needs only the helper")
	} else {
		h.fails(stands, "server", "shield")
		require.Len(t, *ran, 2)
		shields((*ran)[1])
	}
	install := (*ran)[0]
	assert.True(t, install.ask, "sudo may ask for the password when the user runs the command")
	assert.Equal(t, []string{helper, rule, shieldScript, who.Username + " ALL=(root) NOPASSWD: " + helper}, install.argv[4:])
	assert.Contains(t, install.argv[2], "visudo -cf", "sudo checks the rule before it takes its place")

	*ran = nil
	if !safe {
		h.fails(stands, "server", "shield", "--once")
		require.Len(t, *ran, 1, "a helper that is there is not installed again")
		shields((*ran)[0])
	}
	*ran = nil
	assert.Contains(t, h.ok("server", "shield", "--remove"), "asks root for nothing")
	assert.Equal(t, []rootCall{{true, []string{"rm", "-f", helper, rule}}}, *ran)
}

// The install line runs for real, as this user, into a directory of the test. sudo's own checker reads the rule.
func TestTheInstallWritesTheHelperAndARuleSudoAccepts(t *testing.T) {
	t.Serial("the test puts a root that is this user in the place of sudo")
	helper, rule := helperIn(t, t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(rule), 0o755))
	old := asRoot
	asRoot = func(_ bool, argv ...string) error {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		require.NoError(t, err, "%s", out)
		return nil
	}
	t.Cleanup(func() { asRoot = old })

	assert.False(t, shieldInstalled())
	require.NoError(t, installShield())
	assert.True(t, shieldInstalled(), "the helper holds the script of this gmux")
	info, err := os.Stat(helper)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	who, err := user.Current()
	require.NoError(t, err)
	written, err := os.ReadFile(rule)
	require.NoError(t, err)
	assert.Equal(t, who.Username+" ALL=(root) NOPASSWD: "+helper+"\n", string(written))
	info, err = os.Stat(rule)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o440), info.Mode().Perm(), "sudo reads only a rule nobody else may write")
	_, err = os.Stat(rule + ".new")
	assert.ErrorIs(t, err, os.ErrNotExist)

	// The rule of a package names every user, and sudo's checker takes it too.
	require.NoError(t, writeShield(everyUser, false))
	written, err = os.ReadFile(rule)
	require.NoError(t, err)
	assert.Equal(t, "ALL ALL=(root) NOPASSWD: "+helper+"\n", string(written))
}

func TestTheHelperOfRootRefusesAProcessOfAnotherUser(t *testing.T) {
	if _, _, ok := pty.Score(); !ok {
		t.Skip("this system keeps no out-of-memory score")
	}
	run := func(asker string, args ...string) (string, int) {
		cmd := exec.Command("/bin/sh", append([]string{"-c", shieldScript, "gmux-shield"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SUDO_UID=" + asker}
		out, err := cmd.CombinedOutput()
		exit, _ := err.(*exec.ExitError)
		require.NotNil(t, exit, "the helper took %v: %s", args, out)
		return string(out), exit.ExitCode()
	}
	// No user of a machine has this number, so no process is this user's.
	out, code := run("4000000000", strconv.Itoa(os.Getpid()))
	assert.Equal(t, 3, code, out)
	assert.Contains(t, out, "is not yours")
	for _, bad := range []string{"", "self", "1; reboot", "../1"} {
		out, code = run("4000000000", bad)
		assert.Equal(t, 2, code, "%q: %s", bad, out)
	}
}

// rootSetsScores reports whether root gives a process of this user the score that is never taken, with no password.
// The runners of the project have such a root, so a runner with none fails the test.
func rootSetsScores(t *testing.T) bool {
	t.Helper()
	if _, _, ok := pty.Score(); !ok {
		t.Skip("this system keeps no out-of-memory score")
	}
	idle := exec.Command("sleep", "30")
	require.NoError(t, idle.Start())
	defer func() {
		_ = idle.Process.Kill()
		_, _ = idle.Process.Wait()
	}()
	argv := []string{"sh", "-c", shieldScript, "gmux-shield", strconv.Itoa(idle.Process.Pid)}
	if os.Getuid() != 0 {
		argv = append([]string{"sudo", "-n"}, argv...)
	}
	_ = exec.Command(argv[0], argv[1:]...).Run()
	score, err := os.ReadFile(pty.ScoreFile(idle.Process.Pid))
	require.NoError(t, err)
	sets := strings.TrimSpace(string(score)) == "-1000"
	if !sets {
		require.NotEqual(t, "true", os.Getenv("GITHUB_ACTIONS"), "the root of a runner set no score: %s", score)
	}
	return sets
}

func TestRootSetsTheScoreOfAServerAsItStartsAndAnUpgradeKeepsIt(t *testing.T) {
	t.Serial("the test puts a root that asks for no password in the place of sudo")
	if !rootSetsScores(t) {
		t.Skip("root sets no score on this machine")
	}
	serverThroughTheHelper(t, true)
}

func TestWhereRootSetsNoScoreNothingSaysItDid(t *testing.T) {
	t.Serial("the test puts a root that sets no score in the place of sudo")
	if rootSetsScores(t) {
		t.Skip("root sets scores on this machine")
	}
	serverThroughTheHelper(t, false)
}

// serverThroughTheHelper runs a server in a process of its own, with a program in a pane. The server shields itself
// through the helper of root when it starts, and the program keeps the score of a pane. exempt says whether root
// sets a score on this machine.
func serverThroughTheHelper(t *testing.T, exempt bool) {
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket, wrote, helper := filepath.Join(dir, "s.sock"), filepath.Join(dir, "score"), filepath.Join(dir, "gmux-shield")
	require.NoError(t, os.WriteFile(helper, []byte(shieldScript), 0o755))

	logPath := filepath.Join(dir, "log")
	logFile, err := os.Create(logPath)
	require.NoError(t, err)
	defer logFile.Close()
	srv := exec.Command(os.Args[0], "server", "run", "--socket", socket, "--no-stats")
	srv.Env = append(os.Environ(), PRsEnv+"=off", "XDG_STATE_HOME="+dir, hosts.FileEnv+"="+filepath.Join(dir, "hosts.json"),
		helperEnv+"="+helper)
	srv.Stderr = logFile
	require.NoError(t, srv.Start())
	t.Cleanup(func() {
		_ = srv.Process.Kill()
		_, _ = srv.Process.Wait()
	})
	require.Eventually(t, func() bool {
		_, err := server.Ask(socket, server.Request{Op: server.OpVersion})
		return err == nil
	}, ttytest.Wait, 20*time.Millisecond, "the server never answered")

	// What the shell starts at once writes the score it took from the shell.
	_, err = server.Ask(socket, server.Request{Op: server.OpNew, Name: "work", Env: os.Environ(), Cols: 80, Rows: 24,
		Command: []string{"/bin/sh", "-c", "cat /proc/self/oom_score_adj >" + wrote + "; sleep 600"}})
	require.NoError(t, err)

	read := func() string {
		score, err := os.ReadFile(pty.ScoreFile(srv.Process.Pid))
		require.NoError(t, err)
		return strings.TrimSpace(string(score))
	}
	// The server asks root before it serves a session, so the score is set by the time a session is made.
	started := read()
	require.Equal(t, exempt, started == "-1000", "the server has the score %s", started)
	if exempt {
		assert.True(t, pty.Stand(srv.Process.Pid).Free(), "root moved the server out of every control group")
	}
	// The panes of a server that is never taken are ordinary programs. Any other server offers its panes first.
	pane := "0\n"
	if started != "-1000" {

		now, err := strconv.Atoi(started)
		require.NoError(t, err)
		pane = strconv.Itoa(min(1000, max(now, 0)+300)) + "\n"
	}
	require.Eventually(t, func() bool {
		data, _ := os.ReadFile(wrote)
		return string(data) == pane
	}, ttytest.Wait, 20*time.Millisecond, "the program of the pane never had the score %q", pane)

	// A program that is no program of a pane never takes the score that is never taken. The tmux of a host is one.
	script, err := os.ReadFile("testdata/faketmux.sh")
	require.NoError(t, err)
	fake, linkScore := filepath.Join(dir, "faketmux"), filepath.Join(dir, "link-score")
	require.NoError(t, os.WriteFile(fake, script, 0o755))
	t.Setenv(hosts.FileEnv, filepath.Join(dir, "hosts.json"))
	var said bytes.Buffer
	require.Equal(t, 0, Execute([]string{"-S", socket, "host", "add", "far", "--local", "--tmux", fake}, &said, &said),
		said.String())
	_, _ = server.Ask(socket, server.Request{Op: server.OpConnect, Target: "far"})
	other := started
	if started == "-1000" {
		other = "0"
	}
	require.Eventually(t, func() bool {
		data, _ := os.ReadFile(linkScore)
		return len(data) > 0
	}, ttytest.Wait, 20*time.Millisecond, "the server never started the tmux of the host")
	scores, err := os.ReadFile(linkScore)
	require.NoError(t, err)
	for _, score := range strings.Fields(string(scores)) {
		assert.Equal(t, other, score, "a program of the server that is no program of a pane has this score")
	}

	// The command agrees with the kernel about the same server.
	rootNeverAsks(t)
	var out, errOut bytes.Buffer
	code := Execute([]string{"-S", socket, "server", "shield", "--once"}, &out, &errOut)
	if started == "-1000" {
		require.Equal(t, 0, code, errOut.String())
		assert.Contains(t, out.String(), "never takes the server")
	} else {
		require.Equal(t, 1, code)
		assert.Regexp(t, "root did not shield the server|still counts the server", errOut.String())
		assert.Equal(t, started, read())
	}

	// The server replaces its own program, as an upgrade does. The kernel keeps the score of a process across that.
	{
		_, err := server.Ask(socket, server.Request{Op: server.OpUpgrade, Exe: os.Args[0]})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			data, _ := os.ReadFile(logPath)
			return strings.Count(string(data), "listening on") == 2
		}, ttytest.Wait, 20*time.Millisecond, "the next server never took the socket")
		resp, err := server.Ask(socket, server.Request{Op: server.OpShield})
		require.NoError(t, err)
		assert.Equal(t, strconv.Itoa(srv.Process.Pid)+" "+started, resp.Output, "the same process, with the score it had")
		assert.Equal(t, started, read())
		list, err := server.Ask(socket, server.Request{Op: server.OpList})
		require.NoError(t, err)
		require.Len(t, list.Sessions, 1, "the session came across")
		assert.Equal(t, "work", list.Sessions[0].Name)
	}
}
