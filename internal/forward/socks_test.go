package forward

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

// The kinds of SOCKS request the tests make.
var socksKinds = []string{"4", "4a", "5", "5 by name"}

// socksRequest is what a client sends, in one piece for SOCKS4 and after its greeting for SOCKS5.
func socksRequest(kind, host string, port int) []byte {
	address, _ := netip.ParseAddr(host)
	number := binary.BigEndian.AppendUint16(nil, uint16(port))
	switch kind {
	case "4":
		return append(append(append([]byte{4, 1}, number...), address.AsSlice()...), "me\x00"...)
	case "4a":
		return append(append([]byte{4, 1}, number...), "\x00\x00\x00\x01me\x00"+host+"\x00"...)
	case "5":
		family := byte(1)
		if address.Is6() {
			family = 4
		}
		return append(append([]byte{5, 1, 0, family}, address.AsSlice()...), number...)
	}
	return append(append([]byte{5, 1, 0, 3, byte(len(host))}, host...), number...)
}

// throughSocks asks a SOCKS server for a target. It returns the bytes of the last answer.
func throughSocks(t *testing.T, conn net.Conn, kind, host string, port int) ([]byte, error) {
	t.Helper()
	size := 8
	if strings.HasPrefix(kind, "5") {
		size = 10
		_, err := conn.Write([]byte{5, 2, 2, 0})
		require.NoError(t, err)
		method := make([]byte, 2)
		if _, err := io.ReadFull(conn, method); err != nil {
			return nil, err
		}
		assert.Equal(t, []byte{5, 0}, method)
	}
	_, err := conn.Write(socksRequest(kind, host, port))
	require.NoError(t, err)
	answer := make([]byte, size)
	_, err = io.ReadFull(conn, answer)
	return answer, err
}

func TestASocksRequestNamesItsTarget(t *testing.T) {
	for _, one := range []struct{ kind, host string }{
		{"4", "192.0.2.7"}, {"4a", "db.example"}, {"5", "192.0.2.7"}, {"5", "2001:db8::7"}, {"5 by name", "db.example"},
	} {
		raw := socksRequest(one.kind, one.host, 8443)
		if strings.HasPrefix(one.kind, "5") {
			raw = append([]byte{5, 1, 0}, raw...)
		}
		in := bufio.NewReader(strings.NewReader(string(raw) + "early"))
		asked, err := readSocks(in, io.Discard)
		require.NoError(t, err, one)
		assert.Equal(t, one.host, asked.host)
		assert.Equal(t, 8443, asked.port)
		rest, err := io.ReadAll(in)
		require.NoError(t, err)
		assert.Equal(t, "early", string(rest), "what comes after the request is for the target")
		for size := range raw {
			_, err := readSocks(bufio.NewReader(bytes.NewReader(raw[:size])), io.Discard)
			assert.Error(t, err, "%v: %d bytes are no request", one, size)
		}
	}
}

func TestARequestThatIsNotServedIsRefused(t *testing.T) {
	for name, raw := range map[string]string{
		"another version":     "\x06\x01\x00",
		"SOCKS4 bind":         "\x04\x02\x00\x50\x01\x02\x03\x04\x00",
		"SOCKS5 bind":         "\x05\x01\x00\x05\x02\x00\x01\x01\x02\x03\x04\x00\x50",
		"SOCKS5 with sign-in": "\x05\x01\x02",
		"SOCKS5 address type": "\x05\x01\x00\x05\x01\x00\x02\x01\x02\x03\x04\x00\x50",
		"a user with no end":  "\x04\x01\x00\x50\x01\x02\x03\x04" + strings.Repeat("a", 2000),
	} {
		_, err := readSocks(bufio.NewReader(strings.NewReader(raw)), io.Discard)
		assert.ErrorIs(t, err, errSocks, name)
	}
}
