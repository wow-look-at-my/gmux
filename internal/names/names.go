// names.go finds the addresses of a host. macOS keeps the names of a VPN and of the local network in a service of
// its own, mDNSResponder, and not in resolv.conf. So its socket is asked where there is one. dnssd_ipc.h of Apple's
// mDNSResponder has the protocol.

package names

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"
)

// responder is the socket of the service. The variable is the Apple's own
// client reads.
func responder() string {
	if path := os.Getenv("DNSSD_UDS_PATH"); path != "" {
		return path
	}
	return "/var/run/mDNSResponder"
}

const (
	responderVersion = 1
	responderHeader  = 28
	addressRequest   = 15
	// Without intermediates the service says nothing of a name that does not exist.
	wantIntermediates = 0x1000
	flagAdd           = 0x2
	noSuchRecord      = -65554
	noSuchName        = -65538
	noAuth            = -65555
	// takeWait is how long the service has to take a question, which it does at once. answerWait bounds the answer.
	takeWait   = 2 * time.Second
	answerWait = 30 * time.Second
	// secondFamily is how long the other kind of address may come after the first one.
	secondFamily = 50 * time.Millisecond
	// nextAddress is how long one address of a host has before the next is tried beside it.
	nextAddress = 250 * time.Millisecond
	// responderMax bounds one answer.
	responderMax = 64 << 10
)

// errNoResponder is for a machine with no such service, or with one that does not answer as it should.
var errNoResponder = errors.New("no mDNSResponder")

// Dial connects to a host by its name.
func Dial(ctx context.Context, dialer *net.Dialer, network, host, port string) (net.Conn, error) {
	if address, ok := literal(host); ok {
		return dialer.DialContext(ctx, network, net.JoinHostPort(address.String(), port))
	}
	found, err := asked(ctx, network, host)
	if errors.Is(err, errNoResponder) {
		conn, failure := dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
		var unknown *net.DNSError
		if !errors.As(failure, &unknown) {
			return conn, failure
		}
		if found, err = system(ctx, network, host); err != nil {
			return nil, failure
		}
	}
	if err != nil {
		return nil, err
	}
	return dialFirst(ctx, found.Addresses, func(ctx context.Context, address netip.Addr) (net.Conn, error) {
		return dialer.DialContext(ctx, network, net.JoinHostPort(address.String(), port))
	})
}

// dialFirst tries the addresses, each a moment after the one before, and keeps the first connection.
func dialFirst(ctx context.Context, addresses []netip.Addr, dial func(context.Context, netip.Addr) (net.Conn, error)) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		conn net.Conn
		err  error
	}
	results := make(chan result)
	next := time.NewTimer(0)
	defer next.Stop()
	var failures []error
	running := 0
	for i := 0; i < len(addresses) || running > 0; {
		select {
		case <-next.C:
			if i == len(addresses) {
				continue
			}
			address := addresses[i]
			i, running = i+1, running+1
			go func() {
				conn, err := dial(ctx, address)
				select {
				case results <- result{conn, err}:
				case <-ctx.Done():
					if conn != nil {
						conn.Close()
					}
				}
			}()
			next.Reset(nextAddress)
		case r := <-results:
			running--
			if r.err == nil {
				return r.conn, nil
			}
			failures = append(failures, r.err)
			next.Reset(0)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, errors.Join(failures...)
}

// asked asks the service of macOS for the addresses of a host.
func asked(ctx context.Context, network, host string) (Host, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", responder())
	if err != nil {
		return Host{}, errNoResponder
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	// No family asks for each kind of address this machine can use.
	var family uint32
	waiting := 2
	switch network {
	case "tcp4":
		family, waiting = 1, 1
	case "tcp6":
		family, waiting = 2, 1
	}
	body := binary.BigEndian.AppendUint32(nil, wantIntermediates)
	body = binary.BigEndian.AppendUint32(body, 0)
	body = binary.BigEndian.AppendUint32(body, family)
	body = append(append(body, host...), 0)
	request := make([]byte, responderHeader, responderHeader+len(body))
	binary.BigEndian.PutUint32(request, responderVersion)
	binary.BigEndian.PutUint32(request[4:], uint32(len(body)))
	binary.BigEndian.PutUint32(request[12:], addressRequest)
	_ = conn.SetDeadline(time.Now().Add(takeWait))
	if _, err := conn.Write(append(request, body...)); err != nil {
		return Host{}, errNoResponder
	}
	var code int32
	if err := binary.Read(conn, binary.BigEndian, &code); err != nil || code != 0 && code != noAuth {
		return Host{}, errNoResponder
	}
	_ = conn.SetDeadline(time.Now().Add(answerWait))

	var found Host
	for waiting > 0 {
		answer, err := readAnswer(conn)
		if err != nil {
			if len(found.Addresses) > 0 {
				break
			}
			if ctx.Err() != nil {
				return Host{}, ctx.Err()
			}
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return Host{}, fmt.Errorf("could not resolve hostname %s: no answer in %s", host, answerWait)
			}
			return Host{}, errNoResponder
		}
		switch {
		case answer.code == noSuchRecord || answer.code == noSuchName:
			waiting--
		case answer.code != 0:
			return Host{}, fmt.Errorf("macOS does not resolve %s: error %d", host, answer.code)
		case answer.address.IsValid() && answer.flags&flagAdd != 0:
			if len(found.Addresses) == 0 {
				_ = conn.SetReadDeadline(time.Now().Add(secondFamily))
			}
			found.Addresses = append(found.Addresses, answer.address)
			found.Canonical = answer.name
		}
	}
	if len(found.Addresses) == 0 {
		return Host{}, fmt.Errorf("could not resolve hostname %s: no such name", host)
	}
	return found, nil
}

// answer is one address of a host, or the error in place of one kind of address.
type answer struct {
	flags   uint32
	code    int32
	address netip.Addr
	// name is the name the address belongs to, at the end of the aliases.
	name string
}

func readAnswer(conn io.Reader) (answer, error) {
	var a answer
	header := make([]byte, responderHeader)
	if _, err := io.ReadFull(conn, header); err != nil {
		return a, err
	}
	size := binary.BigEndian.Uint32(header[4:])
	if binary.BigEndian.Uint32(header) != responderVersion || size < 12 || size > responderMax {
		return a, errNoResponder
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(conn, body); err != nil {
		return a, err
	}
	a.flags, a.code = binary.BigEndian.Uint32(body), int32(binary.BigEndian.Uint32(body[8:]))
	if a.code != 0 {
		return a, nil
	}
	zone := binary.BigEndian.Uint32(body[4:])
	end := bytes.IndexByte(body[12:], 0)
	if end < 0 {
		return a, errNoResponder
	}
	a.name = strings.TrimSuffix(string(body[12:12+end]), ".")
	record := body[12+end+1:]
	if len(record) < 6 {
		return a, errNoResponder
	}
	kind, length := binary.BigEndian.Uint16(record), int(binary.BigEndian.Uint16(record[4:]))
	if len(record) < 6+length {
		return a, errNoResponder
	}
	if kind == 1 && length == 4 || kind == 28 && length == 16 {
		a.address, _ = netip.AddrFromSlice(record[6 : 6+length])
		if a.address.IsLinkLocalUnicast() && a.address.Is6() {
			a.address = a.address.WithZone(fmt.Sprint(zone))
		}
	}
	return a, nil
}
