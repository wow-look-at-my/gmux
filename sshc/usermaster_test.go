package sshc

import (
	"bytes"
	"fmt"
	"io"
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
	sshd := sshtest.Start(t, "AcceptEnv GMUX_*", "X11Forwarding yes", "XAuthLocation /usr/bin/true")
	t.Setenv("DISPLAY", ":7")
	socket := lend(t, rawKey(t, sshd.Stranger()))
	t.Setenv("SSH_AUTH_SOCK", socket)
	config, runs := shares(t, sshd, "SetEnv GMUX_SET=configured", "ForwardAgent yes", "ForwardX11 yes", "ForwardX11Trusted yes")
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

	out, _, _ = run(t, c, `echo "$DISPLAY"`, "")
	assert.Contains(t, out, ":", "the host has a display through the master")

	shown := &typed{}
	typing, keys := io.Pipe()
	s, err := c.Start("stty size; read line; stty size; echo \"$TERM $line\"; exit 4", typing, shown, shown, &Terminal{Name: "xterm", Cols: 91, Rows: 17})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(shown.said(), "17 91") }, wait, 10*time.Millisecond)
	require.NoError(t, s.Resize(80, 25))
	_, err = keys.Write([]byte("typed\n"))
	require.NoError(t, err)
	assert.Equal(t, 4, s.Wait())
	assert.Contains(t, shown.said(), "25 80")
	assert.Contains(t, shown.said(), "xterm typed")

	c.Close()
	<-c.Done()
	assert.False(t, c.Live())
	assert.True(t, runs(), "the connection of the user is still there")
	assert.Equal(t, 1, sshd.Logins())
}

// banner reads the first word of an sshd at the end of a connection.
func banner(t *testing.T, conn net.Conn, err error) string {
	t.Helper()
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(wait)))
	word := make([]byte, 8)
	_, err = io.ReadFull(conn, word)
	require.NoError(t, err)
	return string(word)
}

func TestTheMasterOfTheUserOpensThePortsOfTheConfig(t *testing.T) {
	sshd := sshtest.Start(t)
	_, runs := shares(t, sshd)
	local, socks := freePort(t), freePort(t)
	socket, target := filepath.Join(sshd.Dir, "fw"), fmt.Sprintf(" 127.0.0.1:%d", sshd.Port)
	lines := []string{
		"ControlPath " + filepath.Join(sshd.Dir, "cm-%p"), fmt.Sprintf("LocalForward %d", local) + target, "LocalForward " + socket + target,
		"RemoteForward 0" + target, fmt.Sprintf("DynamicForward %d", socks),
	}
	var log []string
	o := Options{Wait: wait, Forwards: true, Logf: func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) }}
	c, err := dialMaster(t, sshd.Config(append(lines, "ExitOnForwardFailure yes")...), o)
	require.NoError(t, err)
	require.Len(t, log, 1)
	var remote, to int
	_, err = fmt.Sscanf(log[0], "t: Allocated port %d for remote forward to 127.0.0.1:%d", &remote, &to)
	require.NoError(t, err, log[0])
	assert.Equal(t, sshd.Port, to)
	c.Close()

	// The ports stay with the connection of the user, as after an ssh that shared it.
	for _, place := range []string{fmt.Sprint(local), fmt.Sprint(remote)} {
		conn, err := net.Dial("tcp", "127.0.0.1:"+place)
		assert.Equal(t, "SSH-2.0-", banner(t, conn, err))
	}
	conn, err := net.Dial("unix", socket)
	assert.Equal(t, "SSH-2.0-", banner(t, conn, err))
	conn, err = net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", socks))
	require.NoError(t, err)
	_, err = conn.Write([]byte{4, 1, byte(sshd.Port >> 8), byte(sshd.Port), 127, 0, 0, 1, 0})
	require.NoError(t, err)
	granted := make([]byte, 8)
	_, err = io.ReadFull(conn, granted)
	require.NoError(t, err)
	assert.EqualValues(t, 90, granted[1])
	assert.Equal(t, "SSH-2.0-", banner(t, conn, nil))

	// Ports that are open already are no failure. One that something else holds is.
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer taken.Close()
	lines = append(lines, fmt.Sprintf("LocalForward 127.0.0.1:%d", taken.Addr().(*net.TCPAddr).Port)+target)
	log = nil
	_, err = dialMaster(t, sshd.Config(lines...), o)
	require.NoError(t, err)
	assert.Contains(t, strings.Join(log, "\n"), "Warning: the forward of 127.0.0.1:")
	_, err = dialMaster(t, sshd.Config(append(lines, "ExitOnForwardFailure yes")...), o)
	kindIs(t, err, Network)
	assert.True(t, runs())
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
	sshd := sshtest.Start(t, "MaxSessions 2")
	config, runs := shares(t, sshd)
	c, err := dialMaster(t, config, Options{Wait: wait})
	require.NoError(t, err)
	s, err := c.Start("cat", neverEnds(t), &bytes.Buffer{}, &bytes.Buffer{}, nil)
	require.NoError(t, err)
	_, err = dialMaster(t, config, Options{Wait: wait})
	kindIs(t, err, Network)
	assert.ErrorContains(t, err, "opened no session")
	_, err = c.Start("true", nil, nil, nil, nil)
	assert.ErrorIs(t, err, ErrFull)
	s.Close()
	assert.True(t, runs())
}

func TestASharedConnectionEndsWhenItsHostGoesSilent(t *testing.T) {
	sshd := sshtest.Start(t)
	config, runs := shares(t, sshd)
	const alive = time.Second
	c, err := dialMaster(t, config, Options{Wait: wait, Alive: alive})
	require.NoError(t, err)
	// Nothing runs, and the host answers all the same.
	time.Sleep(3 * alive)
	require.True(t, c.Live())
	s, err := c.Start("cat", neverEnds(t), &bytes.Buffer{}, &bytes.Buffer{}, nil)
	require.NoError(t, err)
	// The session writes nothing, and the host answers all the same.
	time.Sleep(3 * alive)
	require.True(t, c.Live())
	wake := sshd.Stall()
	select {
	case <-c.Done():
	case <-time.After(wait):
		t.Fatal("the connection to a silent host never ended")
	}
	assert.Equal(t, lost, s.Wait())
	// Clients that leave with a question that has no answer do the master no harm.
	_, err = dialMaster(t, config, Options{Wait: 200 * time.Millisecond})
	kindIs(t, err, Network)
	assert.ErrorContains(t, err, "no answer in time")
	wake()
	require.Eventually(t, runs, wait, 50*time.Millisecond)
	again, err := dialMaster(t, config, Options{Wait: wait})
	if assert.NoError(t, err) {
		out, _, _ := run(t, again, "echo here", "")
		assert.Equal(t, "here\n", out)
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

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}
