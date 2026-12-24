// master.go speaks to a control master of OpenSSH in its proxy mode (PROTOCOL.mux). The master then carries the packets
// of channels between this process and the host.

package wire

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
)

const (
	masterHello   = 0x00000001
	masterVersion = 4
	masterProxy   = 0x1000000f
	masterProxied = 0x8000000f
	// masterPacketMax is the longest packet that a master takes or sends.
	masterPacketMax = 256 << 10
)

// ErrMaster is the error of a global request. A master ends a client that sends one.
var ErrMaster = errors.New("ssh: a control master carries no global request")

// overMaster is a Conn on the connection of a master.
type overMaster struct{ *connection }

func (overMaster) SendRequest(string, bool, []byte) (bool, []byte, error) {
	return false, nil, ErrMaster
}

// NewMasterConn makes a Conn of a socket of a control master. The end of it leaves the master and its connection as
// they are.
func NewMasterConn(c net.Conn) (Conn, <-chan NewChannel, <-chan *Request, error) {
	p := &masterPackets{conn: c, in: bufio.NewReader(c)}
	if err := p.greet(); err != nil {
		c.Close()
		return nil, nil, nil, fmt.Errorf("ssh: the control master: %w", err)
	}
	conn := &connection{conn: c, transport: &handshakeTransport{first: &firstExchange{}}, mux: newMux(p)}
	return overMaster{conn}, conn.incomingChannels, conn.incomingRequests, nil
}

// masterPackets carries packets in the clear, each with its size before it.
type masterPackets struct {
	conn net.Conn
	in   *bufio.Reader
	mu   sync.Mutex
}

// greet says hello and asks for the proxy mode.
func (p *masterPackets) greet() error {
	if err := p.send(words(masterHello, masterVersion)); err != nil {
		return err
	}
	kind, value, err := p.answer()
	switch {
	case err != nil:
		return err
	case kind != masterHello || value != masterVersion:
		return fmt.Errorf("it speaks another protocol: %#x, version %d", kind, value)
	}
	if err := p.send(words(masterProxy, 0)); err != nil {
		return err
	}
	switch kind, _, err := p.answer(); {
	case err != nil:
		return err
	case kind != masterProxied:
		return fmt.Errorf("it carries no channels of others: %#x", kind)
	}
	return nil
}

func words(kind, value uint32) []byte {
	return binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, kind), value)
}

// answer reads a message, and gives its kind and the number after it.
func (p *masterPackets) answer() (kind, value uint32, err error) {
	packet, err := p.receive()
	if err != nil {
		return 0, 0, err
	}
	if len(packet) < 8 {
		return 0, 0, io.ErrUnexpectedEOF
	}
	return binary.BigEndian.Uint32(packet), binary.BigEndian.Uint32(packet[4:]), nil
}

func (p *masterPackets) send(packet []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err := p.conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(packet))), packet...))
	return err
}

func (p *masterPackets) receive() ([]byte, error) {
	var size [4]byte
	if _, err := io.ReadFull(p.in, size[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(size[:])
	if length > masterPacketMax {
		return nil, fmt.Errorf("a packet of %d bytes is too long", length)
	}
	packet := make([]byte, length)
	_, err := io.ReadFull(p.in, packet)
	return packet, err
}

// writePacket sends a packet after the length of its padding, which is zero.
func (p *masterPackets) writePacket(packet []byte) error {
	return p.send(append([]byte{0}, packet...))
}

func (p *masterPackets) readPacket() ([]byte, error) {
	packet, err := p.receive()
	if err != nil {
		return nil, err
	}
	if len(packet) < 2 {
		return nil, errors.New("ssh: an empty packet of the control master")
	}
	return packet[1:], nil
}

func (p *masterPackets) Close() error { return p.conn.Close() }
