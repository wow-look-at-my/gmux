package pty

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// groupOfItsOwn moves this process into a new control group, alone, and returns the group and its path as the
// kernel says it. The process goes back when the test ends. A machine that lets this user make no group has none.
func groupOfItsOwn(t *testing.T) (dir, path string) {
	t.Helper()
	pid := strconv.Itoa(os.Getpid())
	for _, mount := range []string{here.mount, filepath.Join(here.mount, "unified")} {
		if _, err := os.Stat(filepath.Join(mount, "cgroup.controllers")); err != nil {
			continue
		}
		was, err := os.ReadFile("/proc/self/cgroup")
		require.NoError(t, err)
		home := mount
		for _, line := range strings.Split(string(was), "\n") {
			if rest, ok := strings.CutPrefix(line, "0::"); ok {
				home = filepath.Join(mount, rest)
			}
		}
		dir = filepath.Join(home, "gmux-test-"+pid)
		if os.Mkdir(dir, 0o755) != nil {
			continue
		}
		if os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(pid), 0) != nil {
			_ = os.Remove(dir)
			continue
		}
		t.Cleanup(func() {
			require.NoError(t, os.WriteFile(filepath.Join(home, "cgroup.procs"), []byte(pid), 0))
			old, _ := filepath.Glob(filepath.Join(dir, "*"))
			for _, group := range old {
				if info, err := os.Stat(group); err == nil && info.IsDir() {
					_ = os.Remove(group)
				}
			}
			_ = os.Remove(dir)
		})
		return dir, strings.TrimPrefix(dir, mount)
	}
	t.Skip("this user may make no control group on this machine")
	return "", ""
}

// own is the control group of a process, as the kernel says it.
func own(t *testing.T, pid string) string {
	t.Helper()
	data, err := os.ReadFile("/proc/" + pid + "/cgroup")
	require.NoError(t, err)
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "0::"); ok {
			return rest
		}
	}
	return ""
}

// The server keeps to a group of its own in the scope it is alone in. A program of a pane starts in that group. The
// group has no memory figures, which is what keeps systemd-oomd from picking it.
func TestTheServerAndAProgramOfAPaneShareAGroupWithNoMemoryFigures(t *testing.T) {
	t.Serial("the test moves this process between control groups")
	dir, path := groupOfItsOwn(t)
	// The machine of the test is one systemd runs, whatever runs this.
	m := here
	m.booted = t.TempDir()

	st, err := m.ownGroup()
	require.NoError(t, err)
	server := path + "/" + serverGroup
	assert.Equal(t, Standing{Group: server}, st, "nothing ends the group of the server whole")
	assert.Equal(t, server, own(t, "self"))
	_, err = os.Stat(filepath.Join(dir, serverGroup, "memory.current"))
	assert.ErrorIs(t, err, os.ErrNotExist, "the group has no memory figures")

	// The shell says its group from its first instruction, and so does what it starts at once.
	script := `while read line; do case $line in 0::*) echo "shell=$line.";; esac; done </proc/self/cgroup; echo "child=$(grep ^0:: /proc/self/cgroup)."`
	p, err := Start(shell(script))
	require.NoError(t, err)
	defer p.Close()
	out := drain(t, p)
	assert.Contains(t, out, "shell=0::"+server+".")
	assert.Contains(t, out, "child=0::"+server+".", "what the program starts is in the group too")

	// A server that replaced its own program is in the group the server before it made, and stays.
	st, err = m.ownGroup()
	require.NoError(t, err)
	assert.Equal(t, Standing{Group: server}, st)
	_, err = os.Stat(filepath.Join(dir, serverGroup, serverGroup))
	assert.ErrorIs(t, err, os.ErrNotExist, "it makes no group inside its own")
}

// An earlier gmux made a group for each pane, beside the group of the server. A scope systemd gave holds the
// programs of the panes beside that group. The server takes both into its own group, and the empty groups go.
func TestTheServerGathersTheProgramsOfItsPanesIntoItsGroup(t *testing.T) {
	t.Serial("the test moves this process between control groups")
	dir, path := groupOfItsOwn(t)
	m := here
	m.booted = t.TempDir()
	_, err := m.ownGroup()
	require.NoError(t, err)
	server := path + "/" + serverGroup

	pane := filepath.Join(dir, paneGroups+"1-1")
	require.NoError(t, os.Mkdir(pane, 0o755))
	var ids []string
	for _, group := range []string{pane, dir} {
		program := exec.Command("sleep", "30")
		require.NoError(t, program.Start())
		t.Cleanup(func() {
			_ = program.Process.Kill()
			_, _ = program.Process.Wait()
		})
		id := strconv.Itoa(program.Process.Pid)
		require.NoError(t, os.WriteFile(filepath.Join(group, "cgroup.procs"), []byte(id), 0o644))
		require.Equal(t, strings.TrimPrefix(group, strings.TrimSuffix(dir, path)), own(t, id))
		ids = append(ids, id)
	}

	st, err := m.ownGroup()
	require.NoError(t, err)
	assert.Equal(t, Standing{Group: server}, st)
	for _, id := range ids {
		assert.Equal(t, server, own(t, id), "the program of a pane is in the group of the server")
	}
	_, err = os.Stat(pane)
	assert.ErrorIs(t, err, os.ErrNotExist, "the group of the pane is gone")
}

// fake is a machine in a directory of the test: the processes and the control groups are files there.
type fake struct {
	machine
	t *testing.T
}

func newFake(t *testing.T) fake {
	dir := t.TempDir()
	f := fake{machine{
		proc: filepath.Join(dir, "proc"), mount: filepath.Join(dir, "cgroup"),
		booted: filepath.Join(dir, "booted"), linger: filepath.Join(dir, "linger"),
	}, t}
	for _, made := range []string{f.proc, f.mount, f.booted, f.linger} {
		require.NoError(t, os.MkdirAll(made, 0o755))
	}
	f.write(filepath.Join(f.mount, "cgroup.procs"), "")
	return f
}

func (f fake) write(path, text string) {
	require.NoError(f.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(f.t, os.WriteFile(path, []byte(text), 0o644))
}

// process puts a process in a group. Its name can hold what a line of the kernel is split at.
func (f fake) process(pid, parent int, group string) {
	dir := filepath.Join(f.proc, strconv.Itoa(pid))
	f.write(filepath.Join(dir, "cgroup"), "1:name=systemd:/old\n0::"+group+"\n")
	f.write(filepath.Join(dir, "stat"), strconv.Itoa(pid)+" (a) b) S "+strconv.Itoa(parent)+" 1 1 0\n")
}

// group makes a group with files in it.
func (f fake) group(path string, files map[string]string) string {
	dir := filepath.Join(f.mount, path)
	f.write(filepath.Join(dir, "cgroup.procs"), "")
	for name, text := range files {
		f.write(filepath.Join(dir, name), text)
	}
	return dir
}

func TestWhatCanEndAProcessWithItsWholeControlGroup(t *testing.T) {
	who, err := user.Current()
	require.NoError(t, err)
	figures := map[string]string{"memory.current": "1"}
	for name, c := range map[string]struct {
		group string
		make  func(f fake)
		risk  string
	}{
		"the root group is never ended": {group: "/"},
		"a group with memory figures and no group inside it is one oomd picks": {
			group: "/app.slice/term.scope",
			make:  func(f fake) { f.group("/app.slice/term.scope", figures) },
			risk:  "systemd-oomd ends the whole control group /app.slice/term.scope when memory runs short, and gmux with it",
		},
		"a machine systemd does not run ends no group": {
			group: "/app.slice/term.scope",
			make: func(f fake) {
				f.group("/app.slice/term.scope", figures)
				require.NoError(t, os.Remove(f.booted))
			},
		},
		"a group with no memory figures is one oomd cannot rank": {
			group: "/app.slice/run.scope/gmux-server",
			make: func(f fake) {
				f.group("/app.slice/run.scope", figures)
				f.group("/app.slice/run.scope/gmux-server", nil)
			},
		},
		"a group with a group inside it is passed by": {
			group: "/app.slice/run.scope",
			make: func(f fake) {
				f.group("/app.slice/run.scope", figures)
				f.group("/app.slice/run.scope/inside", nil)
			},
		},
		"a group the kernel ends together is one oomd picks": {
			group: "/app.slice/run.scope/gmux-server",
			make: func(f fake) {
				f.group("/app.slice", map[string]string{"memory.oom.group": "1\n"})
				f.group("/app.slice/run.scope/gmux-server", nil)
			},
			risk: "systemd-oomd ends the whole control group /app.slice when memory runs short, and gmux with it",
		},
		"the systemd of a user ends with the last sign-out": {
			group: "/user.slice/user@1000.service/run.scope/gmux-server",
			make:  func(f fake) { f.group("/user.slice/user@1000.service/run.scope/gmux-server", nil) },
			risk:  "systemd ends gmux when you sign out of this machine",
		},
		"the systemd of a user who lingers stays": {
			group: "/user.slice/user@1000.service/run.scope/gmux-server",
			make: func(f fake) {
				f.group("/user.slice/user@1000.service/run.scope/gmux-server", nil)
				f.write(filepath.Join(f.linger, who.Username), "")
			},
		},
	} {
		f := newFake(t)
		f.process(7, 1, c.group)
		if c.make != nil {
			c.make(f)
		}
		assert.Equal(t, Standing{Group: c.group, Risk: c.risk}, f.stand("7"), name)
	}
	f := newFake(t)
	assert.Equal(t, Standing{}, f.stand("7"), "a system with no control groups names none")
	assert.True(t, Standing{}.Free())
	assert.True(t, Standing{Group: "/"}.Free())
	assert.False(t, Standing{Group: "/a"}.Free())
}

func TestTheFamilyOfAProcessIsAllThatDescendsFromIt(t *testing.T) {
	f := newFake(t)
	f.process(10, 1, "/")
	f.process(11, 10, "/")
	f.process(12, 11, "/")
	f.process(13, 10, "/")
	f.process(20, 1, "/")
	assert.ElementsMatch(t, []int{10, 11, 12, 13}, f.family(10))
	assert.Equal(t, []int{20}, f.family(20))
}

// A server that shares its group. That server is as one a terminal started, asks systemd for a scope of its own
// that holds it and the programs of its panes. It then keeps to a group with no memory figures there, and asks
// systemd to outlive the last sign-out.
func TestAServerThatSharesItsGroupAsksSystemdForAScopeOfItsOwn(t *testing.T) {
	t.Serial("the test puts its own systemd in the place of the one of the machine")
	self := os.Getpid()
	f := newFake(t)
	shared := "/user.slice/user@1000.service/app.slice/snap.term.scope"
	f.group(shared, map[string]string{"memory.current": "1", "cgroup.procs": "5\n" + strconv.Itoa(self) + "\n90\n"})
	f.process(5, 1, shared)
	f.process(self, 5, shared)
	f.process(90, self, shared)
	require.NotEmpty(t, f.stand(strconv.Itoa(self)).Risk, "the group of the terminal is one oomd picks")

	scope := "/user.slice/user@1000.service/app.slice/gmux-1.scope"
	var asked [][]string
	oldScope, oldKeep := startScope, keepSystemd
	t.Cleanup(func() { startScope, keepSystemd = oldScope, oldKeep })
	startScope = func(pids []string) error {
		asked = append(asked, pids)
		f.group(scope, map[string]string{"memory.current": "1", "cgroup.procs": strings.Join(pids, "\n") + "\n"})
		for _, pid := range pids {
			f.write(filepath.Join(f.proc, pid, "cgroup"), "0::"+scope+"\n")
		}
		return nil
	}
	kept := 0
	keepSystemd = func() { kept++ }

	_, err := f.ownGroup()
	require.NoError(t, err)
	assert.Equal(t, [][]string{{strconv.Itoa(self), "90"}}, asked, "the server and the program of its pane move together")
	entered, err := os.ReadFile(filepath.Join(f.mount, scope, serverGroup, "cgroup.procs"))
	require.NoError(t, err)
	assert.Equal(t, strconv.Itoa(self), string(entered), "the server enters a group of its own in the scope")
	control, err := os.ReadFile(filepath.Join(f.mount, scope, "cgroup.subtree_control"))
	require.NoError(t, err)
	assert.Equal(t, "-memory", string(control), "the groups of the scope get no memory figures")
	assert.Equal(t, 1, kept, "the systemd of the user is asked to outlive the last sign-out")

	// A systemd that gives no scope leaves the server where it is, and the error says so.
	g := newFake(t)
	g.group(shared, map[string]string{"memory.current": "1", "cgroup.procs": "5\n" + strconv.Itoa(self) + "\n"})
	g.process(5, 1, shared)
	g.process(self, 5, shared)
	startScope = func([]string) error { return errors.New("no bus") }
	st, err := g.ownGroup()
	require.ErrorContains(t, err, "systemd gave it no scope of its own: no bus")
	assert.Equal(t, shared, st.Group)
	assert.NotEmpty(t, st.Risk, "the server is still where oomd picks it")
	_, err = os.Stat(filepath.Join(g.mount, shared, serverGroup))
	assert.ErrorIs(t, err, os.ErrNotExist, "it makes no group in a scope that is not its own")
}
