// scope.go holds what the server asks of the systemd of its user. A scope for a process that runs already, and a
// systemd that outlives the last sign-out.

package pty

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// scopeWait is how long systemd gets to move a process into the scope it was asked for.
const scopeWait = 3 * time.Second

// tidy is an environment for a program of the host with no library path of the program that started gmux. A
// terminal from a snap leaves such a path, and a program of the host does not start with it.
func tidy() []string {
	uid := strconv.Itoa(os.Getuid())
	env := []string{"XDG_RUNTIME_DIR=/run/user/" + uid, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/" + uid + "/bus"}
	for _, pair := range os.Environ() {
		name, _, _ := strings.Cut(pair, "=")
		if name != "XDG_RUNTIME_DIR" && name != "DBUS_SESSION_BUS_ADDRESS" && !strings.HasPrefix(name, "LD_") {
			env = append(env, pair)
		}
	}
	return env
}

// startScope asks the systemd of this user for a new scope that holds the given processes. The scope is the
// processes' own: systemd leaves the groups inside it alone. A test replaces it.
var startScope = func(pids []string) error {
	busctl, err := exec.LookPath("busctl")
	if err != nil {
		return err
	}
	name := "gmux-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36) + ".scope"
	args := []string{"--user", "call", "org.freedesktop.systemd1", "/org/freedesktop/systemd1",
		"org.freedesktop.systemd1.Manager", "StartTransientUnit", "ssa(sv)a(sa(sv))", name, "fail",
		"3", "PIDs", "au", strconv.Itoa(len(pids))}
	args = append(args, pids...)
	args = append(args, "Delegate", "b", "true", "CollectMode", "s", "inactive-or-failed", "0")
	var said []string
	// The environment of the server first, then one with no trace of the program that started it.
	for _, env := range [][]string{nil, tidy()} {
		cmd := exec.Command(busctl, args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		said = append(said, strings.TrimSpace(string(out)))
	}
	return errors.New(strings.Join(said, "; "))
}

// adopt has systemd move this process and its family into a scope of their own. path is the group they share now.
func adopt(m machine, self, path string) error {
	var pids []string
	for _, pid := range m.family(os.Getpid()) {
		pids = append(pids, strconv.Itoa(pid))
	}
	// A program a pane runs as another user is not this user's to move, and systemd then moves none.
	err := startScope(pids)
	if err != nil && len(pids) > 1 {
		err = startScope([]string{self})
	}
	if err != nil {
		return err
	}
	deadline := time.Now().Add(scopeWait)
	for time.Now().Before(deadline) {
		if now, ok := m.group(self); ok && now != path {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("systemd took the request and moved nothing within " + scopeWait.String())
}

// keepSystemd asks that the systemd of this user outlive the last sign-out. A scope of that systemd ends with it.
// A test replaces it.
var keepSystemd = func() {
	if loginctl, err := exec.LookPath("loginctl"); err == nil {
		cmd := exec.Command(loginctl, "enable-linger")
		cmd.Env = tidy()
		_ = cmd.Run()
	}
}
