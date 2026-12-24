// mux.go holds chanList.

package wire

import (
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"
)

// chanList has the channels of a connection. It is safe for concurrent use.
type chanList struct {
	sync.Mutex

	// chans has each channel at its local ID.
	chans []*channel

	// closed says that dropAll ran.
	closed bool
}

// add gives a channel its local ID. It reports false once dropAll ran.
func (c *chanList) add(ch *channel) bool {
	c.Lock()
	defer c.Unlock()
	if c.closed {
		return false
	}
	i := slices.Index(c.chans, nil)
	if i < 0 {
		i = len(c.chans)
		c.chans = append(c.chans, nil)
	}
	c.chans[i] = ch
	ch.localId = uint32(i)
	return true
}

// getChan returns the channel of an ID, or nil.
func (c *chanList) getChan(id uint32) *channel {
	c.Lock()
	defer c.Unlock()
	if id < uint32(len(c.chans)) {
		return c.chans[id]
	}
	return nil
}

func (c *chanList) remove(id uint32) {
	c.Lock()
	defer c.Unlock()
	if id < uint32(len(c.chans)) {
		c.chans[id] = nil
	}
}

// dropAll empties the list for good and returns what was in it.
func (c *chanList) dropAll() []*channel {
	c.Lock()
	defer c.Unlock()
	r := slices.DeleteFunc(c.chans, func(ch *channel) bool { return ch == nil })
	c.chans = nil
	c.closed = true
	return r
}

func (c *chanList) isClosed() bool {
	c.Lock()
	defer c.Unlock()
	return c.closed
}

// mux is the connection protocol: many channels over one transport.
type mux struct {
	conn     packetConn
	chanList chanList

	incomingChannels chan NewChannel

	globalSentMu sync.Mutex
	// globalSentPending says that a request waits for its answer.
	globalSentPending atomic.Bool
	globalResponses   chan any
	incomingRequests  chan *Request

	errCond *sync.Cond
	err     error
}

func (m *mux) Wait() error {
	m.errCond.L.Lock()
	defer m.errCond.L.Unlock()
	for m.err == nil {
		m.errCond.Wait()
	}
	return m.err
}

func newMux(p packetConn) *mux {
	m := &mux{
		conn:             p,
		incomingChannels: make(chan NewChannel, chanSize),
		globalResponses:  make(chan any, 1),
		incomingRequests: make(chan *Request, chanSize),
		errCond:          newCond(),
	}
	go m.loop()
	return m
}

func (m *mux) sendMessage(msg any) error {
	return m.conn.writePacket(ssh.Marshal(msg))
}

// drain empties a channel of answers, so that an old one cannot answer the next request.
func drain(answers <-chan any) {
	for {
		select {
		case _, ok := <-answers:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

func (m *mux) SendRequest(name string, wantReply bool, payload []byte) (bool, []byte, error) {
	if wantReply {
		m.globalSentMu.Lock()
		defer m.globalSentMu.Unlock()

		// Only an answer that comes while a request waits counts.
		m.globalSentPending.Store(true)
		defer m.globalSentPending.Store(false)
		drain(m.globalResponses)
	}

	if err := m.sendMessage(globalRequestMsg{
		Type:      name,
		WantReply: wantReply,
		Data:      payload,
	}); err != nil {
		return false, nil, err
	}

	if !wantReply {
		return false, nil, nil
	}

	msg, ok := <-m.globalResponses
	if !ok {
		return false, nil, io.EOF
	}
	if msg, ok := msg.(*globalRequestSuccessMsg); ok {
		return true, msg.Data, nil
	}
	return false, msg.(*globalRequestFailureMsg).Data, nil
}

// ackRequest answers a global request of the host.
func (m *mux) ackRequest(ok bool, data []byte) error {
	if ok {
		return m.sendMessage(globalRequestSuccessMsg{Data: data})
	}
	return m.sendMessage(globalRequestFailureMsg{Data: data})
}

// loop reads packets until there is an error.
func (m *mux) loop() {
	var err error
	for err == nil {
		err = m.onePacket()
	}

	for _, ch := range m.chanList.dropAll() {
		ch.close()
	}

	close(m.incomingChannels)
	close(m.incomingRequests)
	close(m.globalResponses)

	m.conn.Close()

	m.errCond.L.Lock()
	m.err = err
	m.errCond.Broadcast()
	m.errCond.L.Unlock()
}

func (m *mux) onePacket() error {
	packet, err := m.conn.readPacket()
	if err != nil {
		return err
	}

	switch packet[0] {
	case msgChannelOpen:
		return m.handleChannelOpen(packet)
	case msgGlobalRequest, msgRequestSuccess, msgRequestFailure:
		return m.handleGlobalPacket(packet)
	case msgPing:
		var msg pingMsg
		if err := ssh.Unmarshal(packet, &msg); err != nil {
			return fmt.Errorf("ssh: bad ping@openssh.com message: %w", err)
		}
		return m.sendMessage(pongMsg(msg))
	case msgPong, msgUnimplemented:
		return nil
	}

	// All other messages are of a channel. One that is not has no place here.
	if packet[0] < msgChannelOpen || packet[0] > msgChannelFailure {
		return unexpectedMessageError(msgChannelData, packet[0])
	}
	if len(packet) < 5 {
		return parseError(packet[0])
	}
	id := binary.BigEndian.Uint32(packet[1:])
	ch := m.chanList.getChan(id)
	if ch == nil {
		return m.handleUnknownChannelPacket(id, packet)
	}

	return ch.handlePacket(packet)
}

func (m *mux) handleGlobalPacket(packet []byte) error {
	msg, err := decode(packet)
	if err != nil {
		return err
	}

	if msg, ok := msg.(*globalRequestMsg); ok {
		m.incomingRequests <- &Request{
			Type:      msg.Type,
			WantReply: msg.WantReply,
			Payload:   msg.Data,
			mux:       m,
		}
		return nil
	}

	// An answer that nobody waits for could else answer a later request.
	if m.globalSentPending.Load() {
		select {
		case m.globalResponses <- msg:
		default:
		}
	}
	return nil
}

// handleChannelOpen passes on a channel that the host opens.
func (m *mux) handleChannelOpen(packet []byte) error {
	var msg channelOpenMsg
	if err := ssh.Unmarshal(packet, &msg); err != nil {
		return err
	}

	if msg.MaxPacketSize < minPacketLength || msg.MaxPacketSize > 1<<31 {
		return m.sendMessage(channelOpenFailureMsg{
			PeersID:  msg.PeersID,
			Reason:   ConnectionFailed,
			Message:  "invalid request",
			Language: "en_US.UTF-8",
		})
	}

	c := m.newChannel(msg.ChanType, channelInbound, msg.TypeSpecificData)
	c.remoteId = msg.PeersID
	c.maxRemotePayload = msg.MaxPacketSize
	c.remoteWin.add(msg.PeersWindow)
	m.incomingChannels <- c
	return nil
}

func (m *mux) OpenChannel(chanType string, extra []byte) (Channel, <-chan *Request, error) {
	ch, err := m.openChannel(chanType, extra)
	if err != nil {
		return nil, nil, err
	}

	return ch, ch.incomingRequests, nil
}

func (m *mux) openChannel(chanType string, extra []byte) (*channel, error) {
	ch := m.newChannel(chanType, channelOutbound, extra)
	if m.chanList.isClosed() {
		return nil, io.EOF
	}

	open := channelOpenMsg{
		ChanType:         chanType,
		PeersWindow:      ch.myWindow,
		MaxPacketSize:    channelMaxPacket,
		TypeSpecificData: extra,
		PeersID:          ch.localId,
	}
	if err := m.sendMessage(open); err != nil {
		return nil, err
	}

	msg, ok := <-ch.msg
	if !ok {
		return nil, io.EOF
	}
	switch msg := msg.(type) {
	case *channelOpenConfirmMsg:
		return ch, nil
	case *channelOpenFailureMsg:
		return nil, &OpenChannelError{Reason: msg.Reason, Message: msg.Message}
	default:
		return nil, fmt.Errorf("ssh: unexpected packet in response to channel open: %T", msg)
	}
}

func (m *mux) handleUnknownChannelPacket(id uint32, packet []byte) error {
	msg, err := decode(packet)
	if err != nil {
		return err
	}

	switch msg := msg.(type) {
	case *channelRequestMsg:
		if msg.WantReply {
			return m.sendMessage(channelRequestFailureMsg{PeersID: msg.PeersID})
		}
		return nil
	case *windowAdjustMsg:
		// The channel can be closed since the host sent this.
		return nil
	}
	return fmt.Errorf("ssh: invalid channel %d", id)
}
