// group.go holds the control groups of Linux. A killer that takes a whole group, such as systemd-oomd, takes every
// process of the group it picks. The server keeps to a group of its own. Each program of a pane starts in another,
// so such a killer takes the pane with the build and leaves the server.

package pty

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

const (
	// groupMount is where Linux shows the control groups.
	groupMount = "/sys/fs/cgroup"
	// serverGroup names the group of the server, and paneGroup starts the name of the group of a program of a pane.
	serverGroup = "gmux-server"
	paneGroup   = "gmux-pane-"
	// avoidGroup marks a group systemd-oomd takes last.
	avoidGroup = "user.oomd_avoid"
)

// groups is the control group this process makes groups in. It is empty until OwnGroup says there is one.
var groups struct {
	dir  string
	next atomic.Int64
}

// ErrNoGroups is what OwnGroup reports on a system with no control groups, a Mac.
var ErrNoGroups = errors.New("this system has no control groups")

// OwnGroup finds the control group that is this process's alone, and moves this process into a group of its own
// inside it. Each program Start runs from then on gets another group there. It returns the group. A process that
// shares its group with others, or may not write to it, has none, and the error says which.
func OwnGroup() (string, error) {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", ErrNoGroups
	}
	path := ""
	for _, line := range strings.Split(string(data), "\n") {
		// The line of the hierarchy that groups whole processes has no number of
		// its own.
		if rest, ok := strings.CutPrefix(line, "0::"); ok {
			path = rest
		}
	}
	if path == "" || path == "/" {
		return "", errors.New("this process is in no control group of its own")
	}
	// A machine that keeps the older hierarchies beside this one shows it one directory down.
	for _, mount := range []string{groupMount, filepath.Join(groupMount, "unified")} {
		dir := filepath.Join(mount, path)
		if _, err := os.Stat(filepath.Join(dir, "cgroup.procs")); err == nil {
			return ownGroup(dir)
		}
	}
	return "", fmt.Errorf("the control group %s of this process is not under %s", path, groupMount)
}

// ownGroup is OwnGroup for the directory of the group this process is in.
func ownGroup(dir string) (string, error) {
	if filepath.Base(dir) == serverGroup {
		// A server that replaced its own program is in the group the server before it made.
		groups.dir = filepath.Dir(dir)
		return groups.dir, nil
	}
	procs, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(procs)) != strconv.Itoa(os.Getpid()) {
		return "", errors.New("other processes share the control group of this one")
	}
	server := filepath.Join(dir, serverGroup)
	if err := os.Mkdir(server, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if err := enter(server); err != nil {
		return "", err
	}
	// Each group has a count of its memory only when the group above them asks for one. A killer ranks groups by it.
	_ = os.WriteFile(filepath.Join(dir, "cgroup.subtree_control"), []byte("+memory"), 0)
	_ = unix.Setxattr(server, avoidGroup, []byte("1"), 0)
	groups.dir = dir
	return dir, nil
}

// enter moves this process into a group.
func enter(group string) error {
	if err := os.WriteFile(filepath.Join(group, "cgroup.procs"), []byte(strconv.Itoa(os.Getpid())), 0); err != nil {
		return fmt.Errorf("pty: enter the control group %s: %w", group, err)
	}
	return nil
}

// regroup moves this process into a new group for the program it starts next. A program starts in the group of
// its parent, and so does all that it starts. The function it returns moves this process back. With no group of
// its own this process stays where it is. The caller holds oomMu.
func regroup() (back func()) {
	dir := groups.dir
	if dir == "" {
		return func() {}
	}
	// A group with no process left in it goes. A group that still holds one stays.
	if old, err := filepath.Glob(filepath.Join(dir, paneGroup+"*")); err == nil {
		for _, group := range old {
			_ = os.Remove(group)
		}
	}
	// A server that replaced its own program counts from one again, so the number of the process is in the name.
	name := paneGroup + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(groups.next.Add(1), 10)
	pane := filepath.Join(dir, name)
	if err := os.Mkdir(pane, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return func() {}
	}
	if enter(pane) != nil {
		_ = os.Remove(pane)
		return func() {}
	}
	return func() {
		// The server must not stay in the group of a pane, which a killer takes whole.
		for try := 0; try < 100 && enter(filepath.Join(dir, serverGroup)) != nil; try++ {
		}
	}
}
