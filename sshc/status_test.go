package sshc

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// sessions is an ssh server that takes anybody. end gets each command that is asked for.
func sessions(t *testing.T, end func(net.Conn, ssh.Channel)) string {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_, channels, requests, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for asked := range channels {
			channel, requests, err := asked.Accept()
			if err != nil {
				return
			}
			go func() {
				for request := range requests {
					_ = request.Reply(true, nil)
					if request.Type == "exec" {
						end(conn, channel)
					}
				}
			}()
		}
	}()
	known := filepath.Join(t.TempDir(), "known")
	return keep(t, fmt.Sprintf("Host t\nHostName 127.0.0.1\nPort %d\nUser me\nStrictHostKeyChecking no\nUserKnownHostsFile %s\nIdentityAgent none\nIdentityFile none\n",
		ln.Addr().(*net.TCPAddr).Port, known))
}

func TestACommandHasItsStatusOnlyOnceTheHostClosedItsChannel(t *testing.T) {
	said := func(channel ssh.Channel) {
		_, _ = channel.Write([]byte("half"))
		_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{3}))
	}
	for name, c := range map[string]struct {
		end  func(net.Conn, ssh.Channel)
		want int
	}{
		"closed": {func(_ net.Conn, channel ssh.Channel) { said(channel); channel.Close() }, 3},
		"lost":   {func(conn net.Conn, channel ssh.Channel) { said(channel); _ = conn.(*net.TCPConn).CloseWrite() }, lost},
	} {
		conn, err := dial(t, sessions(t, c.end), "t", Options{})
		require.NoError(t, err, name)
		in, _ := io.Pipe()
		s, err := conn.Start("true", in, io.Discard, io.Discard, nil)
		require.NoError(t, err, name)
		assert.Equal(t, c.want, s.Wait(), name)
	}
}

func TestTheLogSaysWhatEndedAConnection(t *testing.T) {
	lines := make(chan string, 9)
	conn, err := dial(t, sessions(t, func(conn net.Conn, _ ssh.Channel) { _, _ = conn.Write(make([]byte, 4096)) }), "t",
		Options{Logf: func(format string, args ...any) { lines <- fmt.Sprintf(format, args...) }})
	require.NoError(t, err)
	_, _, status := run(t, conn, "true", "")
	assert.Equal(t, lost, status)
	<-conn.Done()
	assert.Contains(t, <-lines, "t: the connection ended: ")

	conn, err = dial(t, sessions(t, nil), "t", Options{Logf: func(format string, args ...any) { lines <- fmt.Sprintf(format, args...) }})
	require.NoError(t, err)
	conn.Close()
	<-conn.Done()
	assert.Empty(t, lines, "this side ended it")
}
