package sshc

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// shares starts a control master as the user does, and takes the key away: only the master reaches the host then.
func shares(t *testing.T, sshd *sshtest.Server, lines ...string) (config string, runs func() bool) {
	t.Helper()
	config = sshd.Config(append([]string{"ControlMaster auto", "ControlPath " + filepath.Join(sshd.Dir, "cm-%p"), "ControlPersist 120"}, lines...)...)
	out, err := exec.Command("ssh", "-F", config, "-Nf", "t").CombinedOutput()
	require.NoError(t, err, "%s", out)
	t.Cleanup(func() { _ = exec.Command("ssh", "-F", config, "-O", "exit", "t").Run() })
	require.NoError(t, os.Remove(sshd.Key))
	return config, func() bool { return exec.Command("ssh", "-F", config, "-O", "check", "t").Run() == nil }
}

func dialMaster(t *testing.T, config string, o Options) (*Conn, error) {
	t.Helper()
	conf, err := sshconf.Resolve(t.Context(), []string{"-F", config}, "t")
	require.NoError(t, err)
	c, err := DialMaster(t.Context(), conf, o)
	if err == nil {
		t.Cleanup(c.Close)
	}
	return c, err
}

func TestSessionsRunOnTheConnectionOfTheUser(t *testing.T) {
	sshd := sshtest.Start(t, "AcceptEnv GMUX_*")
	socket := lend(t, rawKey(t, sshd.Stranger()))
	t.Setenv("SSH_AUTH_SOCK", socket)
	config, runs := shares(t, sshd, "SetEnv GMUX_SET=configured", "ForwardAgent yes")
	c, err := dialMaster(t, config, Options{Wait: wait})
	require.NoError(t, err)
	assert.True(t, c.Mastered())

	out, said, status := run(t, c, `cat; echo "$GMUX_SET"; echo why >&2; exit 3`, "typed\n")
	assert.Equal(t, "typed\nconfigured\n", out)
	assert.Equal(t, "why\n", said)
	assert.Equal(t, 3, status)
	long := strings.Repeat("0123456789abcdef", 256<<10)
	out, _, _ = run(t, c, "cat", long)
	assert.True(t, out == long, "the output is not the input: %d bytes of %d", len(out), len(long))
	out, _, _ = run(t, c, "ssh-add -l", "")
	assert.Contains(t, out, "SHA256:", "the agent answers through the master")

	var shown bytes.Buffer
	s, err := c.Start("read line; stty size", strings.NewReader("go\n"), &shown, &shown, &Terminal{Name: "xterm", Cols: 91, Rows: 17})
	require.NoError(t, err)
	assert.Zero(t, s.Wait())
	assert.Contains(t, shown.String(), "17 91")

	c.Close()
	<-c.Done()
	assert.False(t, c.Live())
	assert.True(t, runs(), "the connection of the user is still there")
	assert.Equal(t, 1, sshd.Logins())
}

func TestWithNoMasterThereIsNoConnectionToShare(t *testing.T) {
	sshd := sshtest.Start(t)
	path := filepath.Join(sshd.Dir, "cm")
	for _, line := range []string{"Compression no", "ControlPath none", "ControlPath " + path} {
		_, err := dialMaster(t, sshd.Config(line), Options{Wait: wait})
		assert.ErrorIs(t, err, ErrNoMaster, line)
	}
	_, err := dialMaster(t, sshd.Config("ControlPath ${GMUX_NOT_SET}/cm"), Options{Wait: wait})
	kindIs(t, err, Program)

	// This takes the connection and says nothing.
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	_, err = dialMaster(t, sshd.Config("ControlPath "+path), Options{Wait: 200 * time.Millisecond})
	kindIs(t, err, Network)
	assert.ErrorContains(t, err, "the control master")
}

func TestAHostThatTakesNoMoreSessionsLeavesTheMasterAlone(t *testing.T) {
	sshd := sshtest.Start(t, "MaxSessions 1")
	config, runs := shares(t, sshd)
	c, err := dialMaster(t, config, Options{Wait: wait})
	require.NoError(t, err)
	s, err := c.Start("cat", neverEnds(t), &bytes.Buffer{}, &bytes.Buffer{}, nil)
	require.NoError(t, err)
	_, err = dialMaster(t, config, Options{Wait: wait})
	kindIs(t, err, Network)
	assert.ErrorContains(t, err, "takes no session")
	_, err = c.Start("true", nil, nil, nil, nil)
	assert.ErrorIs(t, err, ErrFull)
	s.Close()
	assert.True(t, runs())
}

func TestASharedConnectionEndsWhenItsHostGoesSilent(t *testing.T) {
	sshd := sshtest.Start(t)
	config, _ := shares(t, sshd)
	const alive = time.Second
	c, err := dialMaster(t, config, Options{Wait: wait, Alive: alive})
	require.NoError(t, err)
	// Nothing runs, so nothing asks the host, and the connection stays.
	time.Sleep(2 * alive)
	require.True(t, c.Live())
	_, err = c.Start("cat", neverEnds(t), &bytes.Buffer{}, &bytes.Buffer{}, nil)
	require.NoError(t, err)
	// The session writes nothing, and the host answers all the same.
	time.Sleep(2 * alive)
	require.True(t, c.Live())
	sshd.Freeze()
	select {
	case <-c.Done():
	case <-time.After(wait):
		t.Fatal("the connection to a silent host never ended")
	}
}

// neverEnds is an input that stays open for the test.
func neverEnds(t *testing.T) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		w.Close()
		r.Close()
	})
	return r
}
