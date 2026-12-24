// channel_io.go holds minPayloadSize.

package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// minPayloadSize is the smaller of both. A length can be more than a uint32 holds.
func minPayloadSize(limit uint32, length int) uint32 {
	return uint32(min(int64(limit), int64(length)))
}

// WriteExtended writes to one of the streams of the channel.
func (ch *channel) WriteExtended(data []byte, extendedCode uint32) (n int, err error) {
	if ch.sentEOF {
		return 0, io.EOF
	}
	// The header is the message number, the channel and the length.
	opCode := byte(msgChannelData)
	headerLength := uint32(9)
	if extendedCode > 0 {
		headerLength += 4
		opCode = msgChannelExtendedData
	}

	ch.writeMu.Lock()
	packet := ch.packetPool[extendedCode]
	ch.writeMu.Unlock()

	for len(data) > 0 {
		space := minPayloadSize(ch.maxRemotePayload, len(data))
		if space, err = ch.remoteWin.reserve(space); err != nil {
			return n, err
		}
		if want := headerLength + space; uint32(cap(packet)) < want {
			packet = make([]byte, want)
		} else {
			packet = packet[:want]
		}

		todo := data[:space]

		packet[0] = opCode
		binary.BigEndian.PutUint32(packet[1:], ch.remoteId)
		if extendedCode > 0 {
			binary.BigEndian.PutUint32(packet[5:], extendedCode)
		}
		binary.BigEndian.PutUint32(packet[headerLength-4:], uint32(len(todo)))
		copy(packet[headerLength:], todo)
		// This waits with no lock of the channel, which the read loop can need.
		if conn, ok := ch.mux.conn.(interface{ waitForRoom() }); ok {
			conn.waitForRoom()
		}
		if err = ch.writePacket(packet); err != nil {
			return n, err
		}

		n += len(todo)
		data = data[len(todo):]
	}

	ch.writeMu.Lock()
	ch.packetPool[extendedCode] = packet
	ch.writeMu.Unlock()

	return n, err
}

func (ch *channel) handleData(packet []byte) error {
	headerLen := 9
	isExtendedData := packet[0] == msgChannelExtendedData
	if isExtendedData {
		headerLen = 13
	}
	if len(packet) < headerLen {
		return parseError(packet[0])
	}

	var extended uint32
	if isExtendedData {
		extended = binary.BigEndian.Uint32(packet[5:])
	}

	length := binary.BigEndian.Uint32(packet[headerLen-4 : headerLen])
	if length == 0 {
		return nil
	}

	data := packet[headerLen:]
	if length != uint32(len(data)) {
		return errors.New("ssh: wrong packet length")
	}

	ch.windowMu.Lock()
	if ch.myWindow >= length {
		ch.myWindow -= length
		ch.exceeded = 0
	} else {
		ch.exceeded += length - ch.myWindow
		ch.myWindow = 0
	}
	tooMuch := ch.exceeded > channelWindowSize/10
	ch.windowMu.Unlock()
	if tooMuch {
		return errors.New("ssh: remote side wrote too much")
	}

	switch extended {
	case 0:
		ch.pending.write(data)
	case 1:
		ch.extPending.write(data)
	default:
		// Nobody can read this stream, so its data goes, and the window grows back at once.
		if err := ch.adjustWindow(length); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
	}
	return nil
}

// adjustWindow notes that adj bytes were read, and lets the host send more now and then.
func (ch *channel) adjustWindow(adj uint32) error {
	ch.windowMu.Lock()
	ch.myConsumed += adj
	var sendAdj uint32
	if (int64(channelWindowSize)-int64(ch.myWindow) > 3*channelMaxPacket) ||
		(ch.myWindow < channelWindowSize/2) {
		sendAdj = ch.myConsumed
		ch.myConsumed = 0
		ch.myWindow += sendAdj
	}
	ch.windowMu.Unlock()
	if sendAdj == 0 {
		return nil
	}
	return ch.sendMessage(windowAdjustMsg{
		AdditionalBytes: sendAdj,
	})
}

// ReadExtended reads from one of the streams of the channel.
func (ch *channel) ReadExtended(data []byte, extended uint32) (n int, err error) {
	switch extended {
	case 1:
		n, err = ch.extPending.Read(data)
	case 0:
		n, err = ch.pending.Read(data)
	default:
		return 0, fmt.Errorf("ssh: extended code %d unimplemented", extended)
	}

	if n > 0 {
		// A closed channel still gives what is in the buffer.
		if err = ch.adjustWindow(uint32(n)); errors.Is(err, io.EOF) {
			err = nil
		}
	}

	return n, err
}

// extChannel is one extended stream of a channel.
type extChannel struct {
	code uint32
	ch   *channel
}

func (e *extChannel) Write(data []byte) (n int, err error) {
	return e.ch.WriteExtended(data, e.code)
}

func (e *extChannel) Read(data []byte) (n int, err error) {
	return e.ch.ReadExtended(data, e.code)
}

func (ch *channel) Read(data []byte) (int, error) {
	if !ch.decided {
		return 0, errUndecided
	}
	return ch.ReadExtended(data, 0)
}

func (ch *channel) Write(data []byte) (int, error) {
	if !ch.decided {
		return 0, errUndecided
	}
	return ch.WriteExtended(data, 0)
}

func (ch *channel) CloseWrite() error {
	if !ch.decided {
		return errUndecided
	}
	ch.sentEOF = true
	return ch.sendMessage(channelEOFMsg{PeersID: ch.remoteId})
}

func (ch *channel) Close() error {
	if !ch.decided {
		return errUndecided
	}

	return ch.sendMessage(channelCloseMsg{PeersID: ch.remoteId})
}

func (ch *channel) Stderr() io.ReadWriter {
	if !ch.decided {
		return nil
	}
	return &extChannel{1, ch}
}
