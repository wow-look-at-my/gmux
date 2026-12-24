package sshc

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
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
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

const wait = 10 * time.Second

// typed is a console whose user gives the answers in turn.
type typed struct {
	mu      sync.Mutex
	text    strings.Builder
	answers []string
	asked   int
}

func (c *typed) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.Write(b)
}

func (c *typed) Ask(_ context.Context, prompt string, hidden bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fmt.Fprintf(&c.text, "%s[hidden=%v]\n", prompt, hidden)
	c.asked++
	if len(c.answers) == 0 {
		return "", errors.New("the user went away")
	}
	answer := c.answers[0]
	c.answers = c.answers[1:]
	return answer, nil
}

func (c *typed) said() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.String()
}

// dial connects to a host of a config file.
func dial(t *testing.T, config, dest string, o Options) (*Conn, error) {
	t.Helper()
	conf, err := sshconf.Resolve([]string{"-F", config}, dest)
	require.NoError(t, err)
	if o.Wait == 0 {
		o.Wait = wait
	}
	o.ProxyWait = o.Wait
	o.Logf = t.Logf
	ctx, cancel := context.WithTimeout(t.Context(), 2*wait)
	defer cancel()
	c, err := Dial(ctx, conf, o)
	if err == nil {
		t.Cleanup(c.Close)
	}
	return c, err
}

func kindIs(t *testing.T, err error, kind Kind) {
	t.Helper()
	var why *Error
	require.ErrorAs(t, err, &why)
	assert.Equal(t, kind, why.Kind, err)
}

// run runs a line of shell and returns what it wrote and its status.
func run(t *testing.T, c *Conn, line, input string) (out, said string, status int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	s, err := c.Start(line, strings.NewReader(input), &stdout, &stderr, nil)
	require.NoError(t, err)
	status = s.Wait()
	return stdout.String(), stderr.String(), status
}

func TestSessionsRunOnOneSignIn(t *testing.T) {
	sshd := sshtest.Start(t, "AcceptEnv GMUX_*")
	t.Setenv("GMUX_SENT", "from here")
	t.Setenv("GMUX_KEPT", "not for the host")
	config := sshd.Config("SendEnv GMUX_SENT", `SetEnv GMUX_SET=configured`)
	c, err := dial(t, config, "t", Options{Alive: wait})
	require.NoError(t, err)

	out, said, status := run(t, c, "echo some; echo why >&2; exit 3", "")
	assert.Equal(t, "some\n", out)
	assert.Equal(t, "why\n", said)
	assert.Equal(t, 3, status)

	long := strings.Repeat("0123456789abcdef", 256<<10)
	out, _, status = run(t, c, "cat", long)
	assert.Zero(t, status)
	assert.True(t, out == long, "%d bytes of %d came back", len(out), len(long))

	ask := `echo "$GMUX_SENT|$GMUX_SET|$GMUX_KEPT|${SSH_AUTH_SOCK:+agent}"`
	out, _, _ = run(t, c, ask, "")
	program, err := exec.Command("ssh", "-F", config, "t", ask).Output()
	require.NoError(t, err)
	assert.Equal(t, string(program), out, "ssh takes other things to the host")
	assert.Equal(t, "from here|configured||\n", out)

	_, _, status = run(t, c, "kill -9 $$", "")
	assert.Equal(t, lost, status, "a command a signal ends has no status")

	var screen bytes.Buffer
	s, err := c.Start(`stty size; echo $TERM; test -t 0 && echo terminal`, strings.NewReader(""), &screen, io.Discard,
		&Terminal{Name: "xterm-color", Cols: 97, Rows: 31})
	require.NoError(t, err)
	assert.Zero(t, s.Wait())
	assert.Equal(t, "31 97\r\nxterm-color\r\nterminal\r\n", screen.String())
	assert.Equal(t, 2, sshd.Logins(), "one sign-in here, and one of the ssh program")
}

func TestACloseEndsASession(t *testing.T) {
	sshd := sshtest.Start(t)
	c, err := dial(t, sshd.Config(), "t", Options{})
	require.NoError(t, err)
	in, _ := io.Pipe()
	s, err := c.Start("exec cat", in, io.Discard, io.Discard, nil)
	require.NoError(t, err)
	s.Close()
	assert.Equal(t, lost, s.Wait())
	assert.True(t, c.Live())
	s, err = c.Start("exec cat", in, io.Discard, io.Discard, nil)
	require.NoError(t, err)
	c.Close()
	assert.Equal(t, lost, s.Wait())
	<-c.Done()
	assert.False(t, c.Live())
}

func TestAHostThatGoesSilentLosesItsConnection(t *testing.T) {
	sshd := sshtest.Start(t)
	c, err := dial(t, sshd.Config(), "t", Options{Alive: time.Second})
	require.NoError(t, err)
	select {
	case <-c.Done():
		t.Fatal("a quiet host that answers lost its connection")
	case <-time.After(2 * time.Second):
	}
	sshd.Freeze()
	select {
	case <-c.Done():
	case <-time.After(wait):
		t.Fatal("the connection to a silent host stayed")
	}
}

func TestAHostThatSaysNothingIsLeft(t *testing.T) {
	sshd := sshtest.Start(t)
	sshd.Stall()
	began := time.Now()
	_, err := dial(t, sshd.Config(), "t", Options{Wait: 300 * time.Millisecond})
	kindIs(t, err, Network)
	assert.ErrorContains(t, err, "no answer")
	assert.Less(t, time.Since(began), 5*time.Second)

	_, err = dial(t, sshd.Config("ConnectTimeout 1"), "t", Options{Wait: time.Hour})
	kindIs(t, err, Network)
	assert.ErrorContains(t, err, "in 1s", "the limit of the config stands")
}

func TestAConnectionGoesThroughJumpHostsAndProxyCommands(t *testing.T) {
	sshd := sshtest.Start(t)
	base := sshd.Config()
	text, err := os.ReadFile(base)
	require.NoError(t, err)
	block := strings.TrimPrefix(string(text), "Host t\n")
	config := filepath.Join(sshd.Dir, "ways")
	require.NoError(t, os.WriteFile(config, []byte(
		"Host far\n\tProxyJump middle,t\n"+block+"Host middle\n"+block+string(text)+
			"Host piped\n\tProxyCommand ssh -F "+base+" -W %h:%p t\n"+block+
			"Host broken\n\tProxyCommand echo no way >&2; exit 1\n"+block), 0o600))
	c, err := dial(t, config, "far", Options{})
	require.NoError(t, err)
	out, _, _ := run(t, c, "echo far", "")
	assert.Equal(t, "far\n", out)
	assert.Equal(t, 3, sshd.Logins(), "each jump host signs in too")

	c, err = dial(t, config, "piped", Options{})
	require.NoError(t, err)
	out, _, _ = run(t, c, "echo piped", "")
	assert.Equal(t, "piped\n", out)

	console := &typed{}
	_, err = dial(t, config, "broken", Options{Console: console})
	kindIs(t, err, Network)
	assert.Contains(t, console.said(), "no way")
}

func TestTheKeyOfAHostIsChecked(t *testing.T) {
	sshd := sshtest.Start(t)
	known := filepath.Join(sshd.Dir, "mine")
	config := sshd.Config("UserKnownHostsFile "+known, "StrictHostKeyChecking ask")

	_, err := dial(t, config, "t", Options{})
	kindIs(t, err, Auth)
	assert.ErrorContains(t, err, "not known")

	console := &typed{answers: []string{"no"}}
	_, err = dial(t, config, "t", Options{Console: console})
	kindIs(t, err, Auth)
	assert.NoFileExists(t, known)

	console = &typed{answers: []string{"what", "yes"}}
	_, err = dial(t, config, "t", Options{Console: console})
	require.NoError(t, err)
	assert.Contains(t, console.said(), "ED25519 key fingerprint is SHA256:")
	_, err = dial(t, config, "t", Options{})
	require.NoError(t, err, "the key was not kept")
	out, err := exec.Command("ssh", "-F", config, "t", "true").CombinedOutput()
	require.NoError(t, err, "ssh does not take the line: %s", out)

	// Another key of the same kind is a warning, and nobody is asked.
	pub, err := os.ReadFile(filepath.Join(sshd.Dir, "stranger.pub"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(known, []byte(fmt.Sprintf("[127.0.0.1]:%d %s", sshd.Port, pub)), 0o600))
	console = &typed{answers: []string{"yes"}}
	_, err = dial(t, config, "t", Options{Console: console})
	kindIs(t, err, Auth)
	assert.Contains(t, console.said(), "IDENTIFICATION HAS CHANGED")
	assert.ErrorContains(t, err, known+":1")
	assert.Zero(t, console.asked)
}

func TestTheConfigSaysHowTheKeyOfAHostIsKnown(t *testing.T) {
	sshd := sshtest.Start(t)
	hostKey, err := os.ReadFile(filepath.Join(sshd.Dir, "host.pub"))
	require.NoError(t, err)
	file := func(name, text string) string {
		path := filepath.Join(sshd.Dir, name)
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		return "UserKnownHostsFile " + path
	}
	_, err = dial(t, sshd.Config("HostKeyAlias shared", file("alias", "shared "+string(hostKey))), "t", Options{})
	assert.NoError(t, err, "an alias has no port")
	_, err = dial(t, sshd.Config(file("bare", "127.0.0.1 "+string(hostKey))), "t", Options{})
	assert.NoError(t, err, "a line with no port stands for each port")
	_, err = dial(t, sshd.Config(file("strict", ""), "StrictHostKeyChecking yes"), "t", Options{Console: &typed{answers: []string{"yes"}}})
	kindIs(t, err, Auth)

	taken := filepath.Join(sshd.Dir, "new")
	_, err = dial(t, sshd.Config("UserKnownHostsFile "+taken, "StrictHostKeyChecking accept-new", "HashKnownHosts yes"), "t", Options{})
	require.NoError(t, err)
	text, err := os.ReadFile(taken)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(text), "|1|"), "the name is not hashed: %s", text)
	_, err = dial(t, sshd.Config("UserKnownHostsFile "+taken, "StrictHostKeyChecking yes"), "t", Options{})
	assert.NoError(t, err)
	_, err = dial(t, sshd.Config("HostKeyAlgorithms rsa-sha2-512"), "t", Options{})
	assert.Error(t, err, "the host has no key of the only kind the config allows")
}

// lend serves a key agent with the keys given, and returns its socket.
func lend(t *testing.T, keys ...any) string {
	ring := agent.NewKeyring()
	for _, key := range keys {
		require.NoError(t, ring.Add(agent.AddedKey{PrivateKey: key}))
	}
	return serve(t, ring)
}

// touchKeys is an agent with a security key, which waits for a touch each time it signs.
type touchKeys struct{ agent.Agent }

func (touchKeys) List() ([]*agent.Key, error) {
	blob := ssh.Marshal(struct {
		Kind string
		Key  []byte
		App  string
	}{ssh.KeyAlgoSKED25519, make([]byte, ed25519.PublicKeySize), "ssh:"})
	return []*agent.Key{{Format: ssh.KeyAlgoSKED25519, Blob: blob}}, nil
}

func TestASignInNobodyAskedForLeavesOutAKeyThatWaitsForATouch(t *testing.T) {
	socket := serve(t, touchKeys{agent.NewKeyring()})
	conf, err := sshconf.Resolve([]string{"-F", "none", "-o", "IdentityAgent=" + socket, "-o", "IdentityFile=none"}, "t")
	require.NoError(t, err)
	for noTouch, want := range map[bool]int{false: 1, true: 0} {
		s := &signIn{ctx: t.Context(), conf: conf, o: Options{NoTouch: noTouch}}
		got, err := s.signers()
		s.close()
		require.NoError(t, err)
		assert.Len(t, got, want)
	}
}

// serve serves an agent, and returns its socket.
func serve(t *testing.T, ring agent.Agent) string {
	dir, err := os.MkdirTemp("", "ag")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "a")
	ln, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _ = agent.ServeAgent(ring, conn) }()
		}
	}()
	return socket
}

func rawKey(t *testing.T, path string) any {
	text, err := os.ReadFile(path)
	require.NoError(t, err)
	key, err := ssh.ParseRawPrivateKey(text)
	require.NoError(t, err)
	return key
}

func TestTheConfigSaysWhichKeysAreTried(t *testing.T) {
	sshd := sshtest.Start(t)
	t.Setenv("SSH_AUTH_SOCK", lend(t, rawKey(t, sshd.Stranger()), rawKey(t, sshd.Key)))
	stranger := "IdentityFile " + sshd.Stranger()

	_, err := dial(t, sshd.Config(stranger, "IdentitiesOnly no"), "t", Options{})
	assert.NoError(t, err, "the agent has the key")
	_, err = dial(t, sshd.Config(stranger, "IdentitiesOnly yes"), "t", Options{})
	kindIs(t, err, Auth)
	assert.ErrorContains(t, err, "Permission denied")
	_, err = dial(t, sshd.Config(stranger, "IdentitiesOnly no", "IdentityAgent none"), "t", Options{})
	kindIs(t, err, Auth)
	_, err = dial(t, sshd.Config("PubkeyAuthentication no"), "t", Options{})
	kindIs(t, err, Auth)
	_, err = dial(t, sshd.Config("PreferredAuthentications password"), "t", Options{})
	kindIs(t, err, Auth)

	// The config can name the public half of a key that only the agent has.
	_, err = dial(t, sshd.Config("IdentityFile "+sshd.Key+".pub", "IdentitiesOnly yes"), "t", Options{})
	assert.NoError(t, err)

	config := sshd.Config("ForwardAgent yes")
	c, err := dial(t, config, "t", Options{})
	require.NoError(t, err)
	out, said, status := run(t, c, "ssh-add -L", "")
	assert.Zero(t, status, said)
	assert.Equal(t, 2, strings.Count(out, "ssh-ed25519 "), "the host does not reach the agent")
}

func TestAKeyWithAPassphraseIsOpenedWhenTheHostTakesIt(t *testing.T) {
	sshd := sshtest.Start(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	locked := filepath.Join(sshd.Dir, "locked")
	text, err := os.ReadFile(sshd.Key)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(locked, text, 0o600))
	out, err := exec.Command("ssh-keygen", "-q", "-p", "-P", "", "-N", "open sesame", "-f", locked).CombinedOutput()
	require.NoError(t, err, "%s", out)

	console := &typed{answers: []string{"wrong", "open sesame"}}
	_, err = dial(t, sshd.Config("IdentityFile "+locked), "t", Options{Console: console})
	require.NoError(t, err)
	assert.Equal(t, 2, console.asked)
	assert.Contains(t, console.said(), "Enter passphrase for key '"+locked+"': [hidden=true]")

	_, err = dial(t, sshd.Config("IdentityFile "+locked), "t", Options{})
	kindIs(t, err, Auth)
	console = &typed{answers: []string{"open sesame"}}
	_, err = dial(t, sshd.Config("IdentityFile "+locked, "BatchMode yes"), "t", Options{Console: console})
	kindIs(t, err, Auth)
	assert.Zero(t, console.asked)
	_, err = dial(t, sshd.Config("IdentityFile "+locked, "IgnoreUnknown UseKeychain", "UseKeychain yes"), "t", Options{Console: console})
	kindIs(t, err, Program)
}

func TestCertificatesSignInAndNameHosts(t *testing.T) {
	keygen := func(args ...string) {
		out, err := exec.Command("ssh-keygen", args...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca")
	keygen("-q", "-t", "ed25519", "-N", "", "-f", ca)
	hostCert := filepath.Join(dir, "shown-cert.pub")
	sshd := sshtest.Start(t, "TrustedUserCAKeys "+ca+".pub", "HostCertificate "+hostCert)
	who, err := exec.Command("id", "-un").Output()
	require.NoError(t, err)

	hostKey, err := os.ReadFile(filepath.Join(sshd.Dir, "host.pub"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "shown.pub"), hostKey, 0o600))
	keygen("-q", "-s", ca, "-I", "host", "-h", "-n", "127.0.0.1", filepath.Join(dir, "shown.pub"))
	keygen("-q", "-s", ca, "-I", "user", "-n", strings.TrimSpace(string(who)), sshd.Stranger()+".pub")
	sshd.Reload()

	authority, err := os.ReadFile(ca + ".pub")
	require.NoError(t, err)
	known := filepath.Join(dir, "known")
	require.NoError(t, os.WriteFile(known, append([]byte("@cert-authority 127.0.*,[127.0.0.1]:* "), authority...), 0o600))
	c, err := dial(t, sshd.Config("IdentityFile "+sshd.Stranger(), "UserKnownHostsFile "+known), "t", Options{})
	require.NoError(t, err)
	assert.Contains(t, string(c.client.ServerVersion()), "SSH-2.0")
	_, err = dial(t, sshd.Config(), "t", Options{})
	assert.NoError(t, err, "a host with a certificate still has its plain key")
}

func TestWhatOnlyTheSSHProgramHasIsLeftToIt(t *testing.T) {
	sshd := sshtest.Start(t)
	for _, line := range []string{
		"PKCS11Provider /lib/p11.so", "HostbasedAuthentication yes", "KnownHostsCommand /bin/true", "VerifyHostKeyDNS yes",
		"Ciphers 3des-ctr", "KexAlgorithms none-such", "RekeyLimit 1G", "ConnectTimeout soon",
	} {
		_, err := dial(t, sshd.Config(line), "t", Options{})
		var why *Error
		if assert.ErrorAs(t, err, &why, line) {
			assert.Equal(t, Program, why.Kind, line)
		}
	}
	assert.Zero(t, sshd.Logins())
	_, err := dial(t, sshd.Config("Ciphers ^aes256-*", "MACs -hmac-sha1*", "KexAlgorithms -diffie-hellman-*"), "t", Options{})
	assert.NoError(t, err)
}

// passwords is an ssh server that takes a password, or answers to its questions.
func passwords(t *testing.T, config *ssh.ServerConfig) string {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	config.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, channels, requests, err := ssh.NewServerConn(conn, config)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(requests)
				for channel := range channels {
					_ = channel.Reject(ssh.ResourceShortage, "full")
				}
			}()
		}
	}()
	path := filepath.Join(t.TempDir(), "config")
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, os.WriteFile(path, []byte(fmt.Sprintf(
		"Host t\nHostName 127.0.0.1\nPort %d\nUser me\nStrictHostKeyChecking no\nUserKnownHostsFile /dev/null\nIdentityAgent none\nIdentityFile none\n", port)), 0o600))
	return path
}

func TestAHostCanAskForAPassword(t *testing.T) {
	config := passwords(t, &ssh.ServerConfig{PasswordCallback: func(who ssh.ConnMetadata, word []byte) (*ssh.Permissions, error) {
		if who.User() == "me" && string(word) == "secret" {
			return nil, nil
		}
		return nil, errors.New("no")
	}})
	console := &typed{answers: []string{"wrong", "secret"}}
	c, err := dial(t, config, "t", Options{Console: console})
	require.NoError(t, err)
	assert.Contains(t, console.said(), "me@t's password: [hidden=true]")
	_, err = c.Start("true", strings.NewReader(""), io.Discard, io.Discard, nil)
	assert.ErrorIs(t, err, ErrFull)

	console = &typed{answers: []string{"a", "b", "c", "secret"}}
	_, err = dial(t, config, "t", Options{Console: console})
	kindIs(t, err, Auth)
	assert.Equal(t, 3, console.asked)
	_, err = dial(t, config, "t", Options{})
	kindIs(t, err, Auth)
}

func TestAHostCanAskItsOwnQuestions(t *testing.T) {
	config := passwords(t, &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := ask("", "Two things.", []string{"Code: ", "Pet: "}, []bool{true, false})
			if err != nil || answers[0] != "123" || answers[1] != "cat" {
				return nil, errors.New("no")
			}
			return nil, nil
		},
		BannerCallback: func(ssh.ConnMetadata) string { return "Be good.\n" },
	})
	console := &typed{answers: []string{"123", "cat"}}
	_, err := dial(t, config, "t", Options{Console: console})
	require.NoError(t, err)
	said := console.said()
	assert.Contains(t, said, "Be good.\n")
	assert.Contains(t, said, "Two things.\n(me@t) Code: [hidden=false]\n(me@t) Pet: [hidden=true]\n")
}

func TestAlgorithmListsTakeTheSignsOfSSH(t *testing.T) {
	usual, all := []string{"a1", "a2", "b"}, []string{"a1", "a2", "b", "old"}
	for spec, want := range map[string][]string{
		"": usual, "b,a1": {"b", "a1"}, "+old": {"a1", "a2", "b", "old"}, "-a*": {"b"}, "^b": {"b", "a1", "a2"}, "b,none": {"b"},
	} {
		got, err := assemble(spec, usual, all)
		require.NoError(t, err, spec)
		assert.Equal(t, want, got, spec)
	}
	_, err := assemble("none", usual, all)
	assert.Error(t, err)
}
