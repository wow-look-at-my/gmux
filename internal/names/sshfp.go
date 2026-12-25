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

	"golang.org/x/net/dns/dnsmessage"
)

// Fingerprint is one SSHFP record.
type Fingerprint struct {
	Algorithm, Hash uint8
	Digest          []byte
}

const (
	typeSSHFP = dnsmessage.Type(44)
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
	name, err := dnsmessage.NewName(strings.TrimSuffix(host, ".") + ".")
	if err != nil {
		return nil, fmt.Errorf("%q is no name of the DNS: %w", host, err)
	}
	var id [2]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	var extra dnsmessage.ResourceHeader
	if err := extra.SetEDNS0(udpSize, dnsmessage.RCodeSuccess, true); err != nil {
		return nil, err
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true})
	if err := errors.Join(
		b.StartQuestions(), b.Question(dnsmessage.Question{Name: name, Type: typeSSHFP, Class: dnsmessage.ClassINET}),
		b.StartAdditionals(), b.OPTResource(extra, dnsmessage.OPTResource{}),
	); err != nil {
		return nil, fmt.Errorf("%q is no name of the DNS: %w", host, err)
	}
	return b.Finish()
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

// answered reads the records out of an answer. secure is set in one that the server checked.
func answered(answer []byte) (out []Fingerprint, secure bool, err error) {
	var p dnsmessage.Parser
	head, err := p.Start(answer)
	if err == nil && head.RCode != dnsmessage.RCodeSuccess {
		return nil, false, fmt.Errorf("the DNS server answered with error %d", head.RCode)
	}
	if err == nil {
		err = p.SkipAllQuestions()
	}
	for err == nil {
		var record dnsmessage.ResourceHeader
		if record, err = p.AnswerHeader(); err != nil {
			break
		}
		if record.Type != typeSSHFP {
			err = p.SkipAnswer()
			continue
		}
		var body dnsmessage.UnknownResource
		if body, err = p.UnknownResource(); err == nil && len(body.Data) > 2 {
			out = append(out, Fingerprint{Algorithm: body.Data[0], Hash: body.Data[1], Digest: body.Data[2:]})
		}
	}
	if !errors.Is(err, dnsmessage.ErrSectionDone) {
		return nil, false, fmt.Errorf("the answer of the DNS server cannot be read: %w", err)
	}
	return out, head.AuthenticData, nil
}
