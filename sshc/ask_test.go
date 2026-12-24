package sshc

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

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
