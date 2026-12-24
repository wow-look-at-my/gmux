// connection.go holds AlgorithmsConnMetadata.

package wire

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net"

	"golang.org/x/crypto/ssh"
)

// AlgorithmsConnMetadata is a ConnMetadata that knows the algorithms of the last key exchange.
type AlgorithmsConnMetadata interface {
	ConnMetadata
	Algorithms() NegotiatedAlgorithms
}

// HandshakeMetadata is what the handshake settled. A sign-in can use it too, through ClientAuthContext.
type HandshakeMetadata interface {
	AlgorithmsConnMetadata

	// HostKey is the host key of the first key exchange. It is nil for a host that GSSAPI proved with no key.
	HostKey() PublicKey

	// HostKeyProof returns the exchange hash of the first key exchange and the signature that HostKey made of it.
	HostKeyProof() (hash, signature []byte)

	// Extensions are what the host said in msgExtInfo, by name.
	Extensions() map[string][]byte
}

// Conn is a connection that is signed in.
type Conn interface {
	HandshakeMetadata

	// SendRequest sends a global request. With wantReply it waits for the answer and returns it.
	SendRequest(name string, wantReply bool, payload []byte) (bool, []byte, error)

	// OpenChannel opens a channel. The error of a host that refuses is an *OpenChannelError.
	OpenChannel(name string, data []byte) (Channel, <-chan *Request, error)

	// Ping sends a ping that the host answers with the same data. ErrNoPing says that the host cannot.
	Ping(data []byte) error

	// Close closes the network connection.
	Close() error

	// Wait waits for the end of the connection and returns why it ended.
	Wait() error
}

// ErrNoPing is the error of Ping on a host that did not announce ping@openssh.com.
var ErrNoPing = errors.New("ssh: the host takes no ping")

// DiscardRequests refuses every request of a channel.
func DiscardRequests(in <-chan *Request) {
	for req := range in {
		if req.WantReply {
			req.Reply(false, nil)
		}
	}
}

// connection is a Conn over a network connection.
type connection struct {
	conn          net.Conn
	user          string
	sessionID     []byte
	clientVersion []byte
	serverVersion []byte
	extensions    map[string][]byte
	transport     *handshakeTransport

	*mux
}

func (c *connection) Close() error          { return c.conn.Close() }
func (c *connection) User() string          { return c.user }
func (c *connection) RemoteAddr() net.Addr  { return c.conn.RemoteAddr() }
func (c *connection) LocalAddr() net.Addr   { return c.conn.LocalAddr() }
func (c *connection) SessionID() []byte     { return bytes.Clone(c.sessionID) }
func (c *connection) ClientVersion() []byte { return bytes.Clone(c.clientVersion) }
func (c *connection) ServerVersion() []byte { return bytes.Clone(c.serverVersion) }

func (c *connection) Algorithms() NegotiatedAlgorithms { return c.transport.getAlgorithms() }
func (c *connection) HostKey() PublicKey               { return c.transport.first.hostKey }
func (c *connection) Extensions() map[string][]byte    { return maps.Clone(c.extensions) }

func (c *connection) HostKeyProof() (hash, signature []byte) {
	return bytes.Clone(c.transport.first.hash), bytes.Clone(c.transport.first.signature)
}

func (c *connection) Ping(data []byte) error {
	if string(c.extensions[extPing]) != "0" {
		return ErrNoPing
	}
	return c.transport.writePacket(ssh.Marshal(&pingMsg{data}))
}

// NewClientConn signs in over c. The caller has to read both channels, or the connection hangs.
func NewClientConn(c net.Conn, addr string, config *ClientConfig) (Conn, <-chan NewChannel, <-chan *Request, error) {
	fullConf := *config
	if err := fullConf.check(); err != nil {
		c.Close()
		return nil, nil, nil, err
	}

	conn := &connection{conn: c, user: fullConf.User, extensions: map[string][]byte{}}
	if err := conn.clientHandshake(addr, &fullConf); err != nil {
		c.Close()
		if conn.transport != nil {
			// A callback of the caller can still run, so nothing here waits for the end.
			go conn.transport.Close()
		}
		return nil, nil, nil, fmt.Errorf("ssh: handshake failed: %w", err)
	}
	conn.mux = newMux(conn.transport)
	return conn, conn.incomingChannels, conn.incomingRequests, nil
}

// clientHandshake exchanges the first keys and signs in.
func (c *connection) clientHandshake(dialAddress string, config *ClientConfig) error {
	c.clientVersion = []byte(config.ClientVersion)
	if config.ClientVersion == "" {
		c.clientVersion = []byte(packageVersion)
	}
	var err error
	c.serverVersion, err = exchangeVersions(c.conn, c.clientVersion)
	if err != nil {
		return err
	}

	c.transport = newClientTransport(
		newTransport(c.conn, config.Rand),
		c.clientVersion, c.serverVersion, config, dialAddress, c.RemoteAddr())
	if err := c.transport.waitSession(); err != nil {
		return err
	}

	c.sessionID = c.transport.getSessionID()
	if c.transport.gss != nil {
		defer c.transport.gss.endSignIn()
	}
	return c.clientAuthenticate(config)
}
