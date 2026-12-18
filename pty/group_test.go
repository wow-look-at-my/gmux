package pty

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// groupOfItsOwn moves this process into a new control group, alone, and returns the group and its path as the
// kernel says it. The process goes back when the test ends. A machine that lets this user make no group has none.
func groupOfItsOwn(t *testing.T) (dir, path string) {
	t.Helper()
	pid := strconv.Itoa(os.Getpid())
	for _, mount := range []string{groupMount, filepath.Join(groupMount, "unified")} {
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
			groups.dir = ""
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

func TestAProgramOfAPaneStartsInAGroupOfItsOwnAndTheServerKeepsToItsOwn(t *testing.T) {
	t.Serial("the test moves this process between control groups")
	dir, path := groupOfItsOwn(t)

	got, err := ownGroup(dir)
	require.NoError(t, err)
	assert.Equal(t, dir, got)
	assert.Equal(t, path+"/"+serverGroup, own(t, "self"), "the server is in a group of its own")

	// The shell says its group from its first instruction, and so does what it starts at once.
	script := `while read line; do case $line in 0::*) echo "shell=$line.";; esac; done </proc/self/cgroup; echo "child=$(grep ^0:: /proc/self/cgroup)."`
	p, err := Start(shell(script))
	require.NoError(t, err)
	defer p.Close()
	out := drain(t, p)
	pane := "0::" + path + "/" + paneGroup + strconv.Itoa(os.Getpid()) + "-1"
	assert.Contains(t, out, "shell="+pane+".")
	assert.Contains(t, out, "child="+pane+".", "what the program starts is in its group")
	assert.Equal(t, path+"/"+serverGroup, own(t, "self"), "the server is back in its own group")

	second, err := Start(shell("cat /proc/self/cgroup"))
	require.NoError(t, err)
	defer second.Close()
	assert.Contains(t, drain(t, second), paneGroup+strconv.Itoa(os.Getpid())+"-2", "each program has a group of its own")
	// The group of a program that ended goes when a later program starts.
	first := filepath.Join(dir, paneGroup+strconv.Itoa(os.Getpid())+"-1")
	require.Eventually(t, func() bool {
		later, err := Start(shell("true"))
		require.NoError(t, err)
		drain(t, later)
		later.Close()
		_, err = os.Stat(first)
		return os.IsNotExist(err)
	}, 5*time.Second, 20*time.Millisecond, "the group of the first program never went")

	// A server that replaced its own program finds the group the server before it made.
	groups.dir = ""
	got, err = ownGroup(filepath.Join(dir, serverGroup))
	require.NoError(t, err)
	assert.Equal(t, dir, got)
}

func TestAProcessThatSharesItsGroupKeepsToIt(t *testing.T) {
	t.Serial("the test reads the control group this process shares with the other tests")
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte("1\n"+strconv.Itoa(os.Getpid())+"\n"), 0o644))
	_, err := ownGroup(dir)
	require.ErrorContains(t, err, "other processes share")
	_, err = os.Stat(filepath.Join(dir, serverGroup))
	assert.ErrorIs(t, err, os.ErrNotExist, "it makes no group")
	assert.Empty(t, groups.dir)
}
