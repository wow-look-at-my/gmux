package sshc

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

// takes is an agent that has no key and takes each. It returns its socket,
// and what it was given.
func takes(t *testing.T) (socket string, given <-chan []byte) {
	const listKeys, keyList, failure = 11, 12, 5
	dir, err := os.MkdirTemp("", "ag")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket = filepath.Join(dir, "a")
	ln, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	got := make(chan []byte, 1)
	serve := func(conn net.Conn) {
		defer conn.Close()
		for {
			var size [4]byte
			if _, err := io.ReadFull(conn, size[:]); err != nil {
				return
			}
			message := make([]byte, binary.BigEndian.Uint32(size[:]))
			if _, err := io.ReadFull(conn, message); err != nil {
				return
			}
			answer := []byte{failure}
			switch message[0] {
			case listKeys:
				answer = []byte{keyList, 0, 0, 0, 0}
			case agentAddConstrained:
				got <- message[1:]
				answer = []byte{agentSuccess}
			}
			_, _ = conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(answer))), answer...))
		}
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	return socket, got
}

func TestTheAgentGetsASecurityKey(t *testing.T) {
	// This helper signs nothing. The agent has the key before that.
	t.Setenv("SSH_SK_HELPER", "true")
	config := &ssh.ServerConfig{
		PublicKeyAuthAlgorithms: []string{ssh.KeyAlgoSKECDSA384},
		PublicKeyCallback:       func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil },
	}
	signer, _ := made(t, "mldsa44_ed25519")
	config.AddHostKey(signer)
	port := host(t, config, nil)
	open := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(open, sshtest.Made(t, "ecdsa384_sk"), 0o600))
	locked := filepath.Join(t.TempDir(), "locked")
	require.NoError(t, os.WriteFile(locked, sshtest.Made(t, "ecdsa384_sk_locked"), 0o600))

	for _, path := range []string{open, locked} {
		socket, given := takes(t)
		_, err := dial(t, keep(t, fmt.Sprintf(
			"Host t\nHostName 127.0.0.1\nPort %d\nUser me\nStrictHostKeyChecking no\nUserKnownHostsFile /dev/null\nIdentityAgent %s\nIdentityFile %s\nAddKeysToAgent yes\nSecurityKeyProvider /a/provider.so\n",
			port, socket, path)), "t", Options{Console: &typed{answers: []string{"passphrase"}}})
		kindIs(t, err, Auth)
		select {
		case message := <-given:
			assert.True(t, bytes.HasPrefix(message, sshtest.MadeKey(t, "ecdsa384_sk.pub").Marshal()), "the key comes first")
			assert.Contains(t, string(message), path)
			assert.Contains(t, string(message), "sk-provider@openssh.com\x00\x00\x00\x0e/a/provider.so")
		default:
			assert.Fail(t, "the agent got no key", path)
		}
	}
}
