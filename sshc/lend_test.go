package sshc

import (
	"fmt"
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
	"github.com/wow-look-at-my/go-tmux/pty"
)

// lentTo makes a connection that lends itself, and takes the key away: an ssh then reaches the host only over it.
func lentTo(t *testing.T, sshd *sshtest.Server, lines ...string) (c *Conn, socket string, ssh func(args ...string) *exec.Cmd) {
	t.Helper()
	socket = filepath.Join(sshd.Dir, "cm")
	config := sshd.Config(append([]string{"ControlMaster auto", "ControlPath " + socket}, lines...)...)
	c, err := dial(t, config, "t", Options{Lend: true})
	require.NoError(t, err)
	require.True(t, c.Lends())
	require.NoError(t, os.Remove(sshd.Key))
	return c, socket, func(args ...string) *exec.Cmd {
		return exec.CommandContext(t.Context(), "ssh", append([]string{"-F", config}, args...)...)
	}
}

func TestEachSSHOfTheUserRunsOnAConnectionThatIsLent(t *testing.T) {
	sshd := sshtest.Start(t, "AcceptEnv GMUX_*", "Subsystem upper /usr/bin/tr a-z A-Z")
	c, socket, ssh := lentTo(t, sshd, "Compression yes", "SetEnv GMUX_SET=configured", "SendEnv GMUX_SENT")
	t.Setenv("GMUX_SENT", "sent")

	cmd := ssh("t", `cat; echo "$GMUX_SET $GMUX_SENT"; echo why >&2; exit 3`)
	cmd.Stdin = strings.NewReader("typed\n")
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.Output()
	assert.Equal(t, "typed\nconfigured sent\n", string(out))
	assert.Equal(t, "why\n", said.String())
	var status *exec.ExitError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, 3, status.ExitCode())

	long := strings.Repeat("0123456789abcdef", 128<<10)
	cmd = ssh("t", "cat")
	cmd.Stdin = strings.NewReader(long)
	out, err = cmd.Output()
	require.NoError(t, err)
	assert.True(t, string(out) == long, "%d bytes of %d", len(out), len(long))

	for want, args := range map[string][]string{"shell\n": {"-T", "t"}, "ECHO SHELL\n": {"-s", "t", "upper"}} {
		cmd = ssh(args...)
		cmd.Stdin = strings.NewReader("echo shell\n")
		out, err = cmd.Output()
		require.NoError(t, err)
		assert.Contains(t, string(out), want)
	}
	cmd = ssh("-W", fmt.Sprintf("127.0.0.1:%d", sshd.Port), "t")
	out, err = cmd.Output()
	require.NoError(t, err)
	assert.Contains(t, string(out), "SSH-2.0-")

	cmd = ssh("-O", "proxy", "t", `cat; echo why >&2; exit 5`)
	cmd.Stdin = strings.NewReader(long)
	said.Reset()
	cmd.Stderr = &said
	out, err = cmd.Output()
	require.ErrorAs(t, err, &status)
	assert.Equal(t, 5, status.ExitCode())
	// The ssh of a Mac says first that its socket takes no option of TCP.
	assert.True(t, strings.HasSuffix(said.String(), "why\n"), said.String())
	assert.True(t, string(out) == long, "%d bytes of %d", len(out), len(long))
	// The status comes long after the end of the output.
	require.ErrorAs(t, ssh("-O", "proxy", "t", "exec >/dev/null 2>&1; sleep 0.3; exit 6").Run(), &status)
	assert.Equal(t, 6, status.ExitCode())
	// An older ssh does not know the word.
	if out, err = ssh("-O", "conninfo", "t").CombinedOutput(); !strings.Contains(string(out), "Invalid multiplex command") {
		require.NoError(t, err, string(out))
		assert.Contains(t, string(out), fmt.Sprintf("-> 127.0.0.1:%d", sshd.Port))
		assert.Contains(t, string(out), "compression zlib@openssh.com")
		assert.Contains(t, string(out), "compressed ")
	}

	info, err := os.Stat(socket)
	require.NoError(t, err)
	assert.EqualValues(t, 0o600, info.Mode().Perm())
	assert.Eventually(t, func() bool { return c.Lent() == 0 }, wait, 10*time.Millisecond)
	assert.Equal(t, 1, sshd.Logins(), "every ssh was on the one connection")

	// The word to end takes away what is lent. The connection is of gmux.
	require.NoError(t, ssh("-O", "check", "t").Run())
	require.NoError(t, ssh("-O", "exit", "t").Run())
	assert.NoFileExists(t, socket)
	assert.True(t, c.Live())
	assert.False(t, c.Lends())
	answer, _, _ := run(t, c, "echo here", "")
	assert.Equal(t, "here\n", answer)
}

func TestAnSSHOnALentConnectionHasItsTerminal(t *testing.T) {
	sshd := sshtest.Start(t)
	_, _, ssh := lentTo(t, sshd)
	cmd := ssh("-t", "t", "stty size; echo ready; read line; stty size; echo \"$TERM $line\"; cat")
	p, err := pty.Start(pty.Command{Path: cmd.Path, Args: cmd.Args[1:], Env: append(os.Environ(), "TERM=xterm"), Cols: 91, Rows: 17})
	require.NoError(t, err)
	defer p.Close()
	shown := &typed{}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := p.Read(b)
			_, _ = shown.Write(b[:n])
			if err != nil {
				return
			}
		}
	}()
	sees := func(text string) {
		t.Helper()
		require.Eventually(t, func() bool { return strings.Contains(shown.said(), text) }, wait, 10*time.Millisecond, text)
	}
	sees("ready")
	assert.Contains(t, shown.said(), "17 91")
	require.NoError(t, p.Resize(80, 25, 0, 0))
	time.Sleep(200 * time.Millisecond)
	_, err = p.Write([]byte("typed\r"))
	require.NoError(t, err)
	sees("25 80")
	sees("xterm typed")
	// Marks are one, and a mark with a dot leaves.
	_, err = p.Write([]byte("~~one\r"))
	require.NoError(t, err)
	sees("~one")
	assert.NotContains(t, shown.said(), "~~one")
	_, err = p.Write([]byte("~."))
	require.NoError(t, err)
	select {
	case <-p.Done():
	case <-time.After(wait):
		t.Fatal("the session goes on")
	}
}

func TestAnSSHOpensAndEndsPortsOnALentConnection(t *testing.T) {
	sshd := sshtest.Start(t)
	c, _, ssh := lentTo(t, sshd)
	local, target := freePort(t), fmt.Sprintf(":127.0.0.1:%d", sshd.Port)
	there := fmt.Sprintf("%d%s", local, target)
	reach := func(port string) error {
		conn, err := net.Dial("tcp", "127.0.0.1:"+port)
		if err == nil {
			assert.Equal(t, "SSH-2.0-", banner(t, conn, nil))
		}
		return err
	}
	require.NoError(t, ssh("-O", "forward", "-L", there, "t").Run())
	require.NoError(t, ssh("-O", "forward", "-L", there, "t").Run(), "it is open already")
	require.NoError(t, reach(fmt.Sprint(local)))
	assert.Equal(t, 1, c.Lent(), "a port is a use")
	out, err := ssh("-O", "forward", "-R", "0"+target, "t").Output()
	require.NoError(t, err)
	remote := strings.TrimSpace(string(out))
	require.NoError(t, reach(remote))

	require.NoError(t, ssh("-O", "cancel", "-L", there, "t").Run())
	require.Error(t, reach(fmt.Sprint(local)))
	out, _ = ssh("-O", "cancel", "-L", there, "t").CombinedOutput()
	assert.Contains(t, string(out), "port not forwarded")
	require.NoError(t, ssh("-O", "cancel", "-R", remote+target, "t").Run())
	require.Error(t, reach(remote))
	assert.Zero(t, c.Lent())
	require.NoError(t, ssh("-O", "stop", "t").Run())
	require.Error(t, ssh("-O", "check", "t").Run())
	assert.False(t, c.Lends())
	assert.True(t, c.Live())
}

func TestAConnectionIsLentOnlyWhereTheConfigAndTheSocketLeaveRoom(t *testing.T) {
	sshd := sshtest.Start(t)
	socket := filepath.Join(sshd.Dir, "cm")
	try := func(lines ...string) *Conn {
		c, err := dial(t, sshd.Config(lines...), "t", Options{Lend: true})
		require.NoError(t, err)
		return c
	}
	assert.False(t, try("ControlPath "+socket).Lends(), "no ControlMaster")
	assert.False(t, try("ControlMaster auto").Lends(), "no ControlPath")
	// A socket nobody listens on is left from a master that crashed.
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	require.NoError(t, err)
	stale.SetUnlinkOnClose(false)
	stale.Close()
	first := try("ControlMaster auto", "ControlPath "+socket)
	assert.True(t, first.Lends())
	assert.False(t, try("ControlMaster auto", "ControlPath "+socket).Lends(), "the first has it")
	first.Close()
	<-first.Done()
	assert.NoFileExists(t, socket)
	require.NoError(t, os.WriteFile(socket, []byte("mine"), 0o600))
	assert.False(t, try("ControlMaster auto", "ControlPath "+socket).Lends(), "a file of the user stays")
	assert.Equal(t, "mine", read(t, socket))

	// With ask, the user allows each use.
	require.NoError(t, os.Remove(socket))
	answer := filepath.Join(sshd.Dir, "answer")
	program := keep(t, "#!/bin/sh\ncat '"+answer+"'\n")
	require.NoError(t, os.Chmod(program, 0o700))
	t.Setenv("SSH_ASKPASS", program)
	config := []string{"ControlMaster autoask", "ControlPath " + socket}
	require.True(t, try(config...).Lends())
	for word, fine := range map[string]bool{"yes": true, "no": false} {
		require.NoError(t, os.WriteFile(answer, []byte(word), 0o600))
		out, err := exec.Command("ssh", "-F", sshd.Config(append(config, "IdentityFile none")...), "t", "echo in").CombinedOutput()
		assert.Equal(t, fine, err == nil, "%s: %s", word, out)
	}
}
