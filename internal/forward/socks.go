// socks.go reads the target of a connection from the SOCKS request it starts with.

package forward

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"
)

// socksText bounds the user and the host of a SOCKS4 request, as ssh bounds them.
const socksText = 1024

var errSocks = errors.New("not a SOCKS request that is served here")

// request is a SOCKS request that was read. granted is the answer that says the connection stands.
type request struct {
	host    string
	port    int
	granted []byte
}

// readSocks reads a request of SOCKS4, SOCKS4a or SOCKS5. ssh gives no answer to a request it refuses.
func readSocks(in *bufio.Reader, out io.Writer) (request, error) {
	version, err := in.ReadByte()
	if err != nil {
		return request{}, err
	}
	switch version {
	case 4:
		return readSocks4(in)
	case 5:
		return readSocks5(in, out)
	}
	return request{}, fmt.Errorf("%w: version %d", errSocks, version)
}

func readSocks4(in *bufio.Reader) (request, error) {
	var head struct {
		Command uint8
		Port    uint16
		Address [4]byte
	}
	if err := binary.Read(in, binary.BigEndian, &head); err != nil {
		return request{}, err
	}
	if head.Command != 1 {
		return request{}, fmt.Errorf("%w: command %d", errSocks, head.Command)
	}
	if _, err := readText(in); err != nil {
		return request{}, err
	}
	asked := request{host: netip.AddrFrom4(head.Address).String(), port: int(head.Port), granted: []byte{0, 90, 0, 0, 0, 0, 0, 0}}
	// SOCKS4a has an address that cannot be, and the host after the user.
	if a := head.Address; a[0] == 0 && a[1] == 0 && a[2] == 0 && a[3] != 0 {
		var err error
		asked.host, err = readText(in)
		return asked, err
	}
	return asked, nil
}

// readText reads a text that a zero byte ends.
func readText(in *bufio.Reader) (string, error) {
	var text strings.Builder
	for text.Len() <= socksText {
		b, err := in.ReadByte()
		if err != nil {
			return "", err
		}
		if b == 0 {
			return text.String(), nil
		}
		text.WriteByte(b)
	}
	return "", fmt.Errorf("%w: a text has no end", errSocks)
}

func readSocks5(in *bufio.Reader, out io.Writer) (request, error) {
	methods, err := readCounted(in)
	if err != nil {
		return request{}, err
	}
	if !strings.Contains(methods, "\x00") {
		return request{}, fmt.Errorf("%w: it signs in", errSocks)
	}
	if _, err := out.Write([]byte{5, 0}); err != nil {
		return request{}, err
	}
	var head [4]byte
	if _, err := io.ReadFull(in, head[:]); err != nil {
		return request{}, err
	}
	if head[0] != 5 || head[1] != 1 || head[2] != 0 {
		return request{}, fmt.Errorf("%w: command %d", errSocks, head[1])
	}
	asked := request{granted: []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}}
	switch head[3] {
	case 1, 4:
		address := make([]byte, 4*int(head[3]))
		if _, err := io.ReadFull(in, address); err != nil {
			return request{}, err
		}
		parsed, _ := netip.AddrFromSlice(address)
		asked.host = parsed.String()
	case 3:
		if asked.host, err = readCounted(in); err != nil {
			return request{}, err
		}
	default:
		return request{}, fmt.Errorf("%w: address type %d", errSocks, head[3])
	}
	var port uint16
	err = binary.Read(in, binary.BigEndian, &port)
	asked.port = int(port)
	return asked, err
}

// readCounted reads a text with its length in the byte before it.
func readCounted(in *bufio.Reader) (string, error) {
	size, err := in.ReadByte()
	if err != nil {
		return "", err
	}
	text := make([]byte, size)
	_, err = io.ReadFull(in, text)
	return string(text), err
}
