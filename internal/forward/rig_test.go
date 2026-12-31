package forward

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

const patience = 10 * time.Second

// said keeps the lines of a log.
type said struct {
	mu    sync.Mutex
	lines []string
}

func (s *said) options() Options {
	return Options{Logf: func(format string, args ...any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.lines = append(s.lines, fmt.Sprintf(format, args...))
	}}
}

func (s *said) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.lines, "\n")
}

// resolve reads a config that has the lines given for its one host.
func resolve(t *testing.T, lines ...string) *sshconf.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte("Host t\n\t"+strings.Join(lines, "\n\t")+"\n"), 0o600))
	conf, err := sshconf.Resolve(t.Context(), []string{"-F", path}, "t")
	require.NoError(t, err)
	return conf
}

// signIn connects to a real sshd.
func signIn(t *testing.T, server *sshtest.Server) *ssh.Client {
	t.Helper()
	pem, err := os.ReadFile(server.Key)
	require.NoError(t, err)
	key, err := ssh.ParsePrivateKey(pem)
	require.NoError(t, err)
	me, err := user.Current()
	require.NoError(t, err)
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(server.Port)))
	require.NoError(t, err)
	return clientOn(t, conn, me.Username, ssh.PublicKeys(key))
}

func clientOn(t *testing.T, conn net.Conn, user string, auth ...ssh.AuthMethod) *ssh.Client {
	t.Helper()
	c, opens, requests, err := ssh.NewClientConn(conn, "t", &ssh.ClientConfig{
		User: user, Auth: auth, HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	require.NoError(t, err)
	client := ssh.NewClient(c, opens, requests)
	t.Cleanup(func() { client.Close() })
	return client
}

// opened opens the forwards of a config on a connection to a real sshd.
func opened(t *testing.T, server *sshtest.Server, lines ...string) (*Forwards, *said) {
	t.Helper()
	conf := resolve(t, lines...)
	rules, err := Rules(conf)
	require.NoError(t, err)
	log := &said{}
	f, err := Open(signIn(t, server), conf, rules, log.options())
	require.NoError(t, err)
	t.Cleanup(f.Close)
	return f, log
}

// echo is a target that answers when its client has sent everything. The answer needs both halves of a connection.
func echo(t *testing.T, network, address string) net.Addr {
	t.Helper()
	listener, err := net.Listen(network, address)
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				all, _ := io.ReadAll(conn)
				_, _ = conn.Write(append([]byte("heard "), all...))
			}()
		}
	}()
	return listener.Addr()
}

// clientHalf is the client of a connection. A file with the server half has no import of its own for it.
type clientHalf = ssh.Client

func echoPort(t *testing.T) int { return echo(t, "tcp", "127.0.0.1:0").(*net.TCPAddr).Port }

// tell sends a text, ends its half and returns the answer.
func tell(t *testing.T, conn net.Conn, text string) string {
	t.Helper()
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(patience)))
	_, err := io.WriteString(conn, text)
	require.NoError(t, err)
	closeWrite(conn)
	answer, err := io.ReadAll(conn)
	require.NoError(t, err)
	return string(answer)
}

func reach(t *testing.T, network, address string) net.Conn {
	t.Helper()
	conn, err := net.Dial(network, address)
	require.NoError(t, err)
	return conn
}

func at(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }

// refused checks that nothing listens at an address, or stops to.
func refused(t *testing.T, network, address string) {
	t.Helper()
	assert.Eventually(t, func() bool {
		conn, err := net.Dial(network, address)
		if err == nil {
			conn.Close()
		}
		return err != nil
	}, patience, 10*time.Millisecond, "%s still listens", address)
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// shortDir is a directory whose sockets have paths the system takes.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "fw")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

var ownFrame = regexp.MustCompile(`/internal/forward/\w+\.go`)

// noneStays checks that no goroutine of the package is left. turnAway stays until the connection is over.
func noneStays(t *testing.T) {
	t.Helper()
	var left string
	assert.Eventually(t, func() bool {
		buf := make([]byte, 4<<20)
		for _, stack := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(stack, "/internal/forward.turnAway(") {
				continue
			}
			for _, frame := range ownFrame.FindAllString(stack, -1) {
				if !strings.HasSuffix(frame, "_test.go") {
					left = stack
					return false
				}
			}
		}
		return true
	}, patience, 20*time.Millisecond)
	if t.Failed() {
		t.Log(left)
	}
}
