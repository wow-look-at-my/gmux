package sshc

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/wow-look-at-my/go-tmux/internal/hostfile"
	"github.com/wow-look-at-my/go-tmux/internal/names"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

func shownKey(c *Conn) string { return c.client.Conn.(ssh.AlgorithmsConnMetadata).Algorithms().HostKey }

func TestEachKindOfKeySignsIn(t *testing.T) {
	for _, kind := range sshtest.Kinds(t) {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			host, user := filepath.Join(dir, "host"), filepath.Join(dir, "user")
			keygen(t, "-q", "-t", kind, "-N", "", "-f", host)
			keygen(t, "-q", "-t", kind, "-N", "", "-f", user)
			algorithm := kind
			if kind == ssh.KeyAlgoRSA {
				algorithm = ssh.KeyAlgoRSASHA512
			}
			// The host has no other kind of key.
			sshd := sshtest.Start(t, "HostKeyAlgorithms "+algorithm)
			require.NoError(t, os.WriteFile(filepath.Join(sshd.Dir, "host"), []byte(read(t, host)), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(sshd.Dir, "authorized_keys"), []byte(read(t, user+".pub")), 0o600))
			sshd.Reload()
			known := keep(t, at(sshd)+read(t, host+".pub"))

			ring := &kept{Agent: agent.NewKeyring()}
			c, err := dial(t, sshd.Config(
				"IdentityFile "+user, "UserKnownHostsFile "+known, "IdentityAgent "+serve(t, ring), "AddKeysToAgent yes"), "t", Options{})
			require.NoError(t, err)
			assert.Equal(t, algorithm, shownKey(c))
			if got := ring.added.Load(); assert.NotNil(t, got) {
				assert.Equal(t, user, got.Comment)
			}
			_, err = dial(t, sshd.Config(
				"IdentityFile "+user+".pub", "UserKnownHostsFile "+known, "IdentityAgent "+lend(t, rawKey(t, user))), "t", Options{})
			require.NoError(t, err)

			_, err = dial(t, sshd.Config(
				"IdentityFile "+user, "UserKnownHostsFile "+known, "PubkeyAcceptedAlgorithms -"+algorithm+",rsa-*"), "t", Options{})
			kindIs(t, err, Auth)
			assert.ErrorContains(t, err, "Permission denied")
			_, err = dial(t, sshd.Config("IdentityFile "+user, "UserKnownHostsFile "+keep(t, at(sshd)+read(t, user+".pub"))), "t", Options{})
			kindIs(t, err, Auth)
			assert.ErrorContains(t, err, "changed")
		})
	}
}

// host is an ssh server of this process. It opens no session, and then gets each connection.
func host(t *testing.T, config *ssh.ServerConfig, then func(*ssh.ServerConn)) (port int) {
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
				server, channels, requests, err := ssh.NewServerConn(conn, config)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(requests)
				if then != nil {
					go then(server)
				}
				for channel := range channels {
					_ = channel.Reject(ssh.ResourceShortage, "full")
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func made(t *testing.T, name string) (ssh.Signer, string) {
	text := sshtest.Made(t, name)
	signer, err := ssh.ParsePrivateKey(text)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, text, 0o600))
	return signer, path
}

func TestTheKeysOfANewOpenSSHSignIn(t *testing.T) {
	authority := sshtest.MadeKey(t, "ca.pub")
	for name, kind := range map[string]string{"mldsa44_ed25519": ssh.KeyAlgoMLDSA44Ed25519, "mldsa87_p384": ssh.KeyAlgoMLDSA87P384} {
		signer, path := made(t, name)
		only := func(taken ssh.PublicKey) *ssh.ServerConfig {
			checker := ssh.CertChecker{
				IsUserAuthority: func(key ssh.PublicKey) bool { return bytes.Equal(key.Marshal(), authority.Marshal()) },
				UserKeyFallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
					if taken == nil || !bytes.Equal(key.Marshal(), taken.Marshal()) {
						return nil, errors.New("another key")
					}
					return nil, nil
				},
			}
			config := &ssh.ServerConfig{
				PublicKeyAuthAlgorithms: ssh.SupportedAlgorithms().PublicKeyAuths, PublicKeyCallback: checker.Authenticate,
			}
			config.AddHostKey(signer)
			return config
		}
		try := func(port int, lines ...string) error {
			known := "[127.0.0.1]:" + strconv.Itoa(port) + " " + string(sshtest.Made(t, name+".pub"))
			c, err := dial(t, keep(t, strings.Join(append([]string{
				"Host t", "HostName 127.0.0.1", "Port " + strconv.Itoa(port), "User me", "IdentityFile " + path, "IdentityAgent none",
				"StrictHostKeyChecking yes", "UserKnownHostsFile " + keep(t, known),
			}, lines...), "\n")+"\n"), "t", Options{})
			if err == nil {
				assert.Equal(t, kind, shownKey(c))
			}
			return err
		}
		plain := host(t, only(signer.PublicKey()), nil)
		assert.NoError(t, try(plain), name)
		assert.ErrorContains(t, try(plain, "HostKeyAlgorithms -ssh-mldsa*"), "no common algorithm for host key", name)

		// This host knows the authority of the certificate, and not the key.
		certified := host(t, only(nil), nil)
		kindIs(t, try(certified), Auth)
		require.NoError(t, os.WriteFile(path+"-cert.pub", sshtest.Made(t, name+"-cert.pub"), 0o600))
		assert.NoError(t, try(certified), name)
		kindIs(t, try(certified, "PubkeyAcceptedAlgorithms -*-cert"), Auth)
	}
}

func TestACertificateOfTheAgentSignsIn(t *testing.T) {
	signer, path := made(t, "mldsa87_p384")
	authority := sshtest.MadeKey(t, "ca.pub")
	checker := ssh.CertChecker{
		IsUserAuthority: func(key ssh.PublicKey) bool { return bytes.Equal(key.Marshal(), authority.Marshal()) },
	}
	config := &ssh.ServerConfig{PublicKeyAuthAlgorithms: []string{ssh.KeyAlgoMLDSA87P384}, PublicKeyCallback: checker.Authenticate}
	config.AddHostKey(signer)
	ring := agent.NewKeyring()
	require.NoError(t, ring.Add(agent.AddedKey{
		PrivateKey: rawKey(t, path), Certificate: sshtest.MadeKey(t, "mldsa87_p384-cert.pub").(*ssh.Certificate),
	}))
	_, err := dial(t, keep(t, fmt.Sprintf(
		"Host t\nHostName 127.0.0.1\nPort %d\nUser me\nStrictHostKeyChecking no\nUserKnownHostsFile /dev/null\nIdentityAgent %s\nIdentityFile none\n",
		host(t, config, nil), serve(t, ring))), "t", Options{})
	require.NoError(t, err)
}

func TestTheHostOpensEitherChannelToTheAgent(t *testing.T) {
	signer, path := made(t, "mldsa44_ed25519")
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	seen, ready := make(chan int, 2), make(chan struct{})
	port := host(t, config, func(server *ssh.ServerConn) {
		// A host opens such a channel only for a session, so never before the client is ready for it.
		<-ready
		for _, name := range []string{"auth-agent@openssh.com", "agent-connect"} {
			channel, requests, err := server.OpenChannel(name, nil)
			if !assert.NoError(t, err, name) {
				break
			}
			go ssh.DiscardRequests(requests)
			keys, err := agent.NewClient(channel).List()
			assert.NoError(t, err, name)
			seen <- len(keys)
		}
		close(seen)
	})
	_, err := dial(t, keep(t, fmt.Sprintf(
		"Host t\nHostName 127.0.0.1\nPort %d\nUser me\nStrictHostKeyChecking no\nUserKnownHostsFile /dev/null\nIdentityAgent %s\nForwardAgent yes\nIdentityFile none\n",
		port, lend(t, rawKey(t, path)))), "t", Options{})
	require.NoError(t, err)
	close(ready)
	assert.Equal(t, 1, <-seen)
	assert.Equal(t, 1, <-seen)
}

func TestACertificateOfAHostCanHaveANewKindOfAuthority(t *testing.T) {
	cert := *sshtest.MadeKey(t, "mldsa44_ed25519-cert.pub").(*ssh.Certificate)
	cert.CertType, cert.ValidPrincipals = ssh.HostCert, []string{"box"}
	for value, fine := range map[string]bool{"+ssh-rsa": true, "-ssh-mldsa87-p384": false, "ssh-mldsa87-p384": true} {
		conf, err := sshconf.Resolve(t.Context(), []string{"-F", "none", "-o", "CASignatureAlgorithms=" + value}, "box")
		require.NoError(t, err)
		h, err := (&signIn{ctx: t.Context(), conf: conf}).hostKeys()
		require.NoError(t, err)
		if err := h.vouches(&cert); fine {
			assert.NoError(t, err, value)
		} else {
			assert.ErrorContains(t, err, "disallowed algorithm", value)
		}
	}
}

func TestTheDNSHasNumbersForTheNewKindsOfKey(t *testing.T) {
	for _, name := range []string{"mldsa44_ed25519", "mldsa87_p384"} {
		var records []names.Fingerprint
		for line := range strings.Lines(string(sshtest.Made(t, name+".sshfp"))) {
			words := strings.Fields(line)
			kind, err := strconv.Atoi(words[3])
			require.NoError(t, err)
			hash, err := strconv.Atoi(words[4])
			require.NoError(t, err)
			digest, err := hex.DecodeString(words[5])
			require.NoError(t, err)
			records = append(records, names.Fingerprint{Algorithm: uint8(kind), Hash: uint8(hash), Digest: digest})
		}
		require.Len(t, records, 2)
		assert.True(t, matches(records, sshtest.MadeKey(t, name+".pub")))
		assert.False(t, matches(records, sshtest.MadeKey(t, "ca.pub")))
	}
	assert.False(t, matches([]names.Fingerprint{{Algorithm: 3, Hash: 2}}, sshtest.MadeKey(t, "ecdsa384_sk.pub")), "ssh has no number for it")
}

func TestTheAgentIsLentByTheNameTheHostKnows(t *testing.T) {
	sshd := sshtest.Start(t)
	c, err := dial(t, sshd.Config("ForwardAgent yes", "IdentityAgent "+lend(t, rawKey(t, sshd.Key))), "t", Options{})
	require.NoError(t, err)
	out, said, status := run(t, c, "ssh-add -L", "")
	assert.Zero(t, status, said)
	assert.Contains(t, out, strings.Fields(read(t, sshd.Key+".pub"))[1])
}

// proving is a host that signs for the keys it says it has.
type proving struct {
	ssh.Conn
	keys []ssh.Signer
}

func (proving) SessionID() []byte { return []byte("one") }

func (p proving) SendRequest(name string, _ bool, _ []byte) (bool, []byte, error) {
	var answer []byte
	for _, key := range p.keys {
		signature, err := key.Sign(nil, ssh.Marshal(struct {
			Kind          string
			Session, Blob []byte
		}{name, p.SessionID(), key.PublicKey().Marshal()}))
		if err != nil {
			return false, nil, err
		}
		answer = append(answer, ssh.Marshal(struct{ Blob []byte }{ssh.Marshal(signature)})...)
	}
	return true, answer, nil
}

func TestNobodyTouchesTheSecurityKeyOfAHost(t *testing.T) {
	key, other := sshtest.Untouched(t), sshtest.Untouched(t)
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(key)
	port := host(t, config, nil)
	known := keep(t, fmt.Sprintf("[127.0.0.1]:%d %s", port, ssh.MarshalAuthorizedKey(key.PublicKey())))
	c, err := dial(t, keep(t, fmt.Sprintf(
		"Host t\nHostName 127.0.0.1\nPort %d\nUser me\nStrictHostKeyChecking yes\nUserKnownHostsFile %s\nIdentityAgent none\nIdentityFile none\n",
		port, known)), "t", Options{})
	require.NoError(t, err)
	assert.Equal(t, ssh.KeyAlgoSKED25519, shownKey(c))

	plan := &hostfile.Update{New: []ssh.PublicKey{key.PublicKey(), other.PublicKey()}}
	assert.NoError(t, prove(proving{keys: []ssh.Signer{key, other}}, plan))
	assert.Error(t, prove(proving{keys: []ssh.Signer{key, key}}, plan))
}
