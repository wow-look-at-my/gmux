// client.go holds Client.

package wire

import (
	"fmt"
	"net"
	"sync"
	"sync/atomic"
)

// Client is a Conn with dialing and listening on the host.
type Client struct {
	Conn

	handleForwardsOnce sync.Once

	// forwards are the listeners on the host.
	forwards        forwardList
	mu              sync.Mutex
	channelHandlers map[string]chan NewChannel

	// timeouts is nil for channels that can be idle forever.
	timeouts ChannelTimeouts
	lastUse  *atomic.Int64
}

// HandleChannelOpen returns the channels of a type that the host opens. It returns nil for a type that has a
// reader already. The end of the connection closes it.
func (c *Client) HandleChannelOpen(channelType string) <-chan NewChannel {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.channelHandlers == nil {
		// The connection is over.
		c := make(chan NewChannel)
		close(c)
		return c
	}

	ch := c.channelHandlers[channelType]
	if ch != nil {
		return nil
	}

	ch = make(chan NewChannel, chanSize)
	c.channelHandlers[channelType] = ch
	return ch
}

// NewClient makes a Client of what NewClientConn returned.
func NewClient(c Conn, chans <-chan NewChannel, reqs <-chan *Request) *Client {
	conn := &Client{
		Conn:            c,
		channelHandlers: make(map[string]chan NewChannel, 1),
	}

	// A refusal answers a keepalive, as in OpenSSH.
	go DiscardRequests(reqs)
	go conn.handleChannelOpens(chans)
	go func() {
		conn.Wait()
		conn.forwards.closeAll()
	}()
	return conn
}

// handleChannelOpens gives each channel the host opens to its reader.
func (c *Client) handleChannelOpens(in <-chan NewChannel) {
	for ch := range in {
		c.mu.Lock()
		handler := c.channelHandlers[ch.ChannelType()]
		timed := c.timeouts != nil
		c.mu.Unlock()

		if handler != nil {
			if timed {
				ch = timedNew{ch, c}
			}
			handler <- ch
		} else {
			ch.Reject(UnknownChannelType, fmt.Sprintf("unknown channel type: %v", ch.ChannelType()))
		}
	}

	c.mu.Lock()
	for _, ch := range c.channelHandlers {
		close(ch)
	}
	c.channelHandlers = nil
	c.mu.Unlock()
}

// Dial connects to an address and signs in.
func Dial(network, addr string, config *ClientConfig) (*Client, error) {
	conn, err := net.DialTimeout(network, addr, config.Timeout)
	if err != nil {
		return nil, err
	}
	c, chans, reqs, err := NewClientConn(conn, addr, config)
	if err != nil {
		return nil, err
	}
	return NewClient(c, chans, reqs), nil
}
