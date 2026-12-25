package sshc

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/hostfile"
	"github.com/wow-look-at-my/go-tmux/internal/names"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
)

func keygen(t *testing.T, args ...string) {
	t.Helper()
	out, err := exec.Command("ssh-keygen", args...).CombinedOutput()
	require.NoError(t, err, "%s", out)
}

func read(t *testing.T, path string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(text)
}

// keep writes a file, and returns its path.
func keep(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func at(sshd *sshtest.Server) string { return "[127.0.0.1]:" + strconv.Itoa(sshd.Port) + " " }

func TestAProgramCanNameTheKeyOfAHost(t *testing.T) {
	sshd := sshtest.Start(t)
	none := "UserKnownHostsFile " + filepath.Join(sshd.Dir, "none")
	asked := filepath.Join(sshd.Dir, "asked")
	program := keep(t, "#!/bin/sh\necho \"$1 $2 $3\" >>"+asked+"\ncat '"+sshd.KnownHosts+"'\n")
	require.NoError(t, os.Chmod(program, 0o700))
	_, err := dial(t, sshd.Config(none, "KnownHostsCommand "+program+" %I %H %t"), "t", Options{})
	require.NoError(t, err)
	host := strings.TrimSpace(at(sshd))
	assert.Equal(t, "ORDER "+host+" NONE\nHOSTNAME "+host+" ssh-ed25519\nHOSTNAME 127.0.0.1 ssh-ed25519\n", read(t, asked))
	_, err = dial(t, sshd.Config("KnownHostsCommand /bin/false"), "t", Options{})
	kindIs(t, err, Auth)
}

func TestARevokedKeyOfAHostIsRefused(t *testing.T) {
	sshd := sshtest.Start(t)
	list := filepath.Join(t.TempDir(), "krl")
	keygen(t, "-q", "-k", "-f", list, filepath.Join(sshd.Dir, "host.pub"))
	_, err := dial(t, sshd.Config("RevokedHostKeys "+list), "t", Options{})
	kindIs(t, err, Auth)
	assert.ErrorContains(t, err, "revokes the key")
	keygen(t, "-q", "-k", "-f", list, sshd.Stranger()+".pub")
	_, err = dial(t, sshd.Config("RevokedHostKeys "+list), "t", Options{})
	assert.NoError(t, err)
	_, err = dial(t, sshd.Config("RevokedHostKeys "+list+".gone"), "t", Options{})
	kindIs(t, err, Auth)

	known := keep(t, "@revoked * "+read(t, filepath.Join(sshd.Dir, "host.pub"))+read(t, sshd.KnownHosts))
	console := &typed{}
	_, err = dial(t, sshd.Config("UserKnownHostsFile "+known), "t", Options{Console: console})
	kindIs(t, err, Auth)
	assert.Contains(t, console.said(), "REVOKED HOST KEY")
}

func TestAChangedKeyTheConfigTakesGetsNoPasswordAndNoAgent(t *testing.T) {
	sshd := sshtest.Start(t)
	known := "UserKnownHostsFile " + keep(t, at(sshd)+read(t, sshd.Stranger()+".pub"))
	t.Setenv("SSH_AUTH_SOCK", lend(t, rawKey(t, sshd.Key)))
	console := &typed{}
	c, err := dial(t, sshd.Config(known, "StrictHostKeyChecking no", "ForwardAgent yes"), "t", Options{Console: console})
	require.NoError(t, err)
	out, _, _ := run(t, c, `echo "agent:$SSH_AUTH_SOCK"`, "")
	assert.Equal(t, "agent:\n", out)
	assert.Contains(t, console.said(), "IDENTIFICATION HAS CHANGED")
	_, err = dial(t, sshd.Config(known, "StrictHostKeyChecking no", "ExitOnForwardFailure yes"), "t", Options{})
	kindIs(t, err, Auth)
}

func TestAHostTeachesItsOtherKeys(t *testing.T) {
	kinds := sshtest.Kinds(t)
	var lines []string
	for _, kind := range kinds {
		if kind != ssh.KeyAlgoED25519 {
			path := filepath.Join(t.TempDir(), "key")
			keygen(t, "-q", "-t", kind, "-N", "", "-f", path)
			lines = append(lines, "HostKey "+path)
		}
	}
	sshd := sshtest.Start(t, lines...)
	text := "# mine\n" + at(sshd) + read(t, filepath.Join(sshd.Dir, "host.pub")) + at(sshd) + read(t, sshd.Stranger()+".pub")
	known := keep(t, text)
	_, err := dial(t, sshd.Config("UserKnownHostsFile "+known), "t", Options{})
	require.NoError(t, err)
	assert.Equal(t, text, read(t, known), "a file the config names is not changed by itself")
	_, err = dial(t, sshd.Config("UserKnownHostsFile "+known, "UpdateHostKeys yes"), "t", Options{})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(hostfile.Load([]string{known}, strings.TrimSpace(at(sshd)))) == len(kinds) }, wait, 10*time.Millisecond)
	assert.Contains(t, read(t, known), "# mine\n")
	assert.NotContains(t, read(t, known), strings.Fields(read(t, sshd.Stranger()+".pub"))[1], "a key the host no longer has goes")

	one := at(sshd) + read(t, filepath.Join(sshd.Dir, "host.pub"))
	known = keep(t, one)
	console := &typed{}
	c, err := dial(t, sshd.Config("UserKnownHostsFile "+known, "UpdateHostKeys ask"), "t", Options{Console: console})
	require.NoError(t, err)
	run(t, c, "true", "")
	assert.Equal(t, one, read(t, known), "ssh asks only where it runs no command")
	assert.Empty(t, console.said())
}

func TestACertificateThatDoesNotFitFallsBackToTheKey(t *testing.T) {
	sshd := sshtest.Start(t)
	conf, err := sshconf.Resolve(t.Context(), []string{"-F", sshd.Config("CASignatureAlgorithms ssh-ed25519")}, "t")
	require.NoError(t, err)
	s := &signIn{ctx: t.Context(), conf: conf}
	h, err := s.hostKeys()
	require.NoError(t, err)
	now := uint64(time.Now().Unix())
	good := ssh.Certificate{
		CertType: ssh.HostCert, ValidBefore: now + 100, ValidPrincipals: []string{"127.0.0.1"},
		Signature: &ssh.Signature{Format: ssh.KeyAlgoED25519},
	}
	assert.NoError(t, h.vouches(&good))
	wild := good
	wild.ValidPrincipals = []string{"other", "127.*"}
	assert.NoError(t, h.vouches(&wild))
	for want, change := range map[string]func(*ssh.Certificate){
		"not a host":     func(c *ssh.Certificate) { c.CertType = ssh.UserCert },
		"not yet":        func(c *ssh.Certificate) { c.ValidAfter = now + 50 },
		"expired":        func(c *ssh.Certificate) { c.ValidBefore = now - 1 },
		"not a listed":   func(c *ssh.Certificate) { c.ValidPrincipals = []string{"other", "128.*"} },
		"lacks":          func(c *ssh.Certificate) { c.ValidPrincipals = nil },
		"critical":       func(c *ssh.Certificate) { c.CriticalOptions = map[string]string{"x": ""} },
		"disallowed alg": func(c *ssh.Certificate) { c.Signature = &ssh.Signature{Format: ssh.KeyAlgoRSASHA512} },
	} {
		bad := good
		change(&bad)
		assert.ErrorContains(t, h.vouches(&bad), want)
	}
}

func TestTheAddressOfAHostCanHaveAKeyOfItsOwn(t *testing.T) {
	sshd := sshtest.Start(t)
	pub, other := read(t, filepath.Join(sshd.Dir, "host.pub")), read(t, sshd.Stranger()+".pub")
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pub))
	require.NoError(t, err)
	far := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 22}
	check := func(known, strict string, answers ...string) (string, *typed, error) {
		file := keep(t, known)
		conf, err := sshconf.Resolve(t.Context(), []string{
			"-F", "none", "-o", "CheckHostIP=yes", "-o", "UserKnownHostsFile=" + file, "-o", "GlobalKnownHostsFile=none",
			"-o", "StrictHostKeyChecking=" + strict,
		}, "box")
		require.NoError(t, err)
		console := &typed{answers: answers}
		s := &signIn{ctx: t.Context(), conf: conf, o: Options{Console: console, Logf: t.Logf}}
		h, err := s.hostKeys()
		require.NoError(t, err)
		_, err = h.algorithms()
		require.NoError(t, err)
		return file, console, h.verify("", far, key)
	}
	file, _, err := check("box "+pub, "yes")
	require.NoError(t, err)
	assert.Len(t, hostfile.Load([]string{file}, "192.0.2.7"), 1, "the address is added")
	file, console, err := check("other "+pub, "ask", "yes")
	require.NoError(t, err)
	assert.Contains(t, read(t, file), "box,192.0.2.7 ")
	assert.Contains(t, console.said(), "'box (192.0.2.7)'")
	assert.Contains(t, console.said(), "known by the following other names/addresses:\n    "+file+":1: other\n")
	both := "box " + pub + "192.0.2.7 " + other
	_, console, err = check(both, "ask", "yes")
	require.NoError(t, err)
	assert.Contains(t, console.said(), "differs from the key for the IP address")
	_, _, err = check(both, "yes")
	assert.Error(t, err)
	_, _, err = check(both, "no")
	assert.NoError(t, err)
	_, console, err = check("box "+other, "yes")
	assert.Error(t, err)
	assert.Contains(t, console.said(), "DNS SPOOFING")
}

func TestTheDNSVouchesOnlyForTheKeyItHas(t *testing.T) {
	public, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	key, err := ssh.NewPublicKey(public)
	require.NoError(t, err)
	sum := sha256.Sum256(key.Marshal())
	right := names.Fingerprint{Algorithm: 4, Hash: 2, Digest: sum[:]}
	wrong := names.Fingerprint{Algorithm: 4, Hash: 2, Digest: make([]byte, len(sum))}
	other := names.Fingerprint{Algorithm: 1, Hash: 2, Digest: make([]byte, len(sum))}
	short := names.Fingerprint{Algorithm: 4, Hash: 1, Digest: sum[:]}
	assert.True(t, matches([]names.Fingerprint{other, short, right}, key))
	assert.False(t, matches([]names.Fingerprint{right, wrong}, key))
	assert.False(t, matches([]names.Fingerprint{other}, key))
}

func TestTheSocketTakesTheSettingsOfTheConfig(t *testing.T) {
	sshd := sshtest.Start(t)
	interfaces, err := net.Interfaces()
	require.NoError(t, err)
	at := slices.IndexFunc(interfaces, func(one net.Interface) bool { return one.Flags&net.FlagLoopback != 0 })
	require.GreaterOrEqual(t, at, 0)
	c, err := dial(t, sshd.Config("BindInterface "+interfaces[at].Name, "IPQoS af21 cs1", "TCPKeepAlive no", "ConnectionAttempts 2"), "t", Options{})
	require.NoError(t, err)
	out, _, _ := run(t, c, `echo "${SSH_CONNECTION%% *}"`, "")
	assert.Equal(t, "127.0.0.1\n", out)
	local := "127.0.0.7"
	if ln, err := net.Listen("tcp", local+":0"); err == nil {
		ln.Close()
	} else {
		local = "127.0.0.1"
	}
	c, err = dial(t, sshd.Config("BindAddress "+local), "t", Options{})
	require.NoError(t, err)
	out, _, _ = run(t, c, `echo "${SSH_CONNECTION%% *}"`, "")
	assert.Equal(t, local+"\n", out)
	_, err = dial(t, sshd.Config("BindInterface none-such"), "t", Options{})
	kindIs(t, err, Network)
	for word, want := range map[string]int{"none": -1, "ef": 0xb8, "le": 4, "cs1": 0x20, "af43": 0x98, "va": 0xb0, "0x10": 16, "8": 8, "010": 10} {
		conf, err := sshconf.Resolve(t.Context(), []string{"-F", "none", "-o", "IPQoS=" + word}, "t")
		require.NoError(t, err)
		mark, err := marks(conf)
		require.NoError(t, err)
		assert.Equal(t, want, mark, word)
	}
	plain, err := sshconf.Resolve(t.Context(), []string{"-F", "none"}, "t")
	require.NoError(t, err)
	mark, err := marks(plain)
	require.NoError(t, err)
	assert.Equal(t, 0xb8, mark, "with no line of a config")
}

func TestAProxyCommandCanHandItsConnectionOver(t *testing.T) {
	if to := os.Getenv("GMUX_HAND_OVER"); to != "" {
		// This is the proxy command. Its output is the socket that takes the connection.
		conn, err := net.Dial("tcp", to)
		if err == nil {
			socket, _ := conn.(*net.TCPConn).File()
			err = syscall.Sendmsg(1, []byte{0}, syscall.UnixRights(int(socket.Fd())), nil, 0)
			// The other end closes once it has the socket. Before that, macOS can lose one whose sender is gone.
			_, _ = os.Stdin.Read(make([]byte, 1))
		}
		if err != nil {
			syscall.Exit(1)
		}
		syscall.Exit(0)
	}
	sshd := sshtest.Start(t)
	program, err := os.Executable()
	require.NoError(t, err)
	command := "ProxyCommand GMUX_HAND_OVER=%h:%p '" + program + "' -test.run='^" + t.Name() + "$'"
	c, err := dial(t, sshd.Config(command, "ProxyUseFdpass yes"), "t", Options{})
	require.NoError(t, err)
	out, _, _ := run(t, c, "echo handed", "")
	assert.Equal(t, "handed\n", out)
	_, err = dial(t, sshd.Config("ProxyCommand exit 1", "ProxyUseFdpass yes"), "t", Options{})
	kindIs(t, err, Network)
}

func TestALocalCommandRunsOnceTheConnectionIsUp(t *testing.T) {
	sshd := sshtest.Start(t)
	console := &typed{}
	line := "LocalCommand echo local %n %p %T"
	_, err := dial(t, sshd.Config("PermitLocalCommand yes", line), "t", Options{Console: console})
	require.NoError(t, err)
	assert.Contains(t, console.said(), fmt.Sprintf("local t %d NONE\n", sshd.Port))
	console = &typed{}
	_, err = dial(t, sshd.Config(line), "t", Options{Console: console})
	require.NoError(t, err)
	assert.Empty(t, console.said())
}
