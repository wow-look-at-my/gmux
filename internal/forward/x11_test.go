package forward

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	// The server half stays this package, whatever carries the client.
	host "golang.org/x/crypto/ssh"
)

// The real cookie of the tests.
var realCookie = []byte("0123456789abcdef")

// setupOf is the first message of an X client.
func setupOf(order binary.AppendByteOrder, protocol string, data []byte) []byte {
	first := byte('l')
	if order.String() == "BigEndian" {
		first = 'B'
	}
	fill := func(b, text []byte) []byte {
		b = append(b, text...)
		return append(b, make([]byte, (4-len(text)%4)%4)...)
	}
	b := order.AppendUint16([]byte{first, 0}, 11)
	b = order.AppendUint16(b, 0)
	b = order.AppendUint16(b, uint16(len(protocol)))
	b = order.AppendUint16(b, uint16(len(data)))
	return fill(fill(append(b, 0, 0), []byte(protocol)), data)
}

// xServer is an X server that says what its client sends first, and answers it.
func xServer(t *testing.T, network, address string) (net.Addr, <-chan []byte) {
	t.Helper()
	listener, err := net.Listen(network, address)
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	heard := make(chan []byte, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				first := make([]byte, len(setupOf(binary.LittleEndian, magicCookie, realCookie)))
				_, _ = io.ReadFull(conn, first)
				heard <- first
				_, _ = conn.Write([]byte("drawn"))
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
	return listener.Addr(), heard
}

// asked is what a session asks for with x11-req.
type asked struct {
	Single   bool
	Protocol string
	Cookie   string
	Screen   uint32
}

// request makes the request of a session and reads it at the host.
func requestOf(t *testing.T, client *clientHalf, server *peer, x *X11) asked {
	t.Helper()
	got := make(chan asked, 1)
	go func() {
		open := <-server.opens
		_, requests, err := open.Accept()
		if err != nil {
			close(got)
			return
		}
		request := <-requests
		var a asked
		if request.Type == "x11-req" && host.Unmarshal(request.Payload, &a) == nil {
			got <- a
		}
		close(got)
		_ = request.Reply(true, nil)
	}()
	session, _, err := client.OpenChannel("session", nil)
	require.NoError(t, err)
	require.NoError(t, x.Request(session))
	a, ok := <-got
	require.True(t, ok, "the host saw no x11-req")
	return a
}

// draw opens an X connection from the host and returns the answer of the display.
func draw(t *testing.T, server *peer, setup []byte) (string, error) {
	t.Helper()
	channel, requests, err := server.conn.OpenChannel("x11", host.Marshal(struct {
		Origin string
		From   uint32
	}{"127.0.0.1", 1}))
	if err != nil {
		return "", err
	}
	go host.DiscardRequests(requests)
	// A display that refuses closes the channel while the message is still on its way.
	if _, err = channel.Write(setup); err == nil {
		err = channel.CloseWrite()
	}
	if !errors.Is(err, io.EOF) {
		require.NoError(t, err)
	}
	answer, err := io.ReadAll(channel)
	require.NoError(t, err)
	channel.Close()
	return string(answer), nil
}

func newX11(t *testing.T, client *clientHalf, display string, lines ...string) (*X11, *said) {
	t.Helper()
	log := &said{}
	x, err := NewX11(client, resolve(t, lines...), display, log.options())
	require.NoError(t, err)
	return x, log
}

func TestTheDisplayGetsTheRealCookieAndTheHostAFakeOne(t *testing.T) {
	t.Serial("the test moves xSockets, where local displays are, and looks at every goroutine of the process")
	xSockets = shortDir(t)
	_, heard := xServer(t, "unix", filepath.Join(xSockets, "X7"))
	t.Setenv("XAUTHORITY", cookies(t, authority{familyLocal, machine(t), "7", magicCookie, realCookie}))
	client, server := peers(t)
	x, log := newX11(t, client, ":7.2", "ForwardX11Trusted yes")
	assert.Empty(t, log.text())
	a := requestOf(t, client, server, x)
	fake, err := hex.DecodeString(a.Cookie)
	require.NoError(t, err)
	assert.Equal(t, asked{false, magicCookie, a.Cookie, 2}, a)
	assert.Len(t, fake, len(realCookie))
	assert.NotEqual(t, realCookie, fake)
	for _, order := range []binary.AppendByteOrder{binary.BigEndian, binary.LittleEndian} {
		answer, err := draw(t, server, setupOf(order, magicCookie, fake))
		require.NoError(t, err)
		assert.Equal(t, "drawn", answer)
		assert.Equal(t, setupOf(order, magicCookie, realCookie), <-heard)
	}
	for name, setup := range map[string][]byte{
		"the real cookie":     setupOf(binary.BigEndian, magicCookie, realCookie),
		"another protocol":    setupOf(binary.BigEndian, "XDM-AUTHORIZATION-", fake),
		"a cookie cut short":  setupOf(binary.BigEndian, magicCookie, fake[:8]),
		"no order of bytes":   append([]byte("x"), setupOf(binary.BigEndian, magicCookie, fake)[1:]...),
		"a message cut short": setupOf(binary.BigEndian, magicCookie, fake)[:20],
	} {
		answer, err := draw(t, server, setup)
		require.NoError(t, err)
		assert.Empty(t, answer, name)
		for _, first := range drain(heard) {
			assert.Equal(t, make([]byte, len(first)), first, "%s reached the display", name)
		}
	}
	assert.Contains(t, log.text(), "wrong authentication")
	_, err = NewX11(client, x.conf, ":7", Options{})
	assert.Error(t, err, "a connection takes one")
	require.NoError(t, client.Close())
	noneStays(t)
}

// drain takes what is there without a wait.
func drain(from <-chan []byte) (all [][]byte) {
	for {
		select {
		case one := <-from:
			all = append(all, one)
		default:
			return all
		}
	}
}

func TestADisplayWithNoCookieGetsOneThatIsMadeUp(t *testing.T) {
	address, heard := xServer(t, "tcp", "127.0.0.1:0")
	t.Setenv("XAUTHORITY", filepath.Join(t.TempDir(), "none"))
	client, server := peers(t)
	name := fmt.Sprintf("localhost:%d", address.(*net.TCPAddr).Port-xPort)
	x, log := newX11(t, client, name, "ForwardX11Trusted yes")
	assert.Contains(t, log.text(), "No xauth data")
	fake, err := hex.DecodeString(requestOf(t, client, server, x).Cookie)
	require.NoError(t, err)
	answer, err := draw(t, server, setupOf(binary.LittleEndian, magicCookie, fake))
	require.NoError(t, err)
	assert.Equal(t, "drawn", answer)
	first := <-heard
	assert.Equal(t, setupOf(binary.LittleEndian, magicCookie, x.real.data), first)
	assert.False(t, bytes.Contains(first, fake))
}

func TestASocketOfLaunchdIsADisplay(t *testing.T) {
	path := filepath.Join(shortDir(t), "org.xquartz:0")
	_, heard := xServer(t, "unix", path)
	t.Setenv("XAUTHORITY", cookies(t, authority{familyLocal, "org.xquartz", "0", magicCookie, realCookie}))
	client, server := peers(t)
	x, log := newX11(t, client, path+".1", "ForwardX11Trusted yes")
	assert.Empty(t, log.text())
	a := requestOf(t, client, server, x)
	fake, err := hex.DecodeString(a.Cookie)
	require.NoError(t, err)
	_, err = draw(t, server, setupOf(binary.LittleEndian, magicCookie, fake))
	require.NoError(t, err)
	assert.Equal(t, setupOf(binary.LittleEndian, magicCookie, realCookie), <-heard)
}

func TestAnUntrustedDisplayTakesNoConnectionAfterItsTime(t *testing.T) {
	t.Serial("the directory of the sockets of X servers is a package variable, and display 7 is this test's")
	xSockets = shortDir(t)
	xServer(t, "unix", filepath.Join(xSockets, "X7"))
	program, ran := xauth(t, cookies(t, authority{familyLocal, machine(t), "7", magicCookie, realCookie}))
	client, server := peers(t)
	x, log := newX11(t, client, "localhost:7", "ForwardX11Trusted no", "ForwardX11Timeout 5m", "XAuthLocation "+program)
	assert.Regexp(t, `^-f \S+/xauthfile generate unix:7 MIT-MAGIC-COOKIE-1 untrusted timeout 360\n$`, ran())
	assert.Equal(t, realCookie, x.real.data)
	assert.WithinDuration(t, time.Now().Add(301*time.Second), x.until, patience)
	assert.False(t, x.expired())

	late := *x
	late.until = time.Now().Add(-time.Second)
	_, err := late.swap(bytes.NewReader(setupOf(binary.LittleEndian, magicCookie, x.fake)))
	assert.ErrorIs(t, err, io.EOF)
	assert.Contains(t, log.text(), "ForwardX11Timeout expired")

	other, otherServer := peers(t)
	short, shortLog := newX11(t, other, ":7", "ForwardX11Trusted no", "ForwardX11Timeout 1", "XAuthLocation "+program)
	require.Eventually(t, short.expired, patience, 50*time.Millisecond)
	_, err = draw(t, otherServer, nil)
	var refusal *host.OpenChannelError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, host.Prohibited, refusal.Reason)
	assert.Contains(t, shortLog.text(), "ForwardX11Timeout expired")
	third, _ := peers(t)
	usual, _ := newX11(t, third, ":7", "ForwardX11Trusted no", "ForwardX11Timeout none", "XAuthLocation "+program)
	assert.WithinDuration(t, time.Now().Add(1201*time.Second), usual.until, patience)
	_ = server
}

func TestADisplayThatDoesNotAnswerRefusesTheConnection(t *testing.T) {
	t.Serial("display 9 must be missing, so the package looks for its socket in an empty directory here")
	xSockets = shortDir(t)
	t.Setenv("XAUTHORITY", cookies(t, authority{familyWild, "", "", magicCookie, realCookie}))
	client, server := peers(t)
	_, log := newX11(t, client, "unix:9", "ForwardX11Trusted yes")
	_, err := draw(t, server, nil)
	assert.Error(t, err)
	assert.Contains(t, log.text(), "connect to display unix:9 failed")
}
