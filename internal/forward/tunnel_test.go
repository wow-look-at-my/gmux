package forward

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	// The server half stays this package, whatever carries the client.
	host "golang.org/x/crypto/ssh"
)

// packet4 and packet6 are packets with a header that says their size.
func packet4(data string) []byte {
	b := make([]byte, inetHeader)
	b[0] = 0x45
	binary.BigEndian.PutUint16(b[2:], uint16(inetHeader+len(data)))
	return append(b, data...)
}

func packet6(data string) []byte {
	b := make([]byte, inet6Header)
	b[0] = 0x60
	binary.BigEndian.PutUint16(b[4:], uint16(len(data)))
	return append(b, data...)
}

func withFamily(family uint32, packet []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, family), packet...)
}

// frame is an ethernet frame of a type. fill makes it as long as a network card does.
func frame(kind uint16, fill bool, data []byte) []byte {
	b := append(binary.BigEndian.AppendUint16([]byte("\x02aaaaa\x02bbbbb"), kind), data...)
	if fill && len(b) < minFrame {
		b = append(b, make([]byte, minFrame-len(b))...)
	}
	return b
}

// pieces reads one piece at each call, as far as there is room for it.
type pieces [][]byte

func (p *pieces) Read(b []byte) (int, error) {
	if len(*p) == 0 {
		return 0, io.EOF
	}
	n := copy(b, (*p)[0])
	if (*p)[0] = (*p)[0][n:]; len((*p)[0]) == 0 {
		*p = (*p)[1:]
	}
	return n, nil
}

func allOf(t *testing.T, m messages) (all []string) {
	t.Helper()
	for {
		message, err := m.next()
		if err != nil {
			require.ErrorIs(t, err, io.EOF)
			return all
		}
		all = append(all, string(message))
	}
}

func TestPacketsThatArriveTogetherComeApart(t *testing.T) {
	want := []string{string(packet4("")), string(packet6("six")), string(packet4(strings.Repeat("x", 1400))), string(packet6(""))}
	var joined []byte
	for _, packet := range want {
		joined = append(joined, withFamily(tunnelInet, []byte(packet))...)
	}
	for _, room := range []int{1500, 2000, 1 << 16} {
		assert.Equal(t, want, allOf(t, messages{in: &pieces{slices.Clone(joined)}, buf: make([]byte, room)}), "room for %d bytes", room)
	}
	broken := pieces{withFamily(2, []byte("junk that is long enough for a header")), withFamily(2, packet4("a"))[:22],
		withFamily(2, []byte{0x45}), withFamily(2, packet4("whole"))}
	assert.Equal(t, []string{string(packet4("whole"))}, allOf(t, messages{in: &broken, buf: make([]byte, 1<<16)}))
}

func TestFramesThatArriveTogetherComeApart(t *testing.T) {
	tagged := append([]byte{0, 5, 8, 0}, packet4("tagged")...)
	want := []string{
		string(frame(0x0806, true, make([]byte, 28))), string(frame(0x0806, false, make([]byte, 28))),
		string(frame(0x0800, false, packet4("four"))), string(frame(0x0800, true, packet4("f"))), string(frame(0x86dd, false, packet6("six"))),
		string(frame(0x8100, false, tagged)), string(frame(5, true, []byte("8023!"))), string(frame(0x88cc, false, []byte("the last one"))),
	}
	joined := pieces{[]byte(strings.Join(want, ""))}
	assert.Equal(t, want, allOf(t, messages{in: &joined, ethernet: true, buf: make([]byte, 1<<16)}))
	short := pieces{[]byte("short"), []byte(want[2])[:30], frame(0x0800, false, make([]byte, 40))}
	assert.Equal(t, []string{"short", want[2][:30], string(frame(0x0800, false, make([]byte, 40)))},
		allOf(t, messages{in: &short, ethernet: true, buf: make([]byte, 1<<16)}))
}

// wires is a device of the test. in is what the machine sends out, and out what it is given.
type wires struct {
	in, out chan []byte
	closed  chan struct{}
	once    sync.Once
}

func (w *wires) Read(b []byte) (int, error) {
	select {
	case packet := <-w.in:
		return copy(b, packet), nil
	case <-w.closed:
		return 0, os.ErrClosed
	}
}

func (w *wires) Write(b []byte) (int, error) {
	if string(b) == string(packet4("down")) {
		return 0, errors.New("the interface is down")
	}
	select {
	case w.out <- bytes.Clone(b):
		return len(b), nil
	case <-w.closed:
		return 0, os.ErrClosed
	}
}

func (w *wires) Close() error {
	w.once.Do(func() { close(w.closed) })
	return nil
}

func useWires(t *testing.T) (w *wires, asked *[2]uint32) {
	t.Helper()
	w, asked = &wires{in: make(chan []byte), out: make(chan []byte, 8), closed: make(chan struct{})}, new([2]uint32)
	before := openDevice
	t.Cleanup(func() { openDevice = before })
	openDevice = func(mode, unit uint32) (device, string, error) {
		*asked = [2]uint32{mode, unit}
		return w, "tun7", nil
	}
	return w, asked
}

// tunnelAt opens a tunnel and returns the end of the host, with the mode and the unit it was asked for.
func tunnelAt(t *testing.T, client *clientHalf, server *peer, lines ...string) (*Tunnel, host.Channel, [2]uint32) {
	t.Helper()
	made := make(chan host.Channel, 1)
	var payload [2]uint32
	go func() {
		open := <-server.opens
		var spec struct{ Mode, Unit uint32 }
		if open.ChannelType() != "tun@openssh.com" || host.Unmarshal(open.ExtraData(), &spec) != nil {
			_ = open.Reject(host.UnknownChannelType, "")
			return
		}
		payload = [2]uint32{spec.Mode, spec.Unit}
		channel, requests, err := open.Accept()
		if err == nil {
			go host.DiscardRequests(requests)
			made <- channel
		}
	}()
	tunnel, name, err := OpenTunnel(client, resolve(t, lines...), Options{})
	require.NoError(t, err)
	assert.Equal(t, "tun7", name)
	return tunnel, <-made, payload
}

func TestATunnelCarriesPacketsWithTheirFamily(t *testing.T) {
	t.Serial("openDevice is replaced for the package by a device of channels with tun7 as its name")
	w, asked := useWires(t)
	client, server := peers(t)
	tunnel, channel, payload := tunnelAt(t, client, server, "Tunnel yes", "TunnelDevice 7:3")
	assert.Equal(t, [2]uint32{modePoint, 7}, *asked)
	assert.Equal(t, [2]uint32{modePoint, 3}, payload)

	w.in <- []byte("too short")
	w.in <- packet4(strings.Repeat("x", maxMessage))
	for _, packet := range [][]byte{withFamily(tunnelInet, packet4("out")), withFamily(tunnelInet6, packet6("out"))} {
		w.in <- packet[4:]
		got := make([]byte, len(packet))
		_, err := io.ReadFull(channel, got)
		require.NoError(t, err)
		assert.Equal(t, packet, got)
	}
	for _, packet := range [][]byte{packet4("down"), packet4("in"), packet6("in")} {
		_, err := channel.Write(withFamily(tunnelInet, packet))
		require.NoError(t, err)
	}
	assert.Equal(t, packet4("in"), <-w.out)
	assert.Equal(t, packet6("in"), <-w.out)
	go func() { _, _ = io.Copy(io.Discard, channel); channel.Close() }()
	tunnel.Close()
	noneStays(t)
}

func TestATunnelOfEthernetCarriesFramesAsTheyAre(t *testing.T) {
	t.Serial("the package opens a pretend tap here, and any other tunnel would get the same one")
	w, asked := useWires(t)
	client, server := peers(t)
	_, channel, payload := tunnelAt(t, client, server, "Tunnel ethernet")
	assert.Equal(t, [2]uint32{modeEthernet, anyUnit}, *asked)
	assert.Equal(t, [2]uint32{modeEthernet, anyUnit}, payload)
	sent := frame(0x0800, false, packet4("out"))
	w.in <- sent
	got := make([]byte, len(sent))
	_, err := io.ReadFull(channel, got)
	require.NoError(t, err)
	assert.Equal(t, sent, got)
	_, err = channel.Write(sent)
	require.NoError(t, err)
	assert.Equal(t, sent, <-w.out)

	require.NoError(t, client.Close())
	<-w.closed
	noneStays(t)
}

func TestAHostThatRefusesTheTunnelLeavesNoDevice(t *testing.T) {
	t.Serial("a refused tunnel closes the device this test puts in the way of the real ones")
	w, _ := useWires(t)
	client, server := peers(t)
	go func() { _ = (<-server.opens).Reject(host.Prohibited, "open failed") }()
	_, _, err := OpenTunnel(client, resolve(t, "Tunnel point-to-point"), Options{})
	assert.ErrorContains(t, err, "tunnel forwarding failed")
	<-w.closed
	noneStays(t)
}

func TestTheConfigSaysWhichTunnel(t *testing.T) {
	for _, one := range []struct {
		lines             []string
		mode, here, there uint32
		wrong             bool
	}{
		{lines: []string{"Tunnel no"}},
		{lines: []string{"TunnelDevice 1:2"}},
		{lines: []string{"Tunnel yes"}, mode: modePoint, here: anyUnit, there: anyUnit},
		{lines: []string{"Tunnel Ethernet", "TunnelDevice 4"}, mode: modeEthernet, here: 4, there: anyUnit},
		{lines: []string{"Tunnel true", "TunnelDevice Any:0"}, mode: modePoint, here: anyUnit, there: 0},
		{lines: []string{"Tunnel yes", "TunnelDevice x"}, wrong: true},
		{lines: []string{"Tunnel yes", "TunnelDevice 1:-2"}, wrong: true},
		{lines: []string{"Tunnel yes", "TunnelDevice 2147483647"}, wrong: true},
	} {
		mode, here, there, err := tunnelOf(resolve(t, one.lines...))
		if one.wrong {
			assert.Error(t, err, one.lines)
			continue
		}
		require.NoError(t, err, one.lines)
		assert.Equal(t, [3]uint32{one.mode, one.here, one.there}, [3]uint32{mode, here, there}, one.lines)
	}
}

func TestTheAddressOfAUtunIsTheOneAppleReads(t *testing.T) {
	address := utunAddress(5, 7)
	want := make([]byte, 32)
	want[0], want[1] = 32, 32
	binary.NativeEndian.PutUint16(want[2:], 2)
	binary.NativeEndian.PutUint32(want[4:], 5)
	binary.NativeEndian.PutUint32(want[8:], 8)
	assert.Equal(t, want, address[:])
	address = utunAddress(5, anyUnit)
	assert.Zero(t, binary.NativeEndian.Uint32(address[8:]))
	_, _, err := openUtun(modeEthernet, 0)
	assert.Error(t, err)
}

func TestAUtunHasTheFamilyOfAppleBeforeEachPacket(t *testing.T) {
	read, written, err := os.Pipe()
	require.NoError(t, err)
	defer read.Close()
	out := &utun{File: written}
	in := &utun{File: read, in: make([]byte, 100)}
	for family, packet := range map[uint32][]byte{2: packet4("four"), 30: packet6("six")} {
		n, err := out.Write(packet)
		require.NoError(t, err)
		assert.Equal(t, len(packet), n)
		raw := make([]byte, 4+len(packet))
		_, err = io.ReadFull(read, raw)
		require.NoError(t, err)
		assert.Equal(t, withFamily(family, packet), raw)
		_, err = written.Write(raw)
		require.NoError(t, err)
		got := make([]byte, 100)
		n, err = in.Read(got)
		require.NoError(t, err)
		assert.Equal(t, packet, got[:n])
	}
	written.Close()
	_, err = in.Read(nil)
	assert.Error(t, err)
}
