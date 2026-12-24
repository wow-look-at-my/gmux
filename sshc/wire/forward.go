// forward.go holds Listen.

package wire

import (
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

const (
	forwardedTCP  = "forwarded-tcpip"
	forwardedUnix = "forwarded-streamlocal@openssh.com"
)

type channelForwardMsg struct {
	Addr  string
	Rport uint32
}

type streamLocalChannelForwardMsg struct {
	SocketPath string
}

type forwardedTCPPayload struct {
	Addr       string
	Port       uint32
	OriginAddr string
	OriginPort uint32
}

type forwardedStreamLocalPayload struct {
	SocketPath string
	Reserved0  string
}

// Listen opens a listener on the host. The network is tcp, tcp4, tcp6 or unix. Somebody has to call Accept, or the
// connection can hang. The host looks up a name, and Addr then has a zero IP.
func (c *Client) Listen(n, addr string) (net.Listener, error) {
	switch n {
	case "tcp", "tcp4", "tcp6":
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		port, err := strconv.ParseUint(portStr, 10, 16)
		if err != nil {
			return nil, err
		}
		return c.listenTCPInternal(host, int(port))
	case "unix":
		return c.ListenUnix(addr)
	default:
		return nil, fmt.Errorf("ssh: unsupported protocol: %s", n)
	}
}

// isBrokenOpenSSHVersion reports whether a server names port zero in a forwarded connection when it picked the port.
// Such a server cannot have listeners with a port of its own choice.
func isBrokenOpenSSHVersion(versionStr string) bool {
	_, rest, ok := strings.Cut(versionStr, "OpenSSH_")
	if !ok {
		return false
	}
	digits := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
	version, _ := strconv.Atoi(rest[:digits])
	return version < 6
}

// autoPortListenWorkaround picks the port on this side.
func (c *Client) autoPortListenWorkaround(laddr *net.TCPAddr) (net.Listener, error) {
	const tries = 10
	var err error
	for range tries {
		addr := *laddr
		addr.Port = 1024 + rand.Intn(60000)
		var listener net.Listener
		if listener, err = c.ListenTCP(&addr); err == nil {
			laddr.Port = addr.Port
			return listener, nil
		}
	}
	return nil, fmt.Errorf("ssh: listen on random port failed after %d tries: %v", tries, err)
}

// handleForwards reads the connections that the listeners get.
func (c *Client) handleForwards() {
	go c.forwards.handleChannels(c.HandleChannelOpen(forwardedTCP))
	go c.forwards.handleChannels(c.HandleChannelOpen(forwardedUnix))
}

// ListenTCP opens a listener on an address of the host. Port zero lets the host pick one.
func (c *Client) ListenTCP(laddr *net.TCPAddr) (net.Listener, error) {
	if laddr.Port == 0 && isBrokenOpenSSHVersion(string(c.ServerVersion())) {
		return c.autoPortListenWorkaround(laddr)
	}

	return c.listenTCPInternal(laddr.IP.String(), laddr.Port)
}

// ask sends a global request that the host has to grant.
func (c *Client) ask(name string, msg any) ([]byte, error) {
	ok, resp, err := c.SendRequest(name, true, ssh.Marshal(msg))
	if err == nil && !ok {
		err = fmt.Errorf("ssh: %s request denied by peer", name)
	}
	return resp, err
}

func (c *Client) listenTCPInternal(host string, port int) (net.Listener, error) {
	c.handleForwardsOnce.Do(c.handleForwards)

	resp, err := c.ask("tcpip-forward", &channelForwardMsg{host, uint32(port)})
	if err != nil {
		return nil, err
	}

	// The host picked the port, and says which.
	if port == 0 {
		var p struct {
			Port uint32
		}
		if err := ssh.Unmarshal(resp, &p); err != nil {
			return nil, err
		}
		port = int(p.Port)
	}
	ip := net.IPv4zero
	if parsed, err := netip.ParseAddr(host); err == nil {
		ip = net.IP(parsed.AsSlice())
	}
	return &forwardListener{
		client: c, in: c.forwards.add("tcp", net.JoinHostPort(host, strconv.Itoa(port))),
		laddr:   &net.TCPAddr{IP: ip, Port: port},
		network: "tcp", key: net.JoinHostPort(host, strconv.Itoa(port)),
		cancel: "cancel-tcpip-forward", msg: &channelForwardMsg{host, uint32(port)},
	}, nil
}

// ListenUnix opens a listener on a socket path of the host.
func (c *Client) ListenUnix(socketPath string) (net.Listener, error) {
	c.handleForwardsOnce.Do(c.handleForwards)
	msg := &streamLocalChannelForwardMsg{socketPath}
	if _, err := c.ask("streamlocal-forward@openssh.com", msg); err != nil {
		return nil, err
	}
	return &forwardListener{
		client: c, in: c.forwards.add("unix", socketPath), laddr: unixAddr(socketPath),
		network: "unix", key: socketPath,
		cancel: "cancel-streamlocal-forward@openssh.com", msg: msg,
	}, nil
}

// forwardList has the listeners on the host.
type forwardList struct {
	sync.Mutex
	entries []forwardEntry
}

// forwardEntry is one listener. The key is its address as the request for it had it.
type forwardEntry struct {
	key     string
	network string
	c       chan forward
}

// forward is one connection that a listener got.
type forward struct {
	newCh NewChannel
	raddr net.Addr
}

func (l *forwardList) add(n, key string) chan forward {
	l.Lock()
	defer l.Unlock()
	f := forwardEntry{key: key, network: n, c: make(chan forward, 1)}
	l.entries = append(l.entries, f)
	return f.c
}

func parseTCPAddr(addr string, port uint32) (*net.TCPAddr, error) {
	if port == 0 || port > 65535 {
		return nil, fmt.Errorf("ssh: port number out of range: %d", port)
	}
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return nil, fmt.Errorf("ssh: cannot parse IP address %q", addr)
	}
	return &net.TCPAddr{IP: net.IP(ip.AsSlice()), Port: int(port)}, nil
}

// readForward reads which listener a channel is for, and who connected.
func readForward(ch NewChannel) (network, key string, raddr net.Addr, err error) {
	if ch.ChannelType() == forwardedTCP {
		var payload forwardedTCPPayload
		if err := ssh.Unmarshal(ch.ExtraData(), &payload); err != nil {
			return "", "", nil, fmt.Errorf("could not parse forwarded-tcpip payload: %w", err)
		}
		raddr, err := parseTCPAddr(payload.OriginAddr, payload.OriginPort)
		if err != nil {
			return "", "", nil, err
		}
		return "tcp", net.JoinHostPort(payload.Addr, strconv.FormatUint(uint64(payload.Port), 10)), raddr, nil
	}
	var payload forwardedStreamLocalPayload
	if err := ssh.Unmarshal(ch.ExtraData(), &payload); err != nil {
		return "", "", nil, fmt.Errorf("could not parse forwarded-streamlocal@openssh.com payload: %w", err)
	}
	return "unix", payload.SocketPath, unixAddr("@"), nil
}

func (l *forwardList) handleChannels(in <-chan NewChannel) {
	for ch := range in {
		network, key, raddr, err := readForward(ch)
		if err != nil {
			ch.Reject(ConnectionFailed, err.Error())
			continue
		}
		if !l.forward(network, key, raddr, ch) {
			ch.Reject(Prohibited, "no forward for address")
		}
	}
}

// remove ends the listener of a key.
func (l *forwardList) remove(n, key string) {
	l.Lock()
	defer l.Unlock()
	for i, f := range l.entries {
		if n == f.network && key == f.key {
			l.entries = append(l.entries[:i], l.entries[i+1:]...)
			close(f.c)
			return
		}
	}
}

// closeAll ends every listener.
func (l *forwardList) closeAll() {
	l.Lock()
	defer l.Unlock()
	for _, f := range l.entries {
		close(f.c)
	}
	l.entries = nil
}

func (l *forwardList) forward(n, key string, raddr net.Addr, ch NewChannel) bool {
	l.Lock()
	defer l.Unlock()
	for _, f := range l.entries {
		if n == f.network && key == f.key {
			f.c <- forward{newCh: ch, raddr: raddr}
			return true
		}
	}
	return false
}

// forwardListener is a listener on the host.
type forwardListener struct {
	client       *Client
	in           <-chan forward
	laddr        net.Addr
	network, key string
	// cancel and msg are the request that ends it.
	cancel string
	msg    any
}

func (l *forwardListener) Accept() (net.Conn, error) {
	s, ok := <-l.in
	if !ok {
		return nil, io.EOF
	}
	ch, incoming, err := s.newCh.Accept()
	if err != nil {
		return nil, err
	}
	onlyStream(ch, incoming)
	return &chanConn{Channel: ch, laddr: l.laddr, raddr: s.raddr}, nil
}

func (l *forwardListener) Close() error {
	l.client.forwards.remove(l.network, l.key)
	_, err := l.client.ask(l.cancel, l.msg)
	return err
}

func (l *forwardListener) Addr() net.Addr { return l.laddr }
