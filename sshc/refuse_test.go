package sshc

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

func hostKey(t *testing.T, sshd *sshtest.Server) string {
	return read(t, filepath.Join(sshd.Dir, "host.pub"))
}

// blocks writes a config of several hosts, each with the settings of the sshd.
func blocks(t *testing.T, sshd *sshtest.Server, hosts map[string][]string) string {
	t.Helper()
	var text strings.Builder
	for name, lines := range hosts {
		own := strings.TrimPrefix(read(t, sshd.Config(lines...)), "Host t\n")
		text.WriteString("Host " + name + "\n" + own)
	}
	return keep(t, text.String())
}

func TestAProxyIsNotTheAddressOfTheHost(t *testing.T) {
	sshd := sshtest.Start(t)
	known := filepath.Join(sshd.Dir, "taken")
	lax := []string{"NoHostAuthenticationForLocalhost yes", "UserKnownHostsFile " + keep(t, "")}
	config := blocks(t, sshd, map[string][]string{
		"gate":   nil,
		"piped":  append([]string{"ProxyCommand ssh -F " + sshd.Config() + " -W %h:%p t"}, lax...),
		"jumped": append([]string{"ProxyJump gate"}, lax...),
		"byip": {
			"ProxyJump gate", "CheckHostIP yes", "StrictHostKeyChecking accept-new", "UserKnownHostsFile " + known,
			"HostName localhost",
		},
	})
	for _, dest := range []string{"piped", "jumped"} {
		_, err := dial(t, config, dest, Options{})
		kindIs(t, err, Auth)
		assert.ErrorContains(t, err, "not known", dest)
	}
	_, err := dial(t, config, "byip", Options{})
	require.NoError(t, err)
	assert.NotContains(t, read(t, known), "0.0.0.0")
}

func TestAJumpHostWithAnotherKeyCarriesNothing(t *testing.T) {
	sshd := sshtest.Start(t)
	other := "UserKnownHostsFile " + keep(t, at(sshd)+read(t, sshd.Stranger()+".pub"))
	config := blocks(t, sshd, map[string][]string{
		"gate":  {other, "StrictHostKeyChecking no"},
		"open":  {other, "StrictHostKeyChecking no", "ExitOnForwardFailure no"},
		"far":   {"ProxyJump gate"},
		"farer": {"ProxyJump open"},
	})
	_, err := dial(t, config, "gate", Options{})
	assert.NoError(t, err)
	_, err = dial(t, config, "far", Options{})
	kindIs(t, err, Auth)
	assert.ErrorContains(t, err, "forwarding disabled")
	_, err = dial(t, config, "farer", Options{})
	assert.NoError(t, err, "the config says that it may")
}

func TestJumpHostsInACircleEndTheTry(t *testing.T) {
	config := keep(t, "Host bastion\n\tHostName 127.0.0.1\nHost *\n\tProxyJump bastion\n")
	_, err := dial(t, config, "far", Options{})
	kindIs(t, err, Network)
	assert.ErrorContains(t, err, "circle")

	conf, err := sshconf.Resolve(t.Context(), []string{"-F", config}, "far")
	require.NoError(t, err)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = Dial(over, conf, Options{})
	assert.ErrorIs(t, err, context.Canceled)
}

func TestAKeyThatIsRevokedForEachPortGetsNoPassword(t *testing.T) {
	sshd := sshtest.Start(t)
	known := "UserKnownHostsFile " + keep(t, "@revoked 127.0.0.1 "+hostKey(t, sshd))
	console := &typed{answers: []string{"yes"}}
	_, err := dial(t, sshd.Config(known, "StrictHostKeyChecking ask"), "t", Options{Console: console})
	kindIs(t, err, Auth)
	assert.Zero(t, console.asked)

	console = &typed{}
	_, err = dial(t, sshd.Config(known, "StrictHostKeyChecking no"), "t", Options{Console: console})
	require.NoError(t, err)
	assert.Contains(t, console.said(), "REVOKED HOST KEY")
	assert.Contains(t, console.said(), "Passwords, the agent, X11 and forwards are off")
}

func TestAPrivateKeyThatOthersCanReadIsNotUsed(t *testing.T) {
	sshd := sshtest.Start(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	require.NoError(t, os.Chmod(sshd.Key, 0o644))
	console := &typed{}
	_, err := dial(t, sshd.Config(), "t", Options{Console: console})
	kindIs(t, err, Auth)
	assert.Contains(t, console.said(), "UNPROTECTED PRIVATE KEY FILE")
	assert.Contains(t, console.said(), "Permissions 0644 for")
	require.NoError(t, os.Chmod(sshd.Key, 0o600))
	_, err = dial(t, sshd.Config(), "t", Options{})
	assert.NoError(t, err)
}

func TestAKeyThatDoesNotSignLeavesItToTheNext(t *testing.T) {
	sshd := sshtest.Start(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	locked := filepath.Join(sshd.Dir, "locked")
	keygen(t, "-q", "-t", "ed25519", "-N", "sesame", "-f", locked)
	both := read(t, sshd.Key+".pub") + read(t, locked+".pub")
	require.NoError(t, os.WriteFile(filepath.Join(sshd.Dir, "authorized_keys"), []byte(both), 0o600))
	console := &typed{answers: []string{""}}
	_, err := dial(t, sshd.Config("IdentityFile "+locked, "IdentityFile "+sshd.Key), "t", Options{Console: console})
	require.NoError(t, err)
	assert.Equal(t, 1, console.asked)
}

func TestAHostThatForwardsNoDisplayStillRunsCommands(t *testing.T) {
	sshd := sshtest.Start(t, "X11Forwarding no")
	t.Setenv("DISPLAY", ":93")
	c, err := dial(t, sshd.Config("ForwardX11 yes", "ForwardX11Trusted yes"), "t", Options{})
	require.NoError(t, err)
	require.NotNil(t, c.x11)
	out, _, status := run(t, c, "echo on", "")
	assert.Equal(t, "on\n", out)
	assert.Zero(t, status)
}

func TestACloseWaitsForNoReader(t *testing.T) {
	sshd := sshtest.Start(t)
	c, err := dial(t, sshd.Config(), "t", Options{})
	require.NoError(t, err)
	unread, full := io.Pipe()
	defer unread.Close()
	s, err := c.Start("echo much; exec cat", unread, full, io.Discard, nil)
	require.NoError(t, err)
	time.Sleep(200 * time.Millisecond)
	closed := make(chan struct{})
	go func() {
		s.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(wait):
		t.Fatal("the session waits for somebody to read its output")
	}
	assert.Equal(t, lost, s.Wait())
}

// valve passes one connection on, until something stops or cuts it.
type valve struct {
	address  string
	mu       sync.Mutex
	stopped  bool
	from, to net.Conn
}

func newValve(t *testing.T, port int) *valve {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	v := &valve{address: ln.Addr().String()}
	go func() {
		from, err := ln.Accept()
		if err != nil {
			return
		}
		to, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return
		}
		v.mu.Lock()
		v.from, v.to = from, to
		v.mu.Unlock()
		go v.pass(to, from)
		go v.pass(from, to)
	}()
	return v
}

func (v *valve) pass(to, from net.Conn) {
	b := make([]byte, 32<<10)
	for {
		n, err := from.Read(b)
		v.mu.Lock()
		if err == nil && !v.stopped {
			_, err = to.Write(b[:n])
		}
		v.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// slow is a user who takes a time to answer, while something happens to the connection.
type slow struct {
	typed
	during func()
}

func (s *slow) Ask(ctx context.Context, prompt string, hidden bool) (string, error) {
	s.during()
	return s.typed.Ask(ctx, prompt, hidden)
}

func TestAHostThatGoesAwayDuringTheSignInEndsIt(t *testing.T) {
	sshd := sshtest.Start(t, "PasswordAuthentication yes")
	t.Setenv("SSH_AUTH_SOCK", "")
	config := func(v *valve) string {
		_, port, err := net.SplitHostPort(v.address)
		require.NoError(t, err)
		return sshd.Config("Port "+port, "StrictHostKeyChecking ask", "UserKnownHostsFile "+filepath.Join(sshd.Dir, port))
	}
	const alive = 400 * time.Millisecond

	v := newValve(t, sshd.Port)
	console := &slow{typed: typed{answers: []string{"yes"}}, during: func() { time.Sleep(3 * alive) }}
	_, err := dial(t, config(v), "t", Options{Console: console, Alive: alive})
	require.NoError(t, err, "the time of the user counted for the host")

	v = newValve(t, sshd.Port)
	console = &slow{typed: typed{answers: []string{"yes", "never"}}, during: func() {
		v.mu.Lock()
		v.stopped = true
		v.mu.Unlock()
	}}
	began := time.Now()
	_, err = dial(t, config(v), "t", Options{Console: console, Alive: alive})
	kindIs(t, err, Network)
	assert.ErrorContains(t, err, "no answer in")
	assert.Less(t, time.Since(began), wait/2)
	assert.Equal(t, 1, console.asked)

	v = newValve(t, sshd.Port)
	console = &slow{typed: typed{answers: []string{"yes", "never"}}, during: func() {
		v.mu.Lock()
		v.from.Close()
		v.to.Close()
		v.mu.Unlock()
	}}
	_, err = dial(t, config(v), "t", Options{Console: console})
	kindIs(t, err, Network)
	assert.Equal(t, 1, console.asked, "a dead connection asked for a password")
}

func TestSettingsThatSayNothing(t *testing.T) {
	_, _, err := rekey([]string{""})
	assert.Error(t, err)
	conf, err := sshconf.Resolve(t.Context(), []string{"-F", "none", "-o", "NumberOfPasswordPrompts=0"}, "t")
	require.NoError(t, err)
	s := &signIn{ctx: t.Context(), conf: conf, o: Options{Console: &typed{}}}
	for _, way := range []string{"password", "keyboard-interactive"} {
		assert.Nil(t, s.method(way, 0), way)
		assert.NotNil(t, s.method(way, 1), way)
	}
}
