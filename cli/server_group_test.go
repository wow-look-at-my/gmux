package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/client"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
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

// A server alone in a scope, with a program in each of panes. A killer of a whole control group, such as
// systemd-oomd, kills every process of the group it picks. It takes one pane, and the server and the other pane
// stay.
func TestAKillerOfAWholeGroupTakesOnePaneAndLeavesTheServer(t *testing.T) {
	scope := scopeOfItsOwn(t)
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket, logPath := filepath.Join(dir, "s.sock"), filepath.Join(dir, "log")

	// Root moves the shell into the scope, and the server starts there as this user, alone: systemd-run does that.
	start := `echo $$ >"$1/cgroup.procs" && shift && exec "$@"`
	argv := []string{"sh", "-c", start, "sh", scope}
	if os.Getuid() != 0 {
		argv = append([]string{"sudo", "-n"}, argv...)
		// The program takes the place of the shell, so nothing but the server is in the scope.
		argv = append(argv, "setpriv", "--reuid="+strconv.Itoa(os.Getuid()), "--regid="+strconv.Itoa(os.Getgid()), "--init-groups")
	}
	argv = append(argv, "env", PRsEnv+"=off", "HOME="+dir, "XDG_STATE_HOME="+dir, hosts.FileEnv+"="+filepath.Join(dir, "hosts.json"),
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
	var panes []string
	require.Eventually(t, func() bool {
		panes, _ = filepath.Glob(filepath.Join(scope, "gmux-pane-*"))
		if len(panes) != 2 {
			return false
		}
		for _, pane := range panes {
			// The shell and both programs it started at once.
			procs, _ := os.ReadFile(filepath.Join(pane, "cgroup.procs"))
			if len(strings.Fields(string(procs))) != 3 {
				return false
			}
		}
		return true
	}, ttytest.Wait, 20*time.Millisecond, "each pane never had its three processes in a group of its own: %v", panes)
	assert.Equal(t, under+"/gmux-server", groupOf(t, pid), "the server is in its own group between the starts")

	// The kernel kills every process of the group, as it does for systemd-oomd.
	require.NoError(t, os.WriteFile(filepath.Join(panes[0], "cgroup.kill"), []byte("1"), 0))
	require.Eventually(t, func() bool {
		list, err := server.Ask(socket, server.Request{Op: server.OpList})
		return err == nil && len(list.Sessions) == 1
	}, ttytest.Wait, 20*time.Millisecond, "the session of the pane that was killed never ended")
	left, _ := os.ReadFile(filepath.Join(panes[1], "cgroup.procs"))
	assert.Len(t, strings.Fields(string(left)), 3, "the other pane has all its programs")
	assert.Equal(t, under+"/gmux-server", groupOf(t, pid), "the server runs on, in its own group")
}

// userSystemd makes the systemd of this user reachable for the test, and reports whether it gives a scope. A
// runner of the project has a root that keeps that systemd running, so a runner with none fails the test.
func userSystemd(t *testing.T) bool {
	t.Helper()
	// A machine that systemd runs, with a root that asks for no password, has all the test needs. It must work there.
	init, _ := os.ReadFile("/proc/1/comm")
	must := strings.TrimSpace(string(init)) == "systemd" && rooted("true")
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
	assert.Contains(t, string(log), "the server and each pane have a control group of their own")

	for _, name := range []string{"build", "other"} {
		_, err = server.Ask(socket, server.Request{Op: server.OpNew, Name: name, Env: os.Environ(), Cols: 80, Rows: 24,
			Command: []string{"/bin/sh", "-c", "sleep 600 & wait"}})
		require.NoError(t, err)
	}
	require.NoError(t, err)
	scope := filepath.Join("/sys/fs/cgroup", filepath.Dir(group))
	if _, err := os.Stat(scope); err != nil {
		// A machine that keeps the older hierarchies shows this one a directory down.
		scope = filepath.Join("/sys/fs/cgroup/unified", filepath.Dir(group))
	}
	var panes []string
	require.Eventually(t, func() bool {
		panes, _ = filepath.Glob(filepath.Join(scope, "gmux-pane-*"))
		if len(panes) != 2 {
			return false
		}
		procs, _ := os.ReadFile(filepath.Join(panes[0], "cgroup.procs"))
		return len(strings.Fields(string(procs))) == 2
	}, ttytest.Wait, 20*time.Millisecond, "the panes never had a group each in %s: %v", scope, panes)

	// The kernel kills every process of the group of the pane, as it does for systemd-oomd.
	require.NoError(t, os.WriteFile(filepath.Join(panes[0], "cgroup.kill"), []byte("1"), 0))
	require.Eventually(t, func() bool {
		list, err := server.Ask(socket, server.Request{Op: server.OpList})
		return err == nil && len(list.Sessions) == 1
	}, ttytest.Wait, 20*time.Millisecond, "the session of the pane that was killed never ended")
	assert.Equal(t, group, groupOf(t, pid), "the server runs on, in its own group")
}
