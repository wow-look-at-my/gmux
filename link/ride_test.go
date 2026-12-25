package link

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

// shortDir is a directory whose path leaves room for a socket.
func shortDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "rd")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// masterOf is the transport to the host of an sshd, with a control master that runs.
func masterOf(t *testing.T, sshd *sshtest.Server, lines ...string) Transport {
	transport := Transport{
		Kind: "ssh", Dest: "t", SSH: []string{"ssh", "-F", sshd.Config(lines...)},
		Master: filepath.Join(shortDir(t), "m"), Persist: time.Minute,
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	assert.False(t, transport.MasterRuns(ctx), "no master runs before the first connection")
	_, err := transport.Once(ctx, []string{"true"}, "")
	require.NoError(t, err)
	require.True(t, transport.MasterRuns(ctx))
	t.Cleanup(func() {
		argv := append(transport.ssh(), "-O", "exit", "t")
		_, _ = Transport{Kind: "local"}.Once(context.Background(), argv, "")
	})
	return transport
}

func TestARideRunsACommandOnTheMasterAndStartsNoSSH(t *testing.T) {
	sshd := sshtest.Start(t)
	transport := masterOf(t, sshd)
	// Nothing can start this ssh, so only the socket of the master reaches the host.
	transport.SSH = []string{filepath.Join(t.TempDir(), "no-ssh")}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	out, err := transport.Ride(ctx, []string{"printf", "%s|", "two words", "it's", "$HOME", ""}, "")
	require.NoError(t, err)
	assert.Equal(t, "two words|it's|$HOME||", out)

	long := strings.Repeat("0123456789abcdef", 64<<10)
	out, err = transport.Ride(ctx, []string{"cat"}, long)
	require.NoError(t, err)
	assert.True(t, out == long, "the output is not the input: %d bytes of %d", len(out), len(long))

	out, err = transport.Ride(ctx, []string{"sh", "-c", "echo some; echo why >&2; exit 3"}, "")
	var failed *OnceError
	require.ErrorAs(t, err, &failed)
	assert.Equal(t, "some\n", out)
	assert.Equal(t, 3, failed.Status)
	assert.Equal(t, "why", failed.Message)

	brief, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	defer stop()
	began := time.Now()
	_, err = transport.Ride(brief, []string{"sleep", "60"}, "")
	require.ErrorAs(t, err, &failed)
	assert.Equal(t, Network, failed.Failure)
	assert.Equal(t, "no answer in time", failed.Message)
	assert.Less(t, time.Since(began), 5*time.Second)
	assert.Equal(t, 1, sshd.Logins())
}

func TestTheUsersConfigDecidesWhatARideTakesToTheHost(t *testing.T) {
	t.Setenv("GMUX_RIDE_SENT", "from here")
	t.Setenv("GMUX_RIDE_KEPT", "not for the host")
	sshd := sshtest.Start(t, "AcceptEnv GMUX_RIDE_*")
	transport := masterOf(t, sshd, "SendEnv GMUX_RIDE_SENT", "SetEnv GMUX_RIDE_SET=configured")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ask := []string{"sh", "-c", `echo "$GMUX_RIDE_SENT|$GMUX_RIDE_SET|$GMUX_RIDE_KEPT|${SSH_AUTH_SOCK:+agent}"`}
	rode, err := transport.Ride(ctx, ask, "")
	require.NoError(t, err)
	assert.Equal(t, "from here|configured||\n", rode)
	ran, err := transport.Once(ctx, ask, "")
	require.NoError(t, err)
	assert.Equal(t, ran, rode, "a ride and an ssh take different things to the host")
}

// fakeMaster listens where a control master does and sends the greeting given. It answers nothing else.
func fakeMaster(t *testing.T, greeting []byte) (socket string) {
	socket = filepath.Join(shortDir(t), "m")
	ln, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write(greeting)
			go func() { _, _ = io.Copy(io.Discard, conn) }()
		}
	}()
	return socket
}

// greeting is a hello with the version of the protocol.
var greeting = []byte{0, 0, 0, 8, 0, 0, 0, 1, 0, 0, 0, 4}

func TestAMasterThatGivesNoAnswerRunsAndCarriesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		greeting []byte
		runs     bool
	}{
		"greets":           {greeting, true},
		"silent":           {nil, true},
		"another protocol": {[]byte{0, 0, 0, 8, 0, 0, 0, 1, 0, 0, 0, 9}, false},
	} {
		transport := Transport{Kind: "ssh", Dest: "t", Master: fakeMaster(t, c.greeting)}
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		assert.Equal(t, c.runs, transport.MasterRuns(ctx), name)
		_, err := transport.Ride(ctx, []string{"true"}, "")
		cancel()
		var failed *OnceError
		require.True(t, errors.As(err, &failed), name)
		assert.Equal(t, Network, failed.Failure, name)
	}
	assert.False(t, Transport{Kind: "ssh", Dest: "t"}.MasterRuns(t.Context()), "a host with no master of gmux's has none to ask")
	assert.False(t, Transport{Kind: "local"}.MasterRuns(t.Context()))
}

func TestALinkRidesTheMasterWithNoSSHOfItsOwn(t *testing.T) {
	sshd := sshtest.Start(t)
	transport := masterOf(t, sshd)
	transport.SSH = []string{filepath.Join(t.TempDir(), "no-ssh")}
	r := newRig(t, script(t, "up.sh"), Options{Gate: NewGate()})
	r.link.o.Transport = transport
	r.link.Connect()
	r.waitFor("up", phase(Up))
	assert.Zero(t, r.link.pid(), "the link started a program")
	assert.Equal(t, 1, sshd.Logins())

	// Ctrl-C in the console ends the session, as it ends an ssh.
	r.link.Console().Input([]byte{ctrlC})
	r.waitFor("retrying", phase(Retrying))
}
