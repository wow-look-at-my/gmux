// sshfp.go asks the DNS for the fingerprints of a host's keys (RFC 4255).

package names

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"time"
)

// Fingerprint is one SSHFP record.
type Fingerprint struct {
	Algorithm, Hash uint8
	Digest          []byte
}

const (
	typeOPT   = 41
	typeSSHFP = 44
	classIN   = 1
	// dnssecOK asks the server to say whether it checked the answer.
	dnssecOK = 0x8000
	// udpSize is the longest answer over udp.
	udpSize = 4096
	// dnsTry bounds one question to one server.
	dnsTry = 5 * time.Second
)

// resolvConf is the file that names the DNS servers. A test puts another in its place.
var resolvConf = "/etc/resolv.conf"

// Fingerprints gives the SSHFP records of a host. secure is set when the server checked them with DNSSEC, and
// resolv.conf says to trust it as the resolver of OpenSSH does.
func Fingerprints(ctx context.Context, host string) (records []Fingerprint, secure bool, err error) {
	query, err := question(host)
	if err != nil {
		return nil, false, err
	}
	err = errors.New("resolv.conf names no server")
	list, trusted := servers()
	for _, server := range list {
		var answer []byte
		if answer, err = exchange(ctx, server, query); err != nil {
			continue
		}
		switch code := answer[3] & 0xf; code {
		case 2, 4, 5:
			// This server failed or refuses to look, and that says nothing about the name.
			err = fmt.Errorf("the DNS server answered with error %d", code)
			continue
		}
		records, secure, err := answered(answer)
		return records, secure && trusted, err
	}
	return nil, false, err
}

// servers are the DNS servers of resolv.conf. trusted is set where the file says that they check what they answer.
func servers() (out []string, trusted bool) {
	f, err := os.Open(resolvConf)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	for scan := bufio.NewScanner(f); scan.Scan(); {
		words := strings.Fields(scan.Text())
		if len(words) > 0 && words[0] == "options" {
			trusted = trusted || slices.Contains(words[1:], "trust-ad")
		}
		if len(words) < 2 || words[0] != "nameserver" {
			continue
		}
		server := words[1]
		if _, _, err := net.SplitHostPort(server); err != nil {
			server = net.JoinHostPort(server, "53")
		}
		out = append(out, server)
	}
	return out, trusted
}

func question(host string) ([]byte, error) {
	query := make([]byte, 12, 64)
	if _, err := rand.Read(query[:2]); err != nil {
		return nil, err
	}
	// The question wants recursion, and holds itself and the record that carries dnssecOK.
	query[2], query[5], query[11] = 1, 1, 1
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if label == "" || len(label) > 63 {
			return nil, fmt.Errorf("%q is no name of the DNS", host)
		}
		query = append(append(query, byte(len(label))), label...)
	}
	query = append(query, 0, 0, typeSSHFP, 0, classIN)
	query = append(query, 0, 0, typeOPT)
	query = binary.BigEndian.AppendUint16(query, udpSize)
	query = binary.BigEndian.AppendUint32(query, dnssecOK)
	return append(query, 0, 0), nil
}

func exchange(ctx context.Context, server string, query []byte) ([]byte, error) {
	for _, network := range []string{"udp", "tcp"} {
		dialer := net.Dialer{Timeout: dnsTry}
		conn, err := dialer.DialContext(ctx, network, server)
		if err != nil {
			return nil, err
		}
		_ = conn.SetDeadline(time.Now().Add(dnsTry))
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		answer, err := ask(conn, network, query)
		stop()
		conn.Close()
		if err != nil {
			return nil, err
		}
		// An answer that was cut comes whole over tcp.
		if network == "tcp" || answer[2]&2 == 0 {
			return answer, nil
		}
	}
	return nil, io.ErrUnexpectedEOF
}

func ask(conn net.Conn, network string, query []byte) ([]byte, error) {
	packet := query
	if network == "tcp" {
		packet = append(binary.BigEndian.AppendUint16(nil, uint16(len(query))), query...)
	}
	if _, err := conn.Write(packet); err != nil {
		return nil, err
	}
	for {
		var answer []byte
		if network == "tcp" {
			var size [2]byte
			if _, err := io.ReadFull(conn, size[:]); err != nil {
				return nil, err
			}
			answer = make([]byte, binary.BigEndian.Uint16(size[:]))
			if _, err := io.ReadFull(conn, answer); err != nil {
				return nil, err
			}
		} else {
			answer = make([]byte, udpSize)
			n, err := conn.Read(answer)
			if err != nil {
				return nil, err
			}
			answer = answer[:n]
		}
		if len(answer) >= 12 && answer[0] == query[0] && answer[1] == query[1] && answer[2]&0x80 != 0 {
			return answer, nil
		}
		if network == "tcp" {
			return nil, errors.New("the DNS server answered another question")
		}
	}
}

// answered reads the records out of an answer. The third byte of flags has the mark of an answer that was checked.
func answered(answer []byte) ([]Fingerprint, bool, error) {
	if code := answer[3] & 0xf; code != 0 {
		return nil, false, fmt.Errorf("the DNS server answered with error %d", code)
	}
	rest := answer[12:]
	bad := errors.New("the answer of the DNS server is cut")
	skip := func() bool {
		for len(rest) > 0 {
			size := int(rest[0])
			switch {
			case size == 0:
				rest = rest[1:]
				return true
			case size >= 0xc0:
				if len(rest) < 2 {
					return false
				}
				rest = rest[2:]
				return true
			case len(rest) < 1+size:
				return false
			}
			rest = rest[1+size:]
		}
		return false
	}
	for range binary.BigEndian.Uint16(answer[4:]) {
		if !skip() || len(rest) < 4 {
			return nil, false, bad
		}
		rest = rest[4:]
	}
	var out []Fingerprint
	for range binary.BigEndian.Uint16(answer[6:]) {
		if !skip() || len(rest) < 10 {
			return nil, false, bad
		}
		kind, size := binary.BigEndian.Uint16(rest), int(binary.BigEndian.Uint16(rest[8:]))
		if len(rest) < 10+size {
			return nil, false, bad
		}
		data := rest[10 : 10+size]
		rest = rest[10+size:]
		if kind == typeSSHFP && size > 2 {
			out = append(out, Fingerprint{Algorithm: data[0], Hash: data[1], Digest: data[2:]})
		}
	}
	return out, answer[3]&0x20 != 0, nil
}
