// tcpip.go holds DialContext.

package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"
)

type channelOpenDirectMsg struct {
	Raddr string
	Rport uint32
	Laddr string
	Lport uint32
}

type streamLocalChannelOpenDirectMsg struct {
	SocketPath string
	Reserved0  string
	Reserved1  uint32
}

// DialContext is Dial with a limit. The end of ctx ends a try, and no connection that is up.
func (c *Client) DialContext(ctx context.Context, n, addr string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type connErr struct {
		conn net.Conn
		err  error
	}
	ch := make(chan connErr)
	go func() {
		conn, err := c.Dial(n, addr)
		select {
		case ch <- connErr{conn, err}:
		case <-ctx.Done():
			if conn != nil {
				conn.Close()
			}
		}
	}()
	select {
	case res := <-ch:
		return res.conn, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Dial connects from the host to addr. The network is tcp, tcp4, tcp6 or unix.
func (c *Client) Dial(n, addr string) (net.Conn, error) {
	switch n {
	case "tcp", "tcp4", "tcp6":
		host, portString, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		port, err := strconv.ParseUint(portString, 10, 16)
		if err != nil {
			return nil, err
		}
		ch, err := c.dial(net.IPv4zero.String(), 0, host, int(port))
		if err != nil {
			return nil, err
		}
		zeroAddr := &net.TCPAddr{IP: net.IPv4zero}
		return &chanConn{Channel: ch, laddr: zeroAddr, raddr: zeroAddr}, nil
	case "unix":
		ch, err := c.dialStreamLocal(addr)
		if err != nil {
			return nil, err
		}
		return &chanConn{Channel: ch, laddr: unixAddr("@"), raddr: unixAddr(addr)}, nil
	default:
		return nil, fmt.Errorf("ssh: unsupported protocol: %s", n)
	}
}

// DialTCP connects from the host to raddr. The host hears that laddr is where the connection comes from.
func (c *Client) DialTCP(_ string, laddr, raddr *net.TCPAddr) (net.Conn, error) {
	if laddr == nil {
		laddr = &net.TCPAddr{IP: net.IPv4zero}
	}
	ch, err := c.dial(laddr.IP.String(), laddr.Port, raddr.IP.String(), raddr.Port)
	if err != nil {
		return nil, err
	}
	return &chanConn{Channel: ch, laddr: laddr, raddr: raddr}, nil
}

func (c *Client) dial(laddr string, lport int, raddr string, rport int) (Channel, error) {
	return c.openStream("direct-tcpip", &channelOpenDirectMsg{
		Raddr: raddr,
		Rport: uint32(rport),
		Laddr: laddr,
		Lport: uint32(lport),
	})
}

func (c *Client) dialStreamLocal(socketPath string) (Channel, error) {
	return c.openStream("direct-streamlocal@openssh.com", &streamLocalChannelOpenDirectMsg{SocketPath: socketPath})
}

// openStream opens a channel that carries one stream only.
func (c *Client) openStream(kind string, msg any) (Channel, error) {
	ch, in, err := c.OpenChannel(kind, ssh.Marshal(msg))
	if err != nil {
		return nil, err
	}
	onlyStream(ch, in)
	return ch, nil
}

// onlyStream refuses the requests of a channel and drops its stderr.
func onlyStream(ch Channel, in <-chan *Request) {
	go DiscardRequests(in)
	go io.Copy(io.Discard, ch.Stderr())
}

func unixAddr(name string) *net.UnixAddr { return &net.UnixAddr{Name: name, Net: "unix"} }

// chanConn is a channel as a net.Conn.
type chanConn struct {
	Channel
	laddr, raddr net.Addr
}

func (t *chanConn) LocalAddr() net.Addr  { return t.laddr }
func (t *chanConn) RemoteAddr() net.Addr { return t.raddr }

var errNoDeadline = errors.New("ssh: tcpChan: deadline not supported")

// SetDeadline fails, as a channel has no deadlines.
func (t *chanConn) SetDeadline(time.Time) error { return errNoDeadline }

// SetReadDeadline fails, as a channel has no deadlines.
func (t *chanConn) SetReadDeadline(time.Time) error { return errNoDeadline }

// SetWriteDeadline fails, as a channel has no deadlines.
func (t *chanConn) SetWriteDeadline(time.Time) error { return errNoDeadline }
