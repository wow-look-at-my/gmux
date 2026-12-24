// tunnel.go carries the packets of a tun device, or the frames of a tap device, over a channel.

package forward

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/wow-look-at-my/go-tmux/sshc/wire"

	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// The modes of a tunnel, and the unit that leaves the choice to the system, as the protocol has them.
const (
	modePoint    = 1
	modeEthernet = 2
	anyUnit      = 0x7fffffff
)

// The address families of the protocol. They are OpenBSD's on every system.
const (
	tunnelInet  = 2
	tunnelInet6 = 24
)

const (
	// maxPacket is the most a device gives in one read.
	maxPacket = 64 << 10
	// maxMessage is the most ssh takes in one message of a tunnel, with those bytes it counts for its length.
	maxMessage = 32<<10 - 4
	// inetHeader and inet6Header are the sizes of the headers of a packet, without options.
	inetHeader  = 20
	inet6Header = 40
	// frameHeader has both addresses and the type of a frame. A network card fills a frame up to minFrame.
	frameHeader = 14
	minFrame    = 60
)

// Tunnel is a device of this machine joined to one of the host.
type Tunnel struct {
	logf     func(format string, args ...any)
	ethernet bool
	device   device
	channel  wire.Channel
	requests <-chan *wire.Request
	work     sync.WaitGroup
	closing  sync.Once
}

// OpenTunnel opens the device the config asks for and joins it to one of the host. The tunnel is nil when the config
// asks for none. name is the interface here.
func OpenTunnel(client *wire.Client, conf *sshconf.Config, o Options) (t *Tunnel, name string, err error) {
	mode, here, there, err := tunnelOf(conf)
	if mode == 0 || err != nil {
		return nil, "", err
	}
	dev, name, err := openDevice(mode, here)
	if err != nil {
		return nil, "", err
	}
	channel, requests, err := client.OpenChannel("tun@openssh.com", wire.Marshal(struct{ Mode, Unit uint32 }{mode, there}))
	if err != nil {
		dev.Close()
		return nil, "", fmt.Errorf("tunnel forwarding failed: %w", err)
	}
	t = &Tunnel{logf: o.logf, ethernet: mode == modeEthernet, device: dev, channel: channel, requests: requests}
	t.work.Go(t.send)
	t.work.Go(t.receive)
	t.work.Go(func() { refuse(requests) })
	return t, name, nil
}

// tunnelOf reads what tunnel a config asks for.
func tunnelOf(conf *sshconf.Config) (mode, here, there uint32, err error) {
	if conf.Yes("clearallforwardings") {
		return 0, 0, 0, nil
	}
	switch strings.ToLower(conf.Value("tunnel")) {
	case "yes", "true", "point-to-point":
		mode = modePoint
	case "ethernet":
		mode = modeEthernet
	default:
		return 0, 0, 0, nil
	}
	own, other, two := strings.Cut(conf.Value("tunneldevice"), ":")
	if own == "" {
		own = "any"
	}
	if !two {
		other = "any"
	}
	if here, err = unitName(own); err == nil {
		there, err = unitName(other)
	}
	return mode, here, there, err
}

// Close ends the tunnel and takes its device away.
func (t *Tunnel) Close() {
	t.stop()
	settle(t.work.Wait)
}

func (t *Tunnel) stop() {
	t.closing.Do(func() {
		t.channel.Close()
		t.device.Close()
	})
}

// send carries what the device gives to the host.
func (t *Tunnel) send() {
	defer t.stop()
	// Those bytes before a packet are for its address family.
	buf := make([]byte, 4+maxPacket)
	for {
		n, err := t.device.Read(buf[4:])
		if err != nil {
			t.over(err)
			return
		}
		message := buf[4 : 4+n]
		if !t.ethernet {
			if n <= inetHeader {
				continue
			}
			family := uint32(tunnelInet)
			if version(message) == 6 {
				family = tunnelInet6
			}
			message = buf[:4+n]
			binary.BigEndian.PutUint32(message, family)
		}
		if len(message) == 0 || len(message) > maxMessage {
			continue
		}
		if _, err := t.channel.Write(message); err != nil {
			return
		}
	}
}

// receive carries what the host sends to the device.
func (t *Tunnel) receive() {
	defer t.stop()
	in := messages{in: t.channel, ethernet: t.ethernet, buf: make([]byte, 4*maxPacket)}
	for {
		message, err := in.next()
		if err != nil {
			return
		}
		// An interface that is down takes no packet. That packet is lost, and the tunnel stays.
		if _, err := t.device.Write(message); errors.Is(err, os.ErrClosed) {
			return
		}
	}
}

func (t *Tunnel) over(err error) {
	if !errors.Is(err, os.ErrClosed) && !errors.Is(err, io.EOF) {
		t.logf("the tunnel device ended: %v", err)
	}
}

// messages reads the packets or frames of a tunnel.
type messages struct {
	// One read of in can join several messages, so their own headers say where each ends.
	in         io.Reader
	ethernet   bool
	buf        []byte
	start, end int
	// full is true when the last read left no room.
	full bool
}

// next is the next packet or frame, with no address family before it. It stands until the next call.
func (m *messages) next() ([]byte, error) {
	for {
		have := m.buf[m.start:m.end]
		size, head := frameSize(have), 0
		if !m.ethernet {
			size, head = packetSize(have), 4
		}
		if size > len(have) && !m.full {
			// Nothing more of it comes. The system judges a frame that is cut, and a packet has no use.
			size = 0
			if m.ethernet {
				size = len(have)
			}
		}
		if size > 0 && size <= len(have) {
			m.start += size
			return have[head:size], nil
		}
		if size == 0 {
			m.end = m.start
		}
		m.end = copy(m.buf, m.buf[m.start:m.end])
		m.start = 0
		n, err := m.in.Read(m.buf[m.end:])
		m.end += n
		m.full = m.end == len(m.buf)
		if n == 0 && err != nil {
			return nil, err
		}
	}
}

// packetSize is the size of the packet at the start of b, with its address family.
func packetSize(b []byte) int {
	if len(b) < 4+inetHeader {
		return cut(b)
	}
	switch version(b[4:]) {
	case 4:
		if size := int(binary.BigEndian.Uint16(b[4+2:])); size >= inetHeader {
			return 4 + size
		}
	case 6:
		return 4 + inet6Header + int(binary.BigEndian.Uint16(b[4+4:]))
	}
	return 0
}

// cut is the size of a message whose header is not whole.
func cut(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	return len(b) + 1
}

// frameSize is the size of the ethernet frame at the start of b. A frame whose type does not say its size takes all
// of b.
func frameSize(b []byte) int {
	if len(b) < frameHeader+2 {
		return cut(b)
	}
	at := frameHeader
	kind := binary.BigEndian.Uint16(b[at-2:])
	// A frame of a virtual network has a tag before its type.
	for (kind == 0x8100 || kind == 0x88a8) && len(b) >= at+4 {
		at += 4
		kind = binary.BigEndian.Uint16(b[at-2:])
	}
	size := len(b)
	switch {
	case kind == 0x0800 && len(b) >= at+inetHeader:
		size = at + int(binary.BigEndian.Uint16(b[at+2:]))
	case kind == 0x86dd && len(b) >= at+inet6Header:
		size = at + inet6Header + int(binary.BigEndian.Uint16(b[at+4:]))
	case kind == 0x0806:
		size = at + 28
	case kind <= 1500:
		size = at + int(kind)
	}
	if size <= at {
		return len(b)
	}
	// The zeros that fill a short frame up belong to it.
	if size < minFrame && len(b) >= minFrame && strings.Trim(string(b[size:minFrame]), "\x00") == "" {
		size = minFrame
	}
	return size
}
