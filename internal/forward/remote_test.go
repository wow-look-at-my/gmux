package forward

import (
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

func TestAPortOfTheHostReachesATargetHere(t *testing.T) {
	t.Serial("the stacks of all goroutines tell whether Close ended the remote forwards of this one test")
	server := sshtest.Start(t)
	port, target := freePort(t), echoPort(t)
	f, log := opened(t, server, fmt.Sprintf("RemoteForward %d localhost:%d", port, target), fmt.Sprintf("RemoteForward 0 localhost:%d", target))
	bound := f.Bound()
	require.Len(t, bound, 2)
	assert.Equal(t, port, bound[0].ListenPort)
	assert.NotZero(t, bound[1].ListenPort)
	assert.Contains(t, log.text(), fmt.Sprintf("Allocated port %d for remote forward to localhost:%d", bound[1].ListenPort, target))
	for _, rule := range bound {
		assert.Equal(t, "heard back", tell(t, reach(t, "tcp", at(rule.ListenPort)), "back"))
	}
	idle := reach(t, "tcp", at(port))
	defer idle.Close()
	f.Close()
	for _, rule := range bound {
		refused(t, "tcp", at(rule.ListenPort))
	}
	require.NoError(t, idle.SetDeadline(time.Now().Add(patience)))
	_, err := io.ReadAll(idle)
	var late net.Error
	assert.False(t, errors.As(err, &late) && late.Timeout(), "Close ends a connection that is open")
	noneStays(t)
	_, _, err = f.client.SendRequest("keepalive@openssh.com", true, nil)
	assert.NoError(t, err, "the connection itself stays")
}

func TestTheHostListensWhereTheConfigSays(t *testing.T) {
	server := sshtest.Start(t, "GatewayPorts clientspecified")
	target := echoPort(t)
	for _, host := range []string{"", "localhost:", "127.0.0.1:", "*:", ":", "0.0.0.0:"} {
		f, log := opened(t, server, fmt.Sprintf("RemoteForward %s0 localhost:%d", host, target), "ExitOnForwardFailure yes")
		port := f.Bound()[0].ListenPort
		assert.Equal(t, "heard in", tell(t, reach(t, "tcp", at(port)), "in"), "%q: %s", host, log.text())
		f.Close()
		refused(t, "tcp", at(port))
	}
}

func TestAPortOfTheHostThatIsTakenIsALineOfTheLogOrAnError(t *testing.T) {
	t.Serial("the refusal of a remote port ends in a check that reads every goroutine there is")
	server := sshtest.Start(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer taken.Close()
	port, good := taken.Addr().(*net.TCPAddr).Port, freePort(t)
	lines := []string{
		fmt.Sprintf("RemoteForward 127.0.0.1:%d localhost:%d", good, echoPort(t)),
		fmt.Sprintf("RemoteForward 127.0.0.1:%d localhost:1", port),
	}
	// Without a choice of its own the server listens on the loopback of both families, and one is free.
	server = sshtest.Start(t, "GatewayPorts clientspecified")
	f, log := opened(t, server, lines...)
	assert.Contains(t, log.text(), fmt.Sprintf("remote port forwarding failed for listen port %d", port))
	assert.Equal(t, "heard on", tell(t, reach(t, "tcp", at(good)), "on"))
	f.Close()

	conf := resolve(t, append(lines, "ExitOnForwardFailure yes")...)
	rules, err := Rules(conf)
	require.NoError(t, err)
	_, err = Open(signIn(t, server), conf, rules, Options{})
	assert.ErrorIs(t, err, errRefused)
	refused(t, "tcp", at(good))
	noneStays(t)
}

func TestATargetHereThatRefusesEndsTheConnectionOfTheHost(t *testing.T) {
	server := sshtest.Start(t)
	f, log := opened(t, server, fmt.Sprintf("RemoteForward 0 localhost:%d", freePort(t)))
	conn := reach(t, "tcp", at(f.Bound()[0].ListenPort))
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(patience)))
	_, err := io.ReadAll(conn)
	var late net.Error
	assert.False(t, errors.As(err, &late) && late.Timeout())
	assert.Contains(t, log.text(), "failed")
}

func TestSocketsOfTheHostForwardToSocketsAndPortsHere(t *testing.T) {
	t.Serial("unix socket forwards of a parallel test would show up in the search for what stayed")
	server := sshtest.Start(t)
	dir := shortDir(t)
	target := filepath.Join(dir, "target")
	echo(t, "unix", target)
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	f, log := opened(t, server, "RemoteForward "+first+" "+target, fmt.Sprintf("RemoteForward %s localhost:%d", second, echoPort(t)),
		"RemoteForward 0 "+target)
	require.Len(t, f.Bound(), 3, log.text())
	assert.Equal(t, "heard a", tell(t, reach(t, "unix", first), "a"))
	assert.Equal(t, "heard b", tell(t, reach(t, "unix", second), "b"))
	assert.Equal(t, "heard c", tell(t, reach(t, "tcp", at(f.Bound()[2].ListenPort)), "c"))
	f.Close()
	refused(t, "unix", first)
	noneStays(t)
}

func TestASocksPortOfTheHostReachesWhatPermitRemoteOpenAllows(t *testing.T) {
	t.Serial("a SOCKS client that never speaks holds a goroutine, and the test proves that it goes")
	server := sshtest.Start(t)
	target := echoPort(t)
	f, _ := opened(t, server, "RemoteForward 0")
	port := f.Bound()[0].ListenPort
	for _, kind := range socksKinds {
		conn := reach(t, "tcp", at(port))
		host := "127.0.0.1"
		if kind == "4a" {
			host = "localhost"
		}
		_, err := throughSocks(t, conn, kind, host, target)
		require.NoError(t, err, kind)
		assert.Equal(t, "heard "+kind, tell(t, conn, kind))
	}
	f.Close()

	f, log := opened(t, server, "RemoteForward 0", fmt.Sprintf("PermitRemoteOpen localhost:%d", target))
	port = f.Bound()[0].ListenPort
	conn := reach(t, "tcp", at(port))
	_, err := throughSocks(t, conn, "5 by name", "localhost", target)
	require.NoError(t, err)
	assert.Equal(t, "heard yes", tell(t, conn, "yes"))
	conn = reach(t, "tcp", at(port))
	defer conn.Close()
	_, err = throughSocks(t, conn, "5 by name", "127.0.0.1", target)
	assert.Error(t, err)
	assert.Contains(t, log.text(), "PermitRemoteOpen does not permit 127.0.0.1")

	bad := reach(t, "tcp", at(port))
	defer bad.Close()
	_, err = bad.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
	require.NoError(t, err)
	rest, _ := io.ReadAll(bad)
	assert.Empty(t, rest)

	// A client that says nothing still ends with the forwards.
	quiet := reach(t, "tcp", at(port))
	defer quiet.Close()
	f.Close()
	noneStays(t)
}
