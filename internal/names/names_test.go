package names

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const wait = 10 * time.Second

// reply is one answer of mDNSResponder as it goes over the socket.
func reply(flags uint32, code int32, kind uint16, data []byte) []byte {
	body := binary.BigEndian.AppendUint32(nil, flags)
	body = binary.BigEndian.AppendUint32(body, 4)
	body = binary.BigEndian.AppendUint32(body, uint32(code))
	body = append(body, "box.example.com.\x00"...)
	body = binary.BigEndian.AppendUint16(body, kind)
	body = binary.BigEndian.AppendUint16(body, 1)
	body = binary.BigEndian.AppendUint16(body, uint16(len(data)))
	body = binary.BigEndian.AppendUint32(append(body, data...), 60)
	packet := make([]byte, responderHeader)
	binary.BigEndian.PutUint32(packet, responderVersion)
	binary.BigEndian.PutUint32(packet[4:], uint32(len(body)))
	return append(packet, body...)
}

// respond plays mDNSResponder: it gives each question the answers. It returns the questions.
func respond(t *testing.T, code int32, answers ...[]byte) <-chan string {
	dir, err := os.MkdirTemp("", "md")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	t.Setenv("DNSSD_UDS_PATH", path)
	questions := make(chan string, 10)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			header := make([]byte, responderHeader)
			if _, err := io.ReadFull(conn, header); err != nil {
				return
			}
			body := make([]byte, binary.BigEndian.Uint32(header[4:]))
			_, _ = io.ReadFull(conn, body)
			questions <- string(body)
			_ = binary.Write(conn, binary.BigEndian, code)
			for _, answer := range answers {
				_, _ = conn.Write(answer)
			}
		}
	}()
	return questions
}

func TestNamesComeFromTheServiceOfMacOS(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	v4, v6 := []byte{192, 0, 2, 7}, netip.MustParseAddr("fe80::1").AsSlice()
	questions := respond(t, 0, reply(flagAdd, 0, 5, []byte("alias")), reply(flagAdd, 0, 1, v4), reply(flagAdd, 0, 28, v6))
	got, err := asked(ctx, "tcp", "box")
	require.NoError(t, err)
	assert.Equal(t, Host{Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.7"), netip.MustParseAddr("fe80::1%4")}, Canonical: "box.example.com"}, got)
	assert.Equal(t, "\x00\x00\x10\x00\x00\x00\x00\x00\x00\x00\x00\x00box\x00", <-questions)

	respond(t, 0, reply(0, noSuchRecord, 0, nil), reply(flagAdd, 0, 1, v4))
	got, err = asked(ctx, "tcp", "box")
	require.NoError(t, err, "the other kind of address is enough")
	assert.Len(t, got.Addresses, 1)

	respond(t, 0, reply(0, noSuchRecord, 0, nil), reply(0, noSuchRecord, 0, nil))
	_, err = asked(ctx, "tcp", "box")
	assert.ErrorContains(t, err, "could not resolve hostname box")
	assert.NotErrorIs(t, err, errNoResponder)

	respond(t, -65537)
	_, err = asked(ctx, "tcp", "box")
	assert.ErrorIs(t, err, errNoResponder, "Go's own look-up stands in")
}

func TestTheNamesOfThisMachineResolve(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	// On a Mac this asks the real service.
	conn, err := Dial(ctx, &net.Dialer{}, "tcp", "localhost", port)
	require.NoError(t, err)
	conn.Close()
	if _, err := os.Stat("/var/run/mDNSResponder"); err == nil {
		got, err := asked(ctx, "tcp4", "localhost")
		require.NoError(t, err)
		assert.Contains(t, got.Addresses, netip.MustParseAddr("127.0.0.1"))
	}
}

func TestTheFirstAddressThatAnswersIsUsed(t *testing.T) {
	stuck, dead, good := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.3")
	here, there := net.Pipe()
	defer there.Close()
	conn, err := dialFirst(t.Context(), []netip.Addr{stuck, dead, good}, func(ctx context.Context, to netip.Addr) (net.Conn, error) {
		switch to {
		case stuck:
			<-ctx.Done()
			return nil, ctx.Err()
		case dead:
			return nil, errors.New("refused")
		}
		return here, nil
	})
	require.NoError(t, err)
	assert.Equal(t, here, conn)
	_, err = dialFirst(t.Context(), []netip.Addr{dead, dead}, func(context.Context, netip.Addr) (net.Conn, error) {
		return nil, errors.New("refused")
	})
	assert.ErrorContains(t, err, "refused")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err = dialFirst(ctx, []netip.Addr{stuck}, func(ctx context.Context, _ netip.Addr) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}
