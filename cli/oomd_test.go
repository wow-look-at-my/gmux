package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// oomdImage is the Ubuntu release whose own systemd-oomd the test runs.
const oomdImage = "ubuntu:22.04"

// containers reports whether this machine runs a container whose first process is systemd, with the control
// groups oomd needs. A Linux runner of the project does, so a runner that does not fails the test.
func containers(t *testing.T) bool {
	t.Helper()
	if runtime.GOOS != "linux" {
		return false
	}
	_, unified := os.Stat("/sys/fs/cgroup/cgroup.controllers")
	out, err := exec.Command("docker", "info").CombinedOutput()
	runs := err == nil && unified == nil
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		require.True(t, runs, "this runner runs no container for the test: %v, %v: %s", unified, err, out)
	}
	return runs
}

// The systemd-oomd of the release runs for real, in a container whose first process is the systemd of that
// release. A gmux server with a pane stands in a slice oomd watches, under memory pressure that stays. oomd ends
// the group beside the server, the kind a terminal has, a couple of times. It never ends the server or its pane.
func TestTheOomdOfTheReleaseEndsTheGroupBesideTheServerAndNeverTheServer(t *testing.T) {
	if !containers(t) {
		t.Skip("this machine runs no container with a systemd in it")
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	script, err := filepath.Abs(filepath.Join("testdata", "oomd.sh"))
	require.NoError(t, err)
	name := "gmux-oomd-" + strconv.Itoa(os.Getpid())
	docker := func(args ...string) (string, error) {
		out, err := exec.Command("docker", args...).CombinedOutput()
		return string(out), err
	}
	// The container has its own tree of control groups, and may write to it as a machine may.
	out, err := docker("run", "-d", "--name", name, "--privileged", "--cgroupns=private", "--tmpfs", "/run", "--tmpfs", "/run/lock",
		"-e", "container=docker", "--stop-signal", "SIGRTMIN+3", "-v", exe+":/gmux:ro", "-v", script+":/oomd.sh:ro",
		oomdImage, "sh", "/oomd.sh", "boot")
	require.NoError(t, err, "%s", out)
	t.Cleanup(func() { _, _ = docker("rm", "-f", name) })
	// The container installs systemd first, and its first process then becomes systemd.
	booted := assert.Eventually(t, func() bool {
		_, err := docker("exec", name, "test", "-d", "/run/systemd/system")
		return err == nil
	}, 5*time.Minute, time.Second)
	if !booted {
		logs, _ := docker("logs", name)
		require.FailNow(t, "systemd never ran the container", "%s", logs)
	}

	// The test binary can hold the tests of several packages. It reads which it is from its environment.
	run := []string{"exec"}
	for _, pair := range os.Environ() {
		if strings.HasPrefix(pair, "GO_TEST_UNIT") {
			run = append(run, "-e", pair)
		}
	}
	said, err := docker(append(run, name, "sh", "/oomd.sh", strconv.Itoa(os.Getuid()))...)
	t.Logf("%s", said)
	require.NoError(t, err, "%s", said)
	assert.Contains(t, said, "release: Ubuntu 22.04", "the release of the report")
	assert.Contains(t, said, "oomd ended the group first", "oomd acts on the slice, so its choice is a choice")
	assert.Contains(t, said, "the server and its pane are alive after the wait of oomd")
	assert.Contains(t, said, "oomd ended the group second", "oomd takes the group beside the server again")
	assert.Contains(t, said, "oomd-test: PASSED")
}
