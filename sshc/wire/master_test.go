package wire

import (
	"bufio"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// playMaster answers the client with one packet for each it sends.
func playMaster(t *testing.T, answers ...[]byte) net.Conn {
	t.Helper()
	near, far := net.Pipe()
	t.Cleanup(func() { near.Close() })
	go func() {
		defer far.Close()
		p := &masterPackets{conn: far, in: bufio.NewReader(far)}
		for _, answer := range answers {
			if _, err := p.receive(); err != nil {
				return
			}
			if err := p.send(answer); err != nil {
				return
			}
		}
	}()
	return near
}

func TestAMasterThatDoesNotCarryPacketsIsAnError(t *testing.T) {
	for name, c := range map[string]struct {
		answers [][]byte
		want    string
	}{
		"hangs up":        {nil, ""},
		"other version":   {[][]byte{words(masterHello, 9)}, "another protocol"},
		"no hello":        {[][]byte{words(masterProxied, masterVersion)}, "another protocol"},
		"cut":             {[][]byte{{1, 2}}, "unexpected EOF"},
		"no proxy mode":   {[][]byte{words(masterHello, masterVersion), words(0x80000003, 0)}, "no channels of others"},
		"ends in between": {[][]byte{words(masterHello, masterVersion)}, ""},
	} {
		_, _, _, err := NewMasterConn(playMaster(t, c.answers...))
		assert.ErrorContains(t, err, c.want, name)
	}
}

func TestAMasterGetsNoGlobalRequest(t *testing.T) {
	conn, _, _, err := NewMasterConn(playMaster(t, words(masterHello, masterVersion), words(masterProxied, 0)))
	require.NoError(t, err)
	_, _, err = conn.SendRequest("keepalive@openssh.com", true, nil)
	assert.ErrorIs(t, err, ErrMaster)
	assert.ErrorIs(t, conn.Ping(nil), ErrNoPing)
	assert.Nil(t, conn.HostKey())
	assert.Error(t, conn.Wait(), "the master is gone")
}

func TestABadPacketOfAMasterIsAnError(t *testing.T) {
	for name, raw := range map[string][]byte{"too long": {0xff, 0, 0, 0}, "empty": {0, 0, 0, 1, 0}, "cut": {0, 0, 0, 9, 0}} {
		near, far := net.Pipe()
		go func() {
			_, _ = far.Write(raw)
			far.Close()
		}()
		_, err := (&masterPackets{conn: near, in: bufio.NewReader(near)}).readPacket()
		assert.Error(t, err, name)
		near.Close()
	}
}
