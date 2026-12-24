// channel.go holds NewChannel.

package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"
)

const (
	minPacketLength = 9
	// channelMaxPacket is the most data in one packet, as in OpenSSH.
	channelMaxPacket  = 1 << 15
	channelWindowSize = 64 * channelMaxPacket
)

// NewChannel is a channel that the host asks for. Either Accept or Reject has to answer it.
type NewChannel interface {
	// Accept opens the channel. The caller has to read the requests, or the channel hangs.
	Accept() (Channel, <-chan *Request, error)

	// Reject refuses the channel. Nothing else can be done with it then.
	Reject(reason RejectionReason, message string) error

	// ChannelType is the type that the host gave.
	ChannelType() string

	// ExtraData is what the host sent with the type.
	ExtraData() []byte
}

// Request is a request of the host, on a channel or global.
type Request struct {
	Type      string
	WantReply bool
	Payload   []byte

	ch  *channel
	mux *mux
}

// Reply answers a request that wants it, and does nothing for any other. Only a global answer has a payload.
func (r *Request) Reply(ok bool, payload []byte) error {
	if !r.WantReply {
		return nil
	}

	if r.ch == nil {
		return r.mux.ackRequest(ok, payload)
	}

	return r.ch.ackRequest(ok)
}

type channelDirection uint8

const (
	channelInbound channelDirection = iota
	channelOutbound
)

// channel is a Channel of a mux.
type channel struct {
	chanType          string
	extraData         []byte
	localId, remoteId uint32

	// maxRemotePayload is the most data the host takes in one packet, without the header.
	maxRemotePayload uint32

	mux *mux

	// decided says that the channel was accepted or refused.
	decided bool

	// established says that the channel can carry traffic.
	established atomic.Bool

	direction channelDirection

	// msg has the answers of the host.
	msg chan any

	// Requests have no ID, so only one at a time waits for its answer.
	sentRequestMu sync.Mutex
	// sentRequestPending says that one waits. No other answer counts, or a host could stop the read loop.
	sentRequestPending atomic.Bool

	incomingRequests chan *Request

	sentEOF bool

	remoteWin  window
	pending    *buffer
	extPending *buffer

	// windowMu guards the window of what the host can send, and what was read since it last grew.
	windowMu   sync.Mutex
	myWindow   uint32
	myConsumed uint32
	// exceeded is how far the host went over the window. OpenSSH bears with a tenth of the window.
	exceeded uint32

	// writeMu guards sentClose and packetPool, and the order of packets. A key exchange can hold it for long.
	writeMu   sync.Mutex
	sentClose bool

	// packetPool has one buffer for each extended stream.
	packetPool map[uint32][]byte

	// closeOnce keeps a second close from a panic.
	closeOnce sync.Once
}

func (m *mux) newChannel(chanType string, direction channelDirection, extraData []byte) *channel {
	ch := &channel{
		remoteWin:        window{Cond: newCond()},
		myWindow:         channelWindowSize,
		pending:          newBuffer(),
		extPending:       newBuffer(),
		direction:        direction,
		incomingRequests: make(chan *Request, chanSize),
		msg:              make(chan any, chanSize),
		chanType:         chanType,
		extraData:        extraData,
		mux:              m,
		packetPool:       make(map[uint32][]byte),
	}
	if !m.chanList.add(ch) {
		// The connection is over, so nobody else closes the channel.
		ch.close()
	}
	return ch
}

func (ch *channel) close() {
	ch.closeOnce.Do(func() {
		ch.pending.eof()
		ch.extPending.eof()
		close(ch.msg)
		close(ch.incomingRequests)
		ch.writeMu.Lock()
		ch.sentClose = true
		ch.writeMu.Unlock()
		// Writers stop.
		ch.remoteWin.close()
	})
}

// responseMessageReceived checks that an answer to a channel open makes sense.
func (ch *channel) responseMessageReceived() error {
	if ch.direction == channelInbound {
		return errors.New("ssh: channel response message received on inbound channel")
	}
	if ch.decided {
		return errors.New("ssh: duplicate response received for channel")
	}
	ch.decided = true
	ch.established.Store(true)
	return nil
}

func (ch *channel) handlePacket(packet []byte) error {
	// Before that, only the answer to the open counts.
	if !ch.established.Load() {
		switch packet[0] {
		case msgChannelOpenConfirm, msgChannelOpenFailure:
		default:
			return nil
		}
	}

	switch packet[0] {
	case msgChannelData, msgChannelExtendedData:
		return ch.handleData(packet)
	case msgChannelClose:
		ch.sendMessage(channelCloseMsg{PeersID: ch.remoteId})
		ch.mux.chanList.remove(ch.localId)
		ch.close()
		return nil
	case msgChannelEOF:
		ch.extPending.eof()
		ch.pending.eof()
		return nil
	}

	decoded, err := decode(packet)
	if err != nil {
		return err
	}

	switch msg := decoded.(type) {
	case *channelOpenFailureMsg:
		if err := ch.responseMessageReceived(); err != nil {
			return err
		}
		ch.mux.chanList.remove(msg.PeersID)
		ch.msg <- msg
	case *channelOpenConfirmMsg:
		if err := ch.responseMessageReceived(); err != nil {
			return err
		}
		if msg.MaxPacketSize < minPacketLength || msg.MaxPacketSize > 1<<31 {
			return fmt.Errorf("ssh: invalid MaxPacketSize %d from peer", msg.MaxPacketSize)
		}
		ch.remoteId = msg.MyID
		ch.maxRemotePayload = msg.MaxPacketSize
		ch.remoteWin.add(msg.MyWindow)
		ch.msg <- msg
	case *windowAdjustMsg:
		if !ch.remoteWin.add(msg.AdditionalBytes) {
			return fmt.Errorf("ssh: invalid window update for %d bytes", msg.AdditionalBytes)
		}
	case *channelRequestMsg:
		ch.incomingRequests <- &Request{
			Type:      msg.Request,
			WantReply: msg.WantReply,
			Payload:   msg.RequestSpecificData,
			ch:        ch,
		}
	case *channelRequestSuccessMsg, *channelRequestFailureMsg:
		if !ch.sentRequestPending.Load() {
			return nil
		}
		select {
		case ch.msg <- msg:
		default:
		}
	default:
		return fmt.Errorf("ssh: unexpected message type %d on channel %d", packet[0], ch.localId)
	}
	return nil
}

var (
	errUndecided      = errors.New("ssh: must Accept or Reject channel")
	errDecidedAlready = errors.New("ssh: can call Accept or Reject only once")
)

func (ch *channel) Accept() (Channel, <-chan *Request, error) {
	if ch.decided {
		return nil, nil, errDecidedAlready
	}
	confirm := channelOpenConfirmMsg{
		PeersID:       ch.remoteId,
		MyID:          ch.localId,
		MyWindow:      ch.myWindow,
		MaxPacketSize: channelMaxPacket,
	}
	ch.decided = true
	ch.established.Store(true)
	if err := ch.sendMessage(confirm); err != nil {
		return nil, nil, err
	}

	return ch, ch.incomingRequests, nil
}

func (ch *channel) Reject(reason RejectionReason, message string) error {
	if ch.decided {
		return errDecidedAlready
	}
	ch.decided = true
	err := ch.sendMessage(channelOpenFailureMsg{
		PeersID:  ch.remoteId,
		Reason:   reason,
		Message:  message,
		Language: "en",
	})

	// Nobody reads a refused channel, so it needs no close. A close here would race with the read loop.
	ch.mux.chanList.remove(ch.localId)

	return err
}

func (ch *channel) SendRequest(name string, wantReply bool, payload []byte) (bool, error) {
	if !ch.decided {
		return false, errUndecided
	}

	if wantReply {
		ch.sentRequestMu.Lock()
		defer ch.sentRequestMu.Unlock()

		ch.sentRequestPending.Store(true)
		defer ch.sentRequestPending.Store(false)
		drain(ch.msg)
	}

	if err := ch.sendMessage(channelRequestMsg{
		PeersID:             ch.remoteId,
		Request:             name,
		WantReply:           wantReply,
		RequestSpecificData: payload,
	}); err != nil || !wantReply {
		return false, err
	}

	msg, ok := <-ch.msg
	if !ok {
		return false, io.EOF
	}
	switch msg.(type) {
	case *channelRequestFailureMsg:
		return false, nil
	case *channelRequestSuccessMsg:
		return true, nil
	default:
		return false, fmt.Errorf("ssh: unexpected response to channel request: %#v", msg)
	}
}

// ackRequest answers a request of the host on the channel.
func (ch *channel) ackRequest(ok bool) error {
	if !ch.decided {
		return errUndecided
	}
	if ok {
		return ch.sendMessage(channelRequestSuccessMsg{PeersID: ch.remoteId})
	}
	return ch.sendMessage(channelRequestFailureMsg{PeersID: ch.remoteId})
}

func (ch *channel) ChannelType() string { return ch.chanType }

func (ch *channel) ExtraData() []byte { return ch.extraData }

// writePacket sends a packet, unless the channel sent its close.
func (ch *channel) writePacket(packet []byte) error {
	ch.writeMu.Lock()
	defer ch.writeMu.Unlock()
	if ch.sentClose {
		return io.EOF
	}
	ch.sentClose = packet[0] == msgChannelClose
	return ch.mux.conn.writePacket(packet)
}

func (ch *channel) sendMessage(msg any) error {
	p := ssh.Marshal(msg)
	binary.BigEndian.PutUint32(p[1:], ch.remoteId)
	return ch.writePacket(p)
}
