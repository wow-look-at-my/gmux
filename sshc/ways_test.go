package sshc

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// script writes a program, and returns its path.
func script(t *testing.T, text string) string {
	t.Helper()
	path := keep(t, "#!/bin/sh\n"+text+"\n")
	require.NoError(t, os.Chmod(path, 0o700))
	return path
}

// sealed is the key the server takes, behind a passphrase. An old one says nothing of its key before it is open.
func sealed(t *testing.T, sshd *sshtest.Server, old bool) string {
	t.Helper()
	path := keep(t, read(t, sshd.Key))
	args := []string{"-q", "-p", "-P", "", "-N", "open sesame", "-f", path}
	if old {
		require.NoError(t, os.Remove(path))
		keygen(t, "-q", "-t", "rsa", "-b", "2048", "-m", "PEM", "-N", "", "-f", path)
		require.NoError(t, os.WriteFile(filepath.Join(sshd.Dir, "authorized_keys"), []byte(read(t, path+".pub")), 0o600))
		require.NoError(t, os.Remove(path+".pub"))
		args = append([]string{"-m", "PEM"}, args...)
	}
	keygen(t, args...)
	return path
}

func TestAKeyFileThatHidesItsKeyIsOpenedAfterTheOthers(t *testing.T) {
	sshd := sshtest.Start(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	config := sshd.Config("IdentityFile " + sealed(t, sshd, true))
	console := &typed{answers: []string{"open sesame"}}
	_, err := dial(t, config, "t", Options{Console: console})
	require.NoError(t, err)
	_, err = dial(t, config, "t", Options{})
	kindIs(t, err, Auth)
}

func TestTheProgramOfAskpassAnswers(t *testing.T) {
	sshd := sshtest.Start(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	asked := filepath.Join(sshd.Dir, "asked")
	t.Setenv("SSH_ASKPASS", script(t, "echo \"$1\" >>"+asked+"\necho open sesame"))
	t.Setenv("SSH_ASKPASS_REQUIRE", "force")
	path := sealed(t, sshd, false)
	console := &typed{}
	_, err := dial(t, sshd.Config("IdentityFile "+path), "t", Options{Console: console})
	require.NoError(t, err)
	assert.Zero(t, console.asked)
	assert.Equal(t, "Enter passphrase for key '"+path+"': \n", read(t, asked))
	t.Setenv("SSH_ASKPASS_REQUIRE", "prefer")
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	assert.Empty(t, askpass(), "there is no display for its window")
}

func TestTheKeychainOpensAKeyFile(t *testing.T) {
	t.Serial("the test puts another program in place of Apple's ssh-add")
	real := appleAdd
	t.Cleanup(func() { appleAdd = real })
	// ssh-add asks on its terminal, as Apple's does for a passphrase the keychain does not have.
	appleAdd = script(t, `test "$1" = --apple-use-keychain && exec ssh-add "$2"`)
	sshd := sshtest.Start(t)
	config := sshd.Config("IdentityFile "+sealed(t, sshd, false), "IdentityAgent none", "IgnoreUnknown UseKeychain", "UseKeychain yes")
	console := &typed{answers: []string{"wrong", "open sesame"}}
	_, err := dial(t, config, "t", Options{Console: console})
	require.NoError(t, err)
	assert.Equal(t, 2, console.asked)

	appleAdd = script(t, `SSH_ASKPASS_REQUIRE=force SSH_ASKPASS='`+script(t, "echo open sesame")+`' exec ssh-add "$2"`)
	_, err = dial(t, config, "t", Options{})
	require.NoError(t, err, "nobody has to answer for a passphrase the keychain has")

	appleAdd = "/none/such"
	console = &typed{answers: []string{"open sesame"}}
	_, err = dial(t, config, "t", Options{Console: console})
	require.NoError(t, err)
}

// kept is an agent that remembers how its keys were given.
type kept struct {
	agent.Agent
	added atomic.Pointer[agent.AddedKey]
}

func (k *kept) Add(key agent.AddedKey) error {
	k.added.Store(&key)
	return k.Agent.Add(key)
}

func TestTheAgentGetsTheKeysTheConfigGivesIt(t *testing.T) {
	sshd := sshtest.Start(t)
	for words, want := range map[string]*agent.AddedKey{
		"no": nil, "yes": {}, "ask": {}, "confirm": {ConfirmBeforeUse: true}, "confirm 5m": {ConfirmBeforeUse: true, LifetimeSecs: 300},
		"1h": {LifetimeSecs: 3600},
	} {
		ring := &kept{Agent: agent.NewKeyring()}
		config := sshd.Config("IdentityAgent "+serve(t, ring), "AddKeysToAgent "+words)
		_, err := dial(t, config, "t", Options{Console: &typed{answers: []string{"yes"}}})
		require.NoError(t, err, words)
		got := ring.added.Load()
		if want == nil {
			assert.Nil(t, got, words)
			continue
		}
		if assert.NotNil(t, got, words) {
			assert.Equal(t, sshd.Key, got.Comment)
			assert.Equal(t, want.ConfirmBeforeUse, got.ConfirmBeforeUse, words)
			assert.Equal(t, want.LifetimeSecs, got.LifetimeSecs, words)
		}
	}
	ring := &kept{Agent: agent.NewKeyring()}
	_, err := dial(t, sshd.Config("IdentityAgent "+serve(t, ring), "AddKeysToAgent ask"), "t", Options{Console: &typed{answers: []string{"no"}}})
	require.NoError(t, err)
	assert.Nil(t, ring.added.Load())
}

func TestDataGoesThroughCompressionAndNewKeys(t *testing.T) {
	sshd := sshtest.Start(t, "Compression yes")
	c, err := dial(t, sshd.Config("Compression yes", "RekeyLimit 1M 1s", "VersionAddendum here"), "t", Options{})
	require.NoError(t, err)
	assert.Contains(t, string(c.client.ClientVersion()), " here")
	long := strings.Repeat("a line that repeats itself\n", 200_000)
	out, _, status := run(t, c, "cat", long)
	assert.Zero(t, status)
	assert.True(t, out == long, "%d bytes of %d came back", len(out), len(long))
	time.Sleep(1200 * time.Millisecond)
	out, _, _ = run(t, c, "echo later", "")
	assert.Equal(t, "later\n", out)
}

func TestAnIdleChannelClosesAfterTheTimeOfTheConfig(t *testing.T) {
	sshd := sshtest.Start(t)
	for _, rule := range []string{"session=1", "direct*=5m sess*=1", "global=1"} {
		c, err := dial(t, sshd.Config("ChannelTimeout "+rule), "t", Options{})
		require.NoError(t, err)
		in, feed := io.Pipe()
		s, err := c.Start("exec cat", in, io.Discard, io.Discard, nil)
		require.NoError(t, err)
		began := time.Now()
		for time.Since(began) < 1500*time.Millisecond {
			_, _ = feed.Write([]byte("busy\n"))
			time.Sleep(100 * time.Millisecond)
		}
		select {
		case <-s.ended:
			t.Fatalf("%s: a channel in use closed", rule)
		default:
		}
		select {
		case <-s.ended:
		case <-time.After(wait):
			t.Fatalf("%s: an idle channel stays", rule)
		}
		assert.True(t, c.Live())
		feed.Close()
	}
	c, err := dial(t, sshd.Config("ChannelTimeout none"), "t", Options{})
	require.NoError(t, err)
	out, _, _ := run(t, c, "echo on", "")
	assert.Equal(t, "on\n", out)
	_, err = dial(t, sshd.Config("ChannelTimeout session"), "t", Options{})
	kindIs(t, err, Program)
}

func TestRekeyLimitTakesTheSizesOfSSH(t *testing.T) {
	for text, want := range map[string]struct {
		size uint64
		last time.Duration
	}{"": {}, "default": {}, "1G": {1 << 30, 0}, "16k 1h": {16 << 10, time.Hour}, "default none": {}, "500": {500, 0}} {
		size, last, err := rekey(strings.Fields(text))
		require.NoError(t, err, text)
		assert.Equal(t, want.size, size, text)
		assert.Equal(t, want.last, last, text)
	}
	_, _, err := rekey([]string{"lots"})
	assert.Error(t, err)
}

func TestThePortsOfTheConfigOpenOnlyWhereTheyAreAskedFor(t *testing.T) {
	sshd := sshtest.Start(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	config := sshd.Config(fmt.Sprintf("LocalForward %d 127.0.0.1:%d", port, sshd.Port))
	address := "127.0.0.1:" + strconv.Itoa(port)
	_, err = dial(t, config, "t", Options{})
	require.NoError(t, err)
	_, err = net.Dial("tcp", address)
	assert.Error(t, err)
	c, err := dial(t, config, "t", Options{Forwards: true})
	require.NoError(t, err)
	conn, err := net.Dial("tcp", address)
	require.NoError(t, err)
	hello := make([]byte, 7)
	_, err = io.ReadFull(conn, hello)
	require.NoError(t, err)
	assert.Equal(t, "SSH-2.0", string(hello))
	c.Close()
	<-c.Done()
	require.Eventually(t, func() bool {
		conn, err := net.Dial("tcp", address)
		if err == nil {
			conn.Close()
		}
		return err != nil
	}, wait, 10*time.Millisecond, "the port outlives its connection")
}

func TestAUserWithAKerberosTicketGoesToTheProgram(t *testing.T) {
	try := func(klist, setting string) *signIn {
		conf, err := sshconf.Resolve(t.Context(), []string{"-F", "none", "-o", setting}, "t")
		require.NoError(t, err)
		dir := filepath.Dir(script(t, klist))
		require.NoError(t, os.Rename(filepath.Join(dir, "file"), filepath.Join(dir, "klist")))
		t.Setenv("PATH", dir)
		return &signIn{ctx: t.Context(), conf: conf, o: Options{Console: &typed{}, Logf: t.Logf}}
	}
	next := func(klist, setting string, allowed ...string) error {
		_, err := try(klist, setting).next(&ssh.ClientAuthContext{AllowedMethods: allowed})
		return err
	}
	const asked = "GSSAPIAuthentication=yes"
	kindIs(t, next("exit 0", asked, "gssapi-with-mic", "password"), Program)
	kindIs(t, next("exit 0", asked, "gssapi-with-mic"), Program)
	assert.NoError(t, next("exit 0", asked, "gssapi-with-mic", "publickey", "password"), "a key of the user goes first")
	assert.NoError(t, next("exit 1", asked, "gssapi-with-mic", "password"), "a user with no ticket types a password")
	assert.NoError(t, next("exit 0", asked, "password"), "the host takes no ticket")
	assert.NoError(t, next("exit 0", "GSSAPIAuthentication=no", "gssapi-with-mic", "password"), "the config does not ask for it")

	_, err := try("exit 0", "GSSAPIKeyExchange=yes").config()
	kindIs(t, err, Program)
	_, err = try("exit 1", "GSSAPIKeyExchange=yes").config()
	assert.NoError(t, err)
}

func TestAHostWithAGraphicalSessionGetsADisplay(t *testing.T) {
	_, err := exec.LookPath("xauth")
	sshd := sshtest.Start(t, "X11Forwarding yes")
	t.Setenv("DISPLAY", "127.0.0.1:99")
	t.Setenv("XAUTHORITY", filepath.Join(sshd.Dir, "none"))
	c, dialed := dial(t, sshd.Config("ForwardX11 yes", "ForwardX11Trusted yes"), "t", Options{})
	require.NoError(t, dialed)
	out, _, _ := run(t, c, `echo "display:$DISPLAY"`, "")
	if err == nil {
		// sshd gives a display only where it has xauth.
		assert.Regexp(t, `^display:\S+`, out)
	}
	assert.Contains(t, out, "display:")
}

func TestKeysGoOutAtAPaceAndAPasteAtOnce(t *testing.T) {
	in, typed := io.Pipe()
	var out lines
	var chaffs atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		paced(&out, in, 40*time.Millisecond, func() error { chaffs.Add(1); return nil })
	}()
	for _, key := range "abc" {
		_, _ = typed.Write([]byte(string(key)))
	}
	require.Eventually(t, func() bool { return out.all() == "abc" && chaffs.Load() > 1 }, wait, time.Millisecond)
	assert.Equal(t, int32(2), out.count.Load(), "the keys after the first wait for the next packet")
	paste := strings.Repeat("x", 4*keysMax)
	_, _ = typed.Write([]byte(paste))
	require.Eventually(t, func() bool { return out.all() == "abc"+paste }, wait, time.Millisecond)
	typed.Close()
	<-done
	for value, want := range map[string]time.Duration{"yes": usualPace, "no": 0, "interval:80": 80 * time.Millisecond} {
		conf, err := sshconf.Resolve(t.Context(), []string{"-F", "none", "-o", "ObscureKeystrokeTiming=" + value}, "t")
		require.NoError(t, err)
		assert.Equal(t, want, pace(conf), value)
	}
}

// lines gathers writes and counts them.
type lines struct {
	text  atomic.Pointer[bytes.Buffer]
	count atomic.Int32
}

func (l *lines) Write(b []byte) (int, error) {
	next := &bytes.Buffer{}
	next.WriteString(l.all())
	next.Write(b)
	l.text.Store(next)
	l.count.Add(1)
	return len(b), nil
}

func (l *lines) all() string {
	if text := l.text.Load(); text != nil {
		return text.String()
	}
	return ""
}
