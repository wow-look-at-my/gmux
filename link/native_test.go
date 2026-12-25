package link

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

// ownSSH is the transport of gmux's own ssh to the host of an sshd. No ssh program stands behind it.
func ownSSH(t *testing.T, config string, persist time.Duration) Transport {
	n := NewNative("t", []string{"ssh", "-F", config}, "t", Uses{}, persist, t.Logf)
	return Transport{Kind: "ssh", Dest: "t", SSH: []string{filepath.Join(t.TempDir(), "no-ssh")}, Native: n}
}

// lockedKey is a copy of the key of an sshd with a passphrase on it.
func lockedKey(t *testing.T, sshd *sshtest.Server, word string) string {
	text, err := os.ReadFile(sshd.Key)
	require.NoError(t, err)
	path := filepath.Join(sshd.Dir, "locked")
	require.NoError(t, os.WriteFile(path, text, 0o600))
	out, err := exec.Command("ssh-keygen", "-q", "-p", "-P", "", "-N", word, "-f", path).CombinedOutput()
	require.NoError(t, err, "%s", out)
	return path
}

func TestALinkOfGmuxsOwnSSHAsksOnItsConsole(t *testing.T) {
	sshd := sshtest.Start(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	transport := ownSSH(t, sshd.Config("IdentityFile "+lockedKey(t, sshd, "sésame")), time.Minute)
	r := newRig(t, script(t, "up.sh"), Options{Gate: NewGate()})
	r.link.o.Transport = transport
	r.link.Connect()
	r.waitFor("prompting", prompting)
	assert.Contains(t, r.link.State().Message, "Enter passphrase for key")
	// The user takes a wrong letter back.
	r.link.Console().Input([]byte("séx\x7f\x7fésame\r"))
	r.waitFor("up", phase(Up))
	assert.NotContains(t, r.link.Console().Text(), "same", "the passphrase shows")
	assert.Zero(t, r.link.pid(), "the link started a program")

	// The rest rides that connection.
	out, err := transport.Ride(t.Context(), []string{"echo", "two  words"}, "")
	require.NoError(t, err)
	assert.Equal(t, "two  words\n", out)
	out, err = transport.Once(t.Context(), []string{"cat"}, "fed")
	require.NoError(t, err)
	assert.Equal(t, "fed", out)
	assert.Equal(t, 1, sshd.Logins())
}

func TestOneConnectionHoldsThePortsOfTheConfig(t *testing.T) {
	sshd := sshtest.Start(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := ln.Addr().String()
	ln.Close()
	_, port, err := net.SplitHostPort(address)
	require.NoError(t, err)
	open := func() bool {
		conn, err := net.Dial("tcp", address)
		if err == nil {
			conn.Close()
		}
		return err == nil
	}
	config := sshd.Config(fmt.Sprintf("LocalForward %s 127.0.0.1:%d", port, sshd.Port))
	n := NewNative("t", []string{"ssh", "-F", config}, "t", Uses{Forwards: true}, 50*time.Millisecond, t.Logf)
	require.NoError(t, n.dial(t.Context(), nil, false))
	assert.True(t, open())
	require.NoError(t, n.dial(t.Context(), nil, false), "a second connection leaves the ports to the first")

	// The newest connection takes the session, and the ports stay for as long as it runs.
	in, feed := io.Pipe()
	s, err := n.session("exec cat", in, io.Discard, io.Discard)
	require.NoError(t, err)
	time.Sleep(1200 * time.Millisecond)
	assert.True(t, open(), "the ports closed while the host was in use")
	feed.Close()
	s.wait()
	require.Eventually(t, func() bool { return !open() }, wait, tick, "the ports outlive every use of the host")
	require.Eventually(t, func() bool { return !n.Live() }, wait, tick)
}

func TestAResizeWaitsForNoHost(t *testing.T) {
	sshd := sshtest.Start(t)
	up, start := filepath.Join(sshd.Dir, "up"), filepath.Join(sshd.Dir, "start")
	// The host falls silent between the sign-in and the start of the program.
	hold := "LocalCommand touch " + up + "; while [ ! -e " + start + " ]; do sleep 0.02; done"
	n := ownSSH(t, sshd.Config("PermitLocalCommand yes", hold), time.Minute).Native
	p, ctx := NewProgram("xterm-color", 70, 20, func([]byte) {})
	over := make(chan error, 1)
	go func() {
		_, err := p.Run(ctx, n, []string{"cat"})
		over <- err
	}()
	require.Eventually(t, func() bool { _, err := os.Stat(up); return err == nil }, wait, tick)
	sshd.Freeze()
	require.NoError(t, os.WriteFile(start, nil, 0o600))
	require.Eventually(t, func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.runs }, wait, tick)
	done := make(chan struct{})
	go func() {
		_ = p.Resize(91, 33)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(wait):
		t.Fatal("a silent host holds a resize, and the locks of its caller")
	}
	p.Close()
	assert.Error(t, <-over)
}

func TestCtrlCEndsASignInOfGmuxsOwnSSH(t *testing.T) {
	sshd := sshtest.Start(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	r := newRig(t, script(t, "up.sh"), Options{Gate: NewGate()})
	r.link.o.Transport = ownSSH(t, sshd.Config("IdentityFile "+lockedKey(t, sshd, "sesame")), time.Minute)
	r.link.Connect()
	r.waitFor("prompting", prompting)
	r.link.Console().Input([]byte{ctrlC})
	r.waitFor("retrying", phase(Retrying))
	r.waitFor("asking again", prompting)
	assert.Zero(t, sshd.Logins())
}

func TestAConnectionNobodyUsesCloses(t *testing.T) {
	sshd := sshtest.Start(t)
	transport := ownSSH(t, sshd.Config(), 50*time.Millisecond)
	assert.False(t, transport.MasterRuns(t.Context()))
	_, err := transport.Once(t.Context(), []string{"true"}, "")
	require.NoError(t, err)
	assert.True(t, transport.MasterRuns(t.Context()))
	require.Eventually(t, func() bool { return !transport.Native.Live() }, wait, tick, "the connection stayed")
	_, err = transport.Once(t.Context(), []string{"true"}, "")
	require.NoError(t, err)
	assert.Equal(t, 2, sshd.Logins())
}

func TestAConnectionThatIsLentStaysForTheSSHOnIt(t *testing.T) {
	sshd := sshtest.Start(t)
	socket := filepath.Join(sshd.Dir, "cm")
	config := sshd.Config("ControlMaster auto", "ControlPath "+socket)
	n := NewNative("t", []string{"ssh", "-F", config}, "t", Uses{Lend: true}, 50*time.Millisecond, t.Logf)
	transport := Transport{Kind: "ssh", Dest: "t", Native: n}
	_, err := transport.Once(t.Context(), []string{"true"}, "")
	require.NoError(t, err)
	cmd := exec.Command("ssh", "-F", config, "t", "cat")
	typing, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	require.Eventually(t, func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		up := n.live()
		return len(up) == 1 && up[0].Lent() == 1
	}, 10*time.Second, time.Millisecond)
	time.Sleep(1500 * time.Millisecond)
	assert.True(t, n.Live(), "an ssh is on the connection")
	assert.Equal(t, 1, sshd.Logins())
	require.NoError(t, typing.Close())
	require.NoError(t, cmd.Wait())
	assert.Eventually(t, func() bool { return !n.Live() }, 10*time.Second, 10*time.Millisecond, "nobody uses it")
	assert.NoFileExists(t, socket)
}

func TestAHostThatTakesFewSessionsGetsAnotherConnection(t *testing.T) {
	sshd := sshtest.Start(t, "MaxSessions 1")
	transport := ownSSH(t, sshd.Config(), time.Minute)
	first := newRig(t, script(t, "up.sh"), Options{Gate: NewGate()})
	first.link.o.Transport = transport
	first.link.Connect()
	first.waitFor("up", phase(Up))
	second := newRig(t, script(t, "up.sh"), Options{Gate: NewGate()})
	second.link.o.Transport = transport
	second.link.Connect()
	second.waitFor("up", phase(Up))
	assert.Equal(t, Up, first.link.State().Phase)
	assert.Equal(t, 2, sshd.Logins())
}

func TestOnceOfGmuxsOwnSSHSaysWhyItFailed(t *testing.T) {
	sshd := sshtest.Start(t)
	_, err := ownSSH(t, sshd.Config("IdentityFile "+sshd.Stranger(), "IdentityAgent none"), time.Minute).Once(t.Context(), []string{"true"}, "")
	var failed *OnceError
	require.ErrorAs(t, err, &failed)
	assert.Equal(t, Auth, failed.Failure)
	assert.Contains(t, failed.Message, "Permission denied")

	brief, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err = ownSSH(t, sshd.Config(), time.Minute).Once(brief, []string{"sleep", "60"}, "")
	require.ErrorAs(t, err, &failed)
	assert.Equal(t, Network, failed.Failure)
	assert.Equal(t, "no answer in time", failed.Message)
}

// screen gathers what a program shows.
type screen struct {
	mu   sync.Mutex
	text strings.Builder
}

func (s *screen) show(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.text.Write(b)
}

func (s *screen) has(t *testing.T, text string) {
	t.Helper()
	require.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return strings.Contains(s.text.String(), text)
	}, wait, tick, "the screen never showed %q", text)
}

func TestAProgramOnAConnectionOfItsOwnAsksInItsPane(t *testing.T) {
	sshd := sshtest.Start(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	n := ownSSH(t, sshd.Config("IdentityFile "+lockedKey(t, sshd, "sesame")), time.Minute).Native
	s := &screen{}
	p, ctx := NewProgram("xterm-color", 70, 20, s.show)
	p.Queue([]byte("early\n"))
	type result struct {
		status int
		err    error
	}
	over := make(chan result, 1)
	go func() {
		status, err := p.Run(ctx, n, []string{"sh", "-c", `stty -echo; read a; echo "$TERM got-$a"; read b; while [ "$(stty size)" = "20 70" ]; do sleep 0.02; done; stty size; exit 7`})
		over <- result{status, err}
	}()
	s.has(t, "Enter passphrase")
	_, _ = p.Write([]byte("sesame\r"))
	s.has(t, "xterm-color got-early")
	require.NoError(t, p.Resize(91, 33))
	_, _ = p.Write([]byte("late\n"))
	s.has(t, "33 91")
	assert.Equal(t, result{7, nil}, <-over)
	assert.False(t, n.Live(), "another program can ride the connection")

	p, ctx = NewProgram("xterm-color", 70, 20, s.show)
	go p.Close()
	_, err := p.Run(ctx, n, []string{"true"})
	assert.Error(t, err)
}
