// kdc.go holds server.

package gss

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/jcmturner/gokrb5/v8/iana/errorcode"
	"github.com/jcmturner/gokrb5/v8/messages"
)

const (
	// kdcWait limits one question to a realm, with all its servers.
	kdcWait = 15 * time.Second
	// kdcStagger is the time a server has before the next one is asked too, and before a datagram goes out again.
	kdcStagger  = time.Second
	kdcMaxReply = 1 << 20
)

// server is one address of a KDC over one transport.
type server struct {
	network string
	address string
}

// kdcs lists the servers of a realm, from krb5.conf or else from DNS. Those of the preferred transport come first.
func (c *Client) kdcs(ctx context.Context, realm string, tcpFirst bool) ([]server, error) {
	order := []string{"udp", "tcp"}
	if tcpFirst {
		order = []string{"tcp", "udp"}
	}
	var found []server
	if named := c.conf.root.values("realms", realm, "kdc"); len(named) > 0 {
		for _, network := range order {
			for _, one := range named {
				if s, ok := namedKDC(one, network); ok {
					found = append(found, s)
				}
			}
		}
		if len(found) == 0 {
			return nil, fmt.Errorf("krb5.conf gives the realm %s only servers over https, which are not supported", realm)
		}
		return found, nil
	}
	if !c.conf.flag("dns_lookup_kdc", true) {
		return nil, fmt.Errorf("krb5.conf names no kdc for the realm %s", realm)
	}
	var last error
	for _, network := range order {
		_, records, err := c.machine.resolver.LookupSRV(ctx, "kerberos", network, realm+".")
		if err != nil {
			last = err
		}
		for _, r := range records {
			if host := strings.TrimSuffix(r.Target, "."); host != "" {
				found = append(found, server{network, net.JoinHostPort(host, strconv.Itoa(int(r.Port)))})
			}
		}
	}
	if len(found) == 0 {
		return nil, errors.Join(fmt.Errorf("neither krb5.conf nor DNS names a kdc for the realm %s", realm), last)
	}
	return found, nil
}

// namedKDC reads a kdc of krb5.conf. The bool is false for one that the network does not reach.
func namedKDC(name, network string) (server, bool) {
	if strings.HasPrefix(name, "https://") {
		return server{}, false
	}
	if only, rest, ok := strings.Cut(name, "/"); ok {
		if only != network {
			return server{}, false
		}
		name = rest
	}
	host, port, err := net.SplitHostPort(name)
	if err != nil {
		host, port = strings.Trim(name, "[]"), "88"
	}
	return server{network, net.JoinHostPort(host, port)}, true
}

// send asks the servers of a realm one after the other, and the first answer counts. A KRB-ERROR is an answer and an error.
func (c *Client) send(ctx context.Context, realm string, message []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, kdcWait)
	defer cancel()
	list, err := c.kdcs(ctx, realm, len(message) > c.conf.udpLimit())
	if err != nil {
		return nil, err
	}
	type answer struct {
		reply []byte
		err   error
	}
	answers := make(chan answer, len(list))
	started, waiting := 0, 0
	ask := func() {
		if started == len(list) {
			return
		}
		s := list[started]
		started, waiting = started+1, waiting+1
		go func() {
			reply, err := s.exchange(ctx, message)
			answers <- answer{reply, err}
		}()
	}
	next := time.NewTicker(kdcStagger)
	defer next.Stop()
	var failed []error
	for ask(); waiting > 0; {
		select {
		case a := <-answers:
			waiting--
			var refused messages.KRBError
			if a.err == nil || errors.As(a.err, &refused) {
				return a.reply, a.err
			}
			failed = append(failed, a.err)
			ask()
		case <-next.C:
			ask()
		}
	}
	return nil, fmt.Errorf("no kdc of the realm %s answers: %w", realm, errors.Join(failed...))
}

// exchange asks one server. An answer that a datagram cannot hold is asked for again over tcp.
func (s server) exchange(ctx context.Context, message []byte) ([]byte, error) {
	ask := s.stream
	if s.network == "udp" {
		ask = s.datagram
	}
	reply, err := ask(ctx, message)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", s.network, s.address, err)
	}
	var refused messages.KRBError
	if refused.Unmarshal(reply) != nil {
		return reply, nil
	}
	switch {
	case refused.ErrorCode == errorcode.KRB_ERR_RESPONSE_TOO_BIG && s.network == "udp":
		return server{"tcp", s.address}.exchange(ctx, message)
	case refused.ErrorCode == errorcode.KDC_ERR_SVC_UNAVAILABLE:
		return nil, fmt.Errorf("%s %s: the service is not available", s.network, s.address)
	}
	return nil, refused
}

func (s server) dial(ctx context.Context) (net.Conn, func(), error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, s.network, s.address)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	return conn, func() { stop(); conn.Close() }, nil
}

// datagram sends the message again at each interval, because a datagram can get lost.
func (s server) datagram(ctx context.Context, message []byte) ([]byte, error) {
	conn, end, err := s.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer end()
	reply := make([]byte, 1<<16)
	for {
		if _, err := conn.Write(message); err != nil {
			return nil, err
		}
		conn.SetReadDeadline(time.Now().Add(kdcStagger))
		size, err := conn.Read(reply)
		if err == nil {
			return reply[:size], nil
		}
		var timeout net.Error
		if ctx.Err() != nil || !errors.As(err, &timeout) || !timeout.Timeout() {
			return nil, err
		}
	}
}

// stream sends the message with its length before it, and reads the answer in the same form.
func (s server) stream(ctx context.Context, message []byte) ([]byte, error) {
	conn, end, err := s.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer end()
	framed := append(binary.BigEndian.AppendUint32(nil, uint32(len(message))), message...)
	if _, err := conn.Write(framed); err != nil {
		return nil, err
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(head)
	if size > kdcMaxReply {
		return nil, fmt.Errorf("the answer has %d bytes", size)
	}
	reply := make([]byte, size)
	_, err = io.ReadFull(conn, reply)
	return reply, err
}
