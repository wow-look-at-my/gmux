package forward

import (
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

func TestALocalPortReachesATargetOfTheHost(t *testing.T) {
	t.Serial("the test looks for goroutines a closed local forward leaves, and those of another test look the same")
	server := sshtest.Start(t)
	port := freePort(t)
	f, _ := opened(t, server, fmt.Sprintf("LocalForward %d localhost:%d", port, echoPort(t)))
	assert.Len(t, f.Bound(), 1)
	assert.Equal(t, "heard one", tell(t, reach(t, "tcp", at(port)), "one"))
	assert.Equal(t, "heard two", tell(t, reach(t, "tcp", at(port)), "two"))

	idle := reach(t, "tcp", at(port))
	defer idle.Close()
	_, err := idle.Write([]byte("x"))
	require.NoError(t, err)
	f.Close()
	refused(t, "tcp", at(port))
	require.NoError(t, idle.SetDeadline(time.Now().Add(patience)))
	_, err = io.ReadAll(idle)
	assert.NotErrorIs(t, err, os.ErrDeadlineExceeded, "Close ends a connection that is open")
	assert.Empty(t, f.Bound())
	noneStays(t)
}

func TestALargeAnswerArrivesWhole(t *testing.T) {
	server := sshtest.Start(t)
	port := freePort(t)
	opened(t, server, fmt.Sprintf("LocalForward %d localhost:%d", port, echoPort(t)))
	raw := make([]byte, 8<<20)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	assert.True(t, "heard "+string(raw) == tell(t, reach(t, "tcp", at(port)), string(raw)), "bytes were lost on the way")
}

func TestTheEndOfTheConnectionEndsTheForwards(t *testing.T) {
	t.Serial("goroutines are counted after the client goes away, so no other connection can be open")
	server := sshtest.Start(t)
	port := freePort(t)
	conf := resolve(t, fmt.Sprintf("LocalForward %d localhost:%d", port, echoPort(t)), "RemoteForward 0 localhost:1")
	rules, err := Rules(conf)
	require.NoError(t, err)
	client := signIn(t, server)
	_, err = Open(client, conf, rules, Options{})
	require.NoError(t, err)
	idle := reach(t, "tcp", at(port))
	defer idle.Close()
	require.NoError(t, client.Close())
	refused(t, "tcp", at(port))
	noneStays(t)
}

func TestLocalForwardsListenOnTheLoopbackOnly(t *testing.T) {
	server := sshtest.Start(t)
	for _, one := range []struct {
		gateway, host string
		want          []string
	}{
		{"no", "", []string{"127.0.0.1", "::1"}},
		{"no", "localhost:", []string{"127.0.0.1", "::1"}},
		{"no", "127.0.0.1:", []string{"127.0.0.1"}},
		{"no", "*:", []string{"0.0.0.0", "::"}},
		{"no", ":", []string{"0.0.0.0", "::"}},
		{"yes", "", []string{"0.0.0.0", "::"}},
		{"yes", "localhost:", []string{"127.0.0.1", "::1"}},
		{"yes", "[::1]:", []string{"::1"}},
	} {
		conf := resolve(t, "GatewayPorts "+one.gateway, fmt.Sprintf("LocalForward %s%d db:80", one.host, freePort(t)))
		rules, err := Rules(conf)
		require.NoError(t, err)
		f := &Forwards{ctx: t.Context(), conf: conf}
		got, err := f.addresses(rules[0].ListenHost)
		require.NoError(t, err)
		assert.Equal(t, one.want, got, "GatewayPorts %s and %q", one.gateway, one.host)
	}
	port := freePort(t)
	opened(t, server, "GatewayPorts yes", fmt.Sprintf("LocalForward %d localhost:%d", port, echoPort(t)))
	for _, address := range outerAddress(t) {
		assert.Equal(t, "heard out", tell(t, reach(t, "tcp4", fmt.Sprintf("%s:%d", address, port)), "out"))
	}
	port = freePort(t)
	opened(t, server, fmt.Sprintf("LocalForward %d localhost:%d", port, echoPort(t)))
	for _, address := range outerAddress(t) {
		refused(t, "tcp4", fmt.Sprintf("%s:%d", address, port))
	}
}

// outerAddress are the IPv4 addresses of the machine that others can use.
func outerAddress(t *testing.T) []string {
	t.Helper()
	all, err := net.InterfaceAddrs()
	require.NoError(t, err)
	var out []string
	for _, one := range all {
		if network, ok := one.(*net.IPNet); ok && network.IP.To4() != nil && !network.IP.IsLoopback() {
			out = append(out, network.IP.String())
		}
	}
	return out
}

func TestTheAddressFamilyBoundsTheListeners(t *testing.T) {
	for family, want := range map[string]string{"inet": "127.0.0.1", "inet6": "::1"} {
		f := &Forwards{ctx: t.Context(), conf: resolve(t, "AddressFamily "+family)}
		got, err := f.addresses("")
		require.NoError(t, err)
		assert.Equal(t, []string{want}, got)
	}
}

func TestAPortThatIsTakenIsALineOfTheLogOrAnError(t *testing.T) {
	t.Serial("a failed Open must clean up after itself, which only the stacks of the whole process show")
	server := sshtest.Start(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer taken.Close()
	port, good := taken.Addr().(*net.TCPAddr).Port, freePort(t)
	lines := []string{
		fmt.Sprintf("LocalForward 127.0.0.1:%d localhost:1", port),
		fmt.Sprintf("LocalForward 127.0.0.1:%d localhost:%d", good, echoPort(t)),
	}
	f, log := opened(t, server, lines...)
	assert.Contains(t, log.text(), fmt.Sprintf("local port forwarding failed for listen port %d", port))
	assert.Len(t, f.Bound(), 1)
	assert.Equal(t, "heard still", tell(t, reach(t, "tcp", at(good)), "still"))
	f.Close()

	conf := resolve(t, append(lines, "ExitOnForwardFailure yes")...)
	rules, err := Rules(conf)
	require.NoError(t, err)
	_, err = Open(signIn(t, server), conf, rules, Options{})
	assert.ErrorContains(t, err, fmt.Sprintf("listen port %d", port))
	refused(t, "tcp", at(good))
	noneStays(t)
}

func TestATargetThatRefusesIsALineOfTheLog(t *testing.T) {
	server := sshtest.Start(t)
	port := freePort(t)
	_, log := opened(t, server, fmt.Sprintf("LocalForward %d localhost:%d", port, freePort(t)), "ExitOnForwardFailure yes")
	conn := reach(t, "tcp", at(port))
	defer conn.Close()
	rest, _ := io.ReadAll(conn)
	assert.Empty(t, rest)
	assert.Contains(t, log.text(), "open failed")
}

func TestUnixSocketsForwardFromHereAndToTheHost(t *testing.T) {
	server := sshtest.Start(t)
	dir := shortDir(t)
	here, there := filepath.Join(dir, "here"), filepath.Join(dir, "there")
	echo(t, "unix", there)
	port := freePort(t)
	f, _ := opened(t, server, "LocalForward "+here+" "+there, fmt.Sprintf("LocalForward %d %s", port, there))
	assert.Equal(t, "heard sock", tell(t, reach(t, "unix", here), "sock"))
	assert.Equal(t, "heard port", tell(t, reach(t, "tcp", at(port)), "port"))
	info, err := os.Stat(here)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	f.Close()
	assert.NoFileExists(t, here)
}

func TestTheMaskAndTheUnlinkOfASocketAreTheConfigs(t *testing.T) {
	server := sshtest.Start(t)
	here := filepath.Join(shortDir(t), "here")
	write(t, here, "in the way")
	line := fmt.Sprintf("LocalForward %s localhost:%d", here, echoPort(t))
	_, log := opened(t, server, line)
	assert.Contains(t, log.text(), "listen path "+here)
	opened(t, server, line, "StreamLocalBindUnlink yes", "StreamLocalBindMask 0111")
	info, err := os.Stat(here)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o666), info.Mode().Perm())
	assert.Equal(t, "heard new", tell(t, reach(t, "unix", here), "new"))

	f := &Forwards{ctx: t.Context(), conf: resolve(t, "StreamLocalBindMask 0999")}
	_, err = f.listenSocket(Rule{ListenPath: here + "2"})
	assert.ErrorContains(t, err, "not a mask")
}

func TestASocketThatAnotherForwardTookOverStays(t *testing.T) {
	server := sshtest.Start(t)
	dir := shortDir(t)
	here := filepath.Join(dir, "here")
	line := fmt.Sprintf("LocalForward %s localhost:%d", here, echoPort(t))
	first, _ := opened(t, server, line)
	second, _ := opened(t, server, line, "StreamLocalBindUnlink yes")
	first.Close()
	assert.Equal(t, "heard on", tell(t, reach(t, "unix", here), "on"))
	second.Close()
	assert.NoFileExists(t, here)

	// What is in the way is not a file, and ssh takes only files away.
	folder := filepath.Join(dir, "folder")
	require.NoError(t, os.Mkdir(folder, 0o700))
	_, log := opened(t, server, fmt.Sprintf("LocalForward %s localhost:80", folder), "StreamLocalBindUnlink yes")
	assert.DirExists(t, folder)
	assert.Contains(t, log.text(), "unlink "+folder)
}

func TestALocalSocksPortReachesWhatTheRequestNames(t *testing.T) {
	server := sshtest.Start(t)
	port, target := freePort(t), echoPort(t)
	opened(t, server, fmt.Sprintf("DynamicForward %d", port))
	for _, kind := range socksKinds {
		host := "127.0.0.1"
		if strings.HasSuffix(kind, "a") || strings.HasSuffix(kind, "name") {
			host = "localhost"
		}
		conn := reach(t, "tcp", at(port))
		answer, err := throughSocks(t, conn, kind, host, target)
		require.NoError(t, err, kind)
		if kind[0] == '4' {
			assert.Equal(t, []byte{0, 90, 0, 0, 0, 0, 0, 0}, answer)
		} else {
			assert.Equal(t, []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}, answer)
		}
		assert.Equal(t, "heard "+kind, tell(t, conn, kind))
	}
	conn := reach(t, "tcp", at(port))
	defer conn.Close()
	_, err := throughSocks(t, conn, "5", "127.0.0.1", freePort(t))
	assert.Error(t, err, "a target that refuses gets no answer, as from ssh")
}

func TestASecondOpenOnAConnectionIsRefused(t *testing.T) {
	server := sshtest.Start(t)
	conf := resolve(t, "RemoteForward 0 localhost:1")
	rules, err := Rules(conf)
	require.NoError(t, err)
	client := signIn(t, server)
	f, err := Open(client, conf, rules, Options{})
	require.NoError(t, err)
	defer f.Close()
	_, err = Open(client, conf, rules, Options{})
	assert.Error(t, err)
	none, err := Open(client, conf, nil, Options{})
	require.NoError(t, err)
	none.Close()
}
