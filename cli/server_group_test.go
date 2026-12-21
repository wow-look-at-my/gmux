package cli

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/client"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/server"
)

// rooted runs a shell line as root, with no password. It reports whether root ran it and it worked.
func rooted(line string, args ...string) bool {
	argv := append([]string{"sh", "-c", line, "sh"}, args...)
	if os.Getuid() != 0 {
		argv = append([]string{"sudo", "-n"}, argv...)
	}
	return exec.Command(argv[0], argv[1:]...).Run() == nil
}

// scopeOfItsOwn makes a control group that this user owns, as systemd makes a scope for a user. The runners of
// the project have a root that makes one, so a runner with none fails the test.
func scopeOfItsOwn(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat("/proc/self/cgroup"); err != nil {
		t.Skip("this system has no control groups")
	}
	me := strconv.Itoa(os.Getuid())
	for _, mount := range []string{"/sys/fs/cgroup", "/sys/fs/cgroup/unified"} {
		if _, err := os.Stat(filepath.Join(mount, "cgroup.controllers")); err != nil {
			continue
		}
		scope := filepath.Join(mount, "gmux-test-"+strconv.Itoa(os.Getpid()))
		if !rooted(`mkdir "$1" && chown "$2" "$1" "$1/cgroup.procs" "$1/cgroup.subtree_control"`, scope, me) {
			continue
		}
		t.Cleanup(func() {
			rooted(`for p in $(cat "$1"/*/cgroup.procs "$1/cgroup.procs" 2>/dev/null); do kill -9 "$p"; done; sleep 0.2; rmdir "$1"/*/ "$1"`, scope)
		})
		return scope
	}
	require.NotEqual(t, "true", os.Getenv("GITHUB_ACTIONS"), "the root of a runner made no control group")
	t.Skip("nobody makes a control group for this user on this machine")
	return ""
}

// inScope starts a command for a program that runs in a scope, as this user. Root moves the shell into the scope,
// and the program takes the place of the shell, so nothing but the program is in the scope.
func inScope(scope string) []string {
	argv := []string{"sh", "-c", `echo $$ >"$1/cgroup.procs" && shift && exec "$@"`, "sh", scope}
	if os.Getuid() != 0 {
		argv = append([]string{"sudo", "-n"}, argv...)
		argv = append(argv, "setpriv", "--reuid="+strconv.Itoa(os.Getuid()), "--regid="+strconv.Itoa(os.Getgid()), "--init-groups")
	}
	return argv
}

// The helper of root, run for real, takes a process and what it started out of their control group. No group but
// the root one holds them then, and the kernel never takes the first.
func TestTheHelperOfRootMovesAProcessAndItsFamilyOutOfTheirControlGroup(t *testing.T) {
	scope := scopeOfItsOwn(t)
	under := strings.TrimPrefix(strings.TrimPrefix(scope, "/sys/fs/cgroup/unified"), "/sys/fs/cgroup")
	wrote := filepath.Join(t.TempDir(), "child")
	parent := exec.Command(inScope(scope)[0], append(inScope(scope)[1:], "sh", "-c", `sleep 600 & echo $! >"$1"; wait`, "sh", wrote)...)
	var pid, child int
	require.NoError(t, parent.Start())
	go parent.Wait()
	// The processes leave the scope, so its end does not end them.
	t.Cleanup(func() {
		for _, moved := range []int{pid, child} {
			if moved != 0 {
				_ = syscall.Kill(moved, syscall.SIGKILL)
			}
		}
	})
	// Under sudo the process of the command is sudo, so the shell is found by the group it entered.
	require.Eventually(t, func() bool {
		procs, _ := os.ReadFile(filepath.Join(scope, "cgroup.procs"))
		said, _ := os.ReadFile(wrote)
		child, _ = strconv.Atoi(strings.TrimSpace(string(said)))
		for _, member := range strings.Fields(string(procs)) {
			if number, _ := strconv.Atoi(member); number != child {
				pid = number
			}
		}
		return pid != 0 && child != 0 && len(strings.Fields(string(procs))) == 2
	}, ttytest.Wait, 20*time.Millisecond, "the shell and what it started never were in the scope")
	require.Equal(t, under, groupOf(t, pid))
	require.Equal(t, under, groupOf(t, child))

	shield := append([]string{"sh", "-c", shieldScript, "gmux-shield"}, family(pid)...)
	if os.Getuid() != 0 {
		shield = append([]string{"sudo", "-n"}, shield...)
	}
	// A machine whose root sets no score still has the helper move the processes, and the helper says what it left.
	sets := rootSetsScores(t)
	out, err := exec.Command(shield[0], shield[1:]...).CombinedOutput()
	assert.Equal(t, sets, err == nil, "%s", out)
	assert.Equal(t, "/", groupOf(t, pid), "no control group holds the process")
	assert.Equal(t, "/", groupOf(t, child), "no control group holds what it started")
	score, err := os.ReadFile(pty.ScoreFile(pid))
	require.NoError(t, err)
	assert.Equal(t, sets, strings.TrimSpace(string(score)) == "-1000", "the kernel never takes the first process")
	assert.True(t, pty.Stand(pid).Free())
}

// groupOf is the control group of a process, as the kernel says it.
func groupOf(t *testing.T, pid int) string {
	t.Helper()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	require.NoError(t, err)
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "0::"); ok {
			return rest
		}
	}
	return ""
}

// figures is a group whose memory figures systemd-oomd can read. It ranks no group without them.
func figures(dir string) []string {
	for _, name := range []string{"memory.pressure", "memory.current", "memory.stat"} {
		if _, err := os.ReadFile(filepath.Join(dir, name)); err != nil {
			return nil
		}
	}
	return []string{dir}
}

// oomdPicks walks the control groups in a directory as systemd-oomd does, and returns each group it can end. Such
// a group has no group inside it, or is one the kernel ends together. A group whose mark it cannot read ends the
// walk of the group over it.
func oomdPicks(dir string) []string {
	var inside []string
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.IsDir() {
			inside = append(inside, filepath.Join(dir, entry.Name()))
		}
	}
	if len(inside) == 0 {
		return figures(dir)
	}
	var picks []string
	for _, group := range inside {
		together, err := os.ReadFile(filepath.Join(group, "memory.oom.group"))
		if err != nil {
			return picks
		}
		if strings.TrimSpace(string(together)) == "1" {
			picks = append(picks, figures(group)...)
		} else {
			picks = append(picks, oomdPicks(group)...)
		}
	}
	return picks
}

// A server alone in a scope, with a program in each of panes. systemd-oomd ends every process of the group it
// picks. It picks no group that holds the server or a pane, and it does pick a group beside them.
func TestOomdPicksNoGroupThatHoldsTheServerOrAPane(t *testing.T) {
	scope := scopeOfItsOwn(t)
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket, logPath := filepath.Join(dir, "s.sock"), filepath.Join(dir, "log")

	// The server starts in the scope as this user, alone: systemd-run does that.
	argv := append(inScope(scope), "env", PRsEnv+"=off", rootEnv+"=none", "HOME="+dir, "XDG_STATE_HOME="+dir, hosts.FileEnv+"="+filepath.Join(dir, "hosts.json"),
		os.Args[0], "server", "run", "--socket", socket, "--no-stats")
	logFile, err := os.Create(logPath)
	require.NoError(t, err)
	defer logFile.Close()
	srv := exec.Command(argv[0], argv[1:]...)
	srv.Stderr = logFile
	require.NoError(t, srv.Start())
	go srv.Wait()
	require.Eventually(t, func() bool {
		_, err := server.Ask(socket, server.Request{Op: server.OpVersion})
		return err == nil
	}, ttytest.Wait, 20*time.Millisecond, "the server never answered")
	t.Cleanup(func() { _, _ = server.Ask(socket, server.Request{Op: server.OpKillServer}) })

	resp, err := server.Ask(socket, server.Request{Op: server.OpShield})
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.Fields(resp.Output)[0])
	require.NoError(t, err)
	under := strings.TrimPrefix(strings.TrimPrefix(scope, "/sys/fs/cgroup/unified"), "/sys/fs/cgroup")
	log, _ := os.ReadFile(logPath)
	require.Equal(t, under+"/gmux-server", groupOf(t, pid), "the server keeps to a group of its own: %s", log)

	for _, name := range []string{"build", "other"} {
		_, err = server.Ask(socket, server.Request{Op: server.OpNew, Name: name, Env: os.Environ(), Cols: 80, Rows: 24,
			Command: []string{"/bin/sh", "-c", "sleep 600 & sleep 600 & wait"}})
		require.NoError(t, err)
	}
	group := filepath.Join(scope, "gmux-server")
	require.Eventually(t, func() bool {
		// The server, and in each pane the shell and both programs it started at once.
		procs, _ := os.ReadFile(filepath.Join(group, "cgroup.procs"))
		return len(strings.Fields(string(procs))) == 7
	}, ttytest.Wait, 20*time.Millisecond, "the programs of the panes never were in the group of the server")
	assert.Empty(t, pty.Stand(pid).Risk, "nothing ends the group of the server whole")

	// A group beside the scope, as systemd makes one for a terminal: it has memory figures where the machine keeps any.
	beside := scope + "-beside"
	require.True(t, rooted(`mkdir "$1"`, beside))
	t.Cleanup(func() { rooted(`rmdir "$1"`, beside) })
	picks := oomdPicks(filepath.Dir(scope))
	for _, pick := range picks {
		assert.False(t, pick == scope || strings.HasPrefix(pick, scope+"/"), "oomd picks %s, which holds the server or a pane", pick)
	}
	if _, err := os.Stat(filepath.Join(beside, "memory.current")); err == nil {
		assert.Contains(t, picks, beside, "oomd picks a group with memory figures and no group inside it")
	}
}

// A server that a program started in the group of that program, as a terminal starts one. systemd gives it a scope
// of its own, and it keeps to a group there that systemd-oomd does not pick.
func TestAServerInTheGroupOfItsTerminalMovesToAScopeOfItsOwn(t *testing.T) {
	t.Serial("the test sets the environment a server reaches systemd with")
	if !userSystemd(t) {
		t.Skip("the systemd of this user gives no scope on this machine")
	}
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket, logPath := filepath.Join(dir, "s.sock"), filepath.Join(dir, "log")
	logFile, err := os.Create(logPath)
	require.NoError(t, err)
	defer logFile.Close()
	// The server starts in the group of this test, beside it.
	srv := exec.Command(os.Args[0], "server", "run", "--socket", socket, "--no-stats")
	srv.Env = append(os.Environ(), PRsEnv+"=off", "XDG_STATE_HOME="+dir, hosts.FileEnv+"="+filepath.Join(dir, "hosts.json"),
		rootEnv+"=none")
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

	log, _ := os.ReadFile(logPath)
	group := groupOf(t, srv.Process.Pid)
	require.Regexp(t, `/gmux-[0-9]+-[0-9a-z]+\.scope/gmux-server$`, group, "the server has a scope of its own: %s", log)
	assert.NotEqual(t, groupOf(t, os.Getpid()), filepath.Dir(group))

	wrote := filepath.Join(dir, "group")
	_, err = server.Ask(socket, server.Request{Op: server.OpNew, Name: "work", Env: os.Environ(), Cols: 80, Rows: 24,
		Command: []string{"/bin/sh", "-c", "grep ^0:: /proc/self/cgroup >" + wrote + "; sleep 600"}})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		data, _ := os.ReadFile(wrote)
		return strings.TrimSpace(string(data)) == "0::"+group
	}, ttytest.Wait, 20*time.Millisecond, "the program of the pane never was in the group of the server")
}

// A server that reached no systemd shares the group of its terminal, with a program in a pane. It replaces its own
// program, as an upgrade does, and systemd answers now. The server gets a scope of its own, and the program of
// the pane is in the group of the server there.
func TestAServerThatReplacesItselfTakesTheProgramOfItsPaneToItsScope(t *testing.T) {
	t.Serial("the test puts a busctl that answers late before the one of the machine")
	if !userSystemd(t) {
		t.Skip("the systemd of this user gives no scope on this machine")
	}
	real, err := exec.LookPath("busctl")
	require.NoError(t, err)
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(bin, 0o755))
	stub, err := os.ReadFile("testdata/busctl.sh")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "busctl"), stub, 0o755))

	socket, logPath := filepath.Join(dir, "s.sock"), filepath.Join(dir, "log")
	logFile, err := os.Create(logPath)
	require.NoError(t, err)
	defer logFile.Close()
	srv := exec.Command(os.Args[0], "server", "run", "--socket", socket, "--no-stats")
	srv.Env = append(os.Environ(), PRsEnv+"=off", "XDG_STATE_HOME="+dir, hosts.FileEnv+"="+filepath.Join(dir, "hosts.json"),
		rootEnv+"=none", "PATH="+bin+":"+os.Getenv("PATH"), "REAL_BUSCTL="+real)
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
	shared := groupOf(t, os.Getpid())
	require.Equal(t, shared, groupOf(t, srv.Process.Pid), "the server that reached no systemd stays in the group of its terminal")

	// The program of the pane writes which process it is, and stays that process.
	wrote := filepath.Join(dir, "pane")
	_, err = server.Ask(socket, server.Request{Op: server.OpNew, Name: "work", Env: os.Environ(), Cols: 80, Rows: 24,
		Command: []string{"/bin/sh", "-c", "echo $$ >" + wrote + ".new; mv " + wrote + ".new " + wrote + "; exec sleep 600"}})
	require.NoError(t, err)
	var pane int
	require.Eventually(t, func() bool {
		data, _ := os.ReadFile(wrote)
		pane, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		return pane > 0
	}, ttytest.Wait, 20*time.Millisecond, "the pane never had a program")
	require.Equal(t, shared, groupOf(t, pane))

	// systemd answers from now on, and the server replaces its own program.
	require.NoError(t, os.WriteFile(filepath.Join(bin, "allowed"), nil, 0o644))
	_, err = server.Ask(socket, server.Request{Op: server.OpUpgrade, Exe: os.Args[0]})
	require.NoError(t, err)
	scope := regexp.MustCompile(`/gmux-[0-9]+-[0-9a-z]+\.scope/gmux-server$`)
	moved := assert.Eventually(t, func() bool {
		return scope.MatchString(groupOf(t, srv.Process.Pid))
	}, ttytest.Wait, 20*time.Millisecond)
	log, _ := os.ReadFile(logPath)
	require.True(t, moved, "the next server has no scope of its own: %s", log)
	assert.Eventually(t, func() bool {
		return groupOf(t, pane) == groupOf(t, srv.Process.Pid)
	}, ttytest.Wait, 20*time.Millisecond, "the program of the pane is in %s, and the server in %s", groupOf(t, pane), groupOf(t, srv.Process.Pid))
	_, err = os.Stat("/proc/" + strconv.Itoa(pane))
	assert.NoError(t, err, "the program of the pane is the same process")
}

// userSystemd makes the systemd of this user reachable for the test, and reports whether it gives a scope. A
// runner of the project has a root that keeps that systemd running, so a runner with none fails the test.
func userSystemd(t *testing.T) bool {
	t.Helper()
	// A machine that systemd runs, with a root that asks for no password, has all the test needs. It must work there.
	init, _ := os.ReadFile("/proc/1/comm")
	must := strings.TrimSpace(string(init)) == "systemd" && rooted("true")
	// A Linux runner of the project is such a machine. A green run there is a run of the test, never a skip.
	if runtime.GOOS == "linux" && os.Getenv("GITHUB_ACTIONS") == "true" {
		require.True(t, must, "this runner cannot run the test: its first process is %q, and root with no password is %v",
			strings.TrimSpace(string(init)), rooted("true"))
	}
	if _, err := exec.LookPath("systemd-run"); err != nil {
		require.False(t, must, "systemd runs this machine, and it has no systemd-run: %v", err)
		return false
	}
	run := "/run/user/" + strconv.Itoa(os.Getuid())
	said := ""
	gives := func() bool {
		out, err := exec.Command("systemd-run", "--user", "--scope", "--quiet", "--collect", "true").CombinedOutput()
		said = string(out)
		return err == nil
	}
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		t.Setenv("XDG_RUNTIME_DIR", run)
	}
	if gives() {
		return true
	}
	if !must {
		return false
	}
	// A machine starts no systemd for a user who is not signed in, a runner of the project among them.
	me := strconv.Itoa(os.Getuid())
	lingers := []string{"sh", "-c", `loginctl enable-linger "$1" 2>&1`, "sh", me}
	if os.Getuid() != 0 {
		lingers = append([]string{"sudo", "-n"}, lingers...)
	}
	out, err := exec.Command(lingers[0], lingers[1:]...).CombinedOutput()
	require.NoError(t, err, "root kept no systemd running for this user: %s", out)
	t.Cleanup(func() { rooted(`loginctl disable-linger "$1"`, me) })
	t.Setenv("XDG_RUNTIME_DIR", run)
	gave := assert.Eventually(t, gives, ttytest.Wait, 100*time.Millisecond)
	require.True(t, gave, "the systemd of this user never gave a scope: %s", said)
	return true
}

// A client starts the server through systemd-run, with the systemd of this machine. The server is then alone in a
// scope it may make groups in, keeps to a group of its own there, and starts a pane. That pane is in another.
func TestAClientStartsTheServerInAScopeOfSystemd(t *testing.T) {
	t.Serial("the test sets the environment a client starts the server with")
	if !userSystemd(t) {
		t.Skip("the systemd of this user gives no scope on this machine")
	}
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")
	t.Setenv(PRsEnv, "off")
	t.Setenv(rootEnv, "none")
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv(hosts.FileEnv, filepath.Join(dir, "hosts.json"))

	require.NoError(t, client.Start(socket, os.Args[0]))
	t.Cleanup(func() { _, _ = server.Ask(socket, server.Request{Op: server.OpKillServer}) })
	resp, err := server.Ask(socket, server.Request{Op: server.OpShield})
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.Fields(resp.Output)[0])
	require.NoError(t, err)
	log, _ := os.ReadFile(socket + ".log")
	group := groupOf(t, pid)
	require.Regexp(t, `\.scope/gmux-server$`, group, "the server is in a group of its own in a scope of systemd: %s", log)
	// The systemd of a user ends at the last sign-out, unless the user lingers. The server asked for that.
	who, err := user.Current()
	require.NoError(t, err)
	if _, err := os.Stat("/var/lib/systemd/linger/" + who.Username); err == nil {
		assert.Contains(t, string(log), "which systemd-oomd does not pick")
		assert.Empty(t, pty.Stand(pid).Risk)
	} else {
		assert.Contains(t, string(log), "error: systemd ends gmux when you sign out of this machine")
	}

	for _, name := range []string{"build", "other"} {
		_, err = server.Ask(socket, server.Request{Op: server.OpNew, Name: name, Env: os.Environ(), Cols: 80, Rows: 24,
			Command: []string{"/bin/sh", "-c", "sleep 600 & wait"}})
		require.NoError(t, err)
	}
	scope := filepath.Join("/sys/fs/cgroup", filepath.Dir(group))
	if _, err := os.Stat(scope); err != nil {
		// A machine that keeps the older hierarchies shows this a directory down.
		scope = filepath.Join("/sys/fs/cgroup/unified", filepath.Dir(group))
	}
	require.Eventually(t, func() bool {
		// The server, and in each pane the shell and the program it started at once.
		procs, _ := os.ReadFile(filepath.Join(scope, "gmux-server", "cgroup.procs"))
		return len(strings.Fields(string(procs))) == 5
	}, ttytest.Wait, 20*time.Millisecond, "the programs of the panes never were in the group of the server in %s", scope)
	for _, pick := range oomdPicks(filepath.Dir(scope)) {
		assert.False(t, pick == scope || strings.HasPrefix(pick, scope+"/"), "oomd picks %s, which holds the server or a pane", pick)
	}
}
