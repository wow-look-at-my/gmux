// group.go holds the control groups of Linux. systemd-oomd ends every process of the group it picks, and it picks
// only a group it has memory figures for. The server keeps to a group with no such figures, in a scope of its own.
// The programs of its panes start in that group too.

package pty

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-containers/set"
	"golang.org/x/sys/unix"
)

const (
	// serverGroup names the group of the server and the programs of its panes.
	serverGroup = "gmux-server"
	// omitGroup marks a group systemd-oomd passes over, where it reads the mark of a user.
	omitGroup = "user.oomd_omit"
	// rootGroup is the group that holds every other group. Nothing ends it whole.
	rootGroup = "/"
	// paneGroups starts the name of a group an earlier gmux made for the programs of one pane.
	paneGroups = "gmux-pane-"
)

// machine is where the facts of a machine are read. A test has one of its own.
type machine struct {
	// proc is where Linux shows its processes, and mount where it shows the control groups.
	proc, mount string
	// booted is a directory only a machine that systemd runs has.
	booted string
	// linger has a file for each user whose systemd outlives the last sign-out.
	linger string
}

var here = machine{proc: "/proc", mount: "/sys/fs/cgroup", booted: "/run/systemd/system", linger: "/var/lib/systemd/linger"}

// ErrNoGroups is what OwnGroup reports on a system with no control groups, a Mac.
var ErrNoGroups = errors.New("this system has no control groups")

// Standing is where a process stands with what ends a whole control group at once.
type Standing struct {
	// Group is the control group of the process, as the kernel names it. It is empty on a system with none.
	Group string
	// Risk says what can end the process with every process around it. It is empty when nothing can.
	Risk string
}

// Free reports a process that no control group but the root one holds.
func (s Standing) Free() bool { return s.Group == "" || s.Group == rootGroup }

// Stand says where a process of this user stands.
func Stand(pid int) Standing { return here.stand(strconv.Itoa(pid)) }

// group reads the control group of a process. ok is false where the kernel names none.
func (m machine) group(pid string) (path string, ok bool) {
	data, err := os.ReadFile(filepath.Join(m.proc, pid, "cgroup"))
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		// The line of the hierarchy that groups whole processes has no number of its own.
		if rest, found := strings.CutPrefix(line, "0::"); found {
			path, ok = rest, rest != ""
		}
	}
	return path, ok
}

// top is the directory of the root group. A machine that keeps the older hierarchies beside this shows it one
// directory down.
func (m machine) top() (string, bool) {
	for _, top := range []string{m.mount, filepath.Join(m.mount, "unified")} {
		if _, err := os.Stat(filepath.Join(top, "cgroup.procs")); err == nil {
			return top, true
		}
	}
	return "", false
}

// stand is Stand on a machine.
func (m machine) stand(pid string) Standing {
	path, ok := m.group(pid)
	if !ok {
		return Standing{}
	}
	st := Standing{Group: path}
	top, ok := m.top()
	// Only systemd ends a whole group: its oomd, and the stop of a unit.
	if _, err := os.Stat(m.booted); err != nil || path == rootGroup || !ok {
		return st
	}
	dir := filepath.Join(top, path)
	// oomd picks a group with no group inside it, and needs its memory figures to rank it.
	if _, err := os.Stat(filepath.Join(dir, "memory.current")); err == nil && !parent(dir) {
		st.Risk = whole(path)
		return st
	}
	// oomd also picks a group whose processes the kernel ends together.
	for d := dir; len(d) > len(top); d = filepath.Dir(d) {
		if data, err := os.ReadFile(filepath.Join(d, "memory.oom.group")); err == nil && strings.TrimSpace(string(data)) == "1" {
			st.Risk = whole(strings.TrimPrefix(d, top))
			return st
		}
	}
	if strings.Contains(path, "/user@") && !m.lingers() {
		st.Risk = "systemd ends gmux when you sign out of this machine"
	}
	return st
}

// whole is the risk of a process in a group that systemd-oomd picks.
func whole(group string) string {
	return "systemd-oomd ends the whole control group " + group + " when memory runs short, and gmux with it"
}

// parent reports a group with a group inside it.
func parent(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return true
		}
	}
	return false
}

// lingers reports whether the systemd of this user outlives the last sign-out.
func (m machine) lingers() bool {
	// A user that only a directory service knows has a name in the environment.
	name := os.Getenv("USER")
	if who, err := user.Current(); err == nil {
		name = who.Username
	}
	if name == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(m.linger, name))
	return err == nil
}

// family is a process and every process that descends from it.
func (m machine) family(pid int) []int {
	children := map[int][]int{}
	entries, _ := os.ReadDir(m.proc)
	for _, entry := range entries {
		child, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(m.proc, entry.Name(), "stat"))
		if err != nil {
			continue
		}
		// The name of the program stands in brackets and can hold any text. The state and the parent come after.
		i := strings.LastIndex(string(data), ") ")
		if i < 0 {
			continue
		}
		fields := strings.Fields(string(data)[i+2:])
		if len(fields) < 2 {
			continue
		}
		if parent, err := strconv.Atoi(fields[1]); err == nil {
			children[parent] = append(children[parent], child)
		}
	}
	all := []int{pid}
	for i := 0; i < len(all); i++ {
		all = append(all, children[all[i]]...)
	}
	return all
}

// Family is a process and every process that descends from it: a server, and the programs of its panes.
func Family(pid int) []int { return here.family(pid) }

// alone reports a group that holds this process and its family, and no other process.
func (m machine) alone(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		return false
	}
	own := set.New[string]()
	for _, pid := range m.family(os.Getpid()) {
		own.Add(strconv.Itoa(pid))
	}
	for _, pid := range strings.Fields(string(data)) {
		if !own.Contains(pid) {
			return false
		}
	}
	return true
}

// inside makes the group of the server in a group, and moves a process into it.
func inside(dir, pid string) error {
	group := filepath.Join(dir, serverGroup)
	if err := os.Mkdir(group, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := os.WriteFile(filepath.Join(group, "cgroup.procs"), []byte(pid), 0o644); err != nil {
		return fmt.Errorf("the server cannot enter the control group %s: %w", group, err)
	}
	return nil
}

// gather moves the family of this server from the scope and its other groups into the group of the server. A
// scope systemd gave holds the family beside that group. An earlier gmux made a group for each pane.
func (m machine) gather(top, scope, dir string) {
	// A program can start another before it moves. A pass that moves no new process ends the work.
	done := set.New[int]()
	for moved := true; moved; {
		moved = false
		for _, pid := range m.family(os.Getpid())[1:] {
			id := strconv.Itoa(pid)
			path, ok := m.group(id)
			if !ok || done.Contains(pid) {
				continue
			}
			// A program that left the scope chose its group. It stays there.
			at := filepath.Join(top, path)
			if at == dir || at != scope && !strings.HasPrefix(at, scope+string(filepath.Separator)) {
				continue
			}
			if os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(id), 0o644) == nil {
				done.Add(pid)
				moved = true
			}
		}
	}
	old, _ := filepath.Glob(filepath.Join(scope, paneGroups+"*"))
	for _, group := range old {
		// The kernel removes only a group with no process in it.
		_ = os.Remove(group)
	}
}

// OwnGroup puts this process where systemd-oomd picks no group.
func OwnGroup() (Standing, error) { return here.ownGroup() }

func (m machine) ownGroup() (Standing, error) {
	self := strconv.Itoa(os.Getpid())
	path, ok := m.group(self)
	if !ok {
		return Standing{}, ErrNoGroups
	}
	top, ok := m.top()
	if path == rootGroup || !ok {
		return m.stand(self), nil
	}
	dir := filepath.Join(top, path)
	scope := filepath.Dir(dir)
	// A server that replaced its own program is in the group the server before it made.
	if filepath.Base(dir) != serverGroup {
		// The group must hold this server alone, and be one it may make a group in. Else systemd gives a scope that is.
		if !m.alone(dir) || inside(dir, self) != nil {
			// Only systemd gives a scope, and nothing ends a whole group on a machine it does not run.
			if _, err := os.Stat(m.booted); err != nil {
				return m.stand(self), nil
			}
			if err := adopt(m, self, path); err != nil {
				return m.stand(self), fmt.Errorf("the server shares the control group %s, and systemd gave it no scope of its own: %w", path, err)
			}
			path, _ = m.group(self)
			dir = filepath.Join(top, path)
			if err := inside(dir, self); err != nil {
				return m.stand(self), err
			}
		}
		scope, dir = dir, filepath.Join(dir, serverGroup)
	}
	m.gather(top, scope, dir)
	// A group has memory figures only while the group over it asks for them.
	_ = os.WriteFile(filepath.Join(scope, "cgroup.subtree_control"), []byte("-memory"), 0o644)
	_ = unix.Setxattr(dir, omitGroup, []byte("1"), 0)
	if strings.Contains(path, "/user@") && !m.lingers() {
		keepSystemd()
	}
	return m.stand(self), nil
}
