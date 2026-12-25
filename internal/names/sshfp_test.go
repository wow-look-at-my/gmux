package names

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

// record is one record of an answer, for the name the question asked about.
func record(kind dnsmessage.Type, data []byte) []byte {
	out := binary.BigEndian.AppendUint16([]byte{0xc0, 12}, uint16(kind))
	out = append(out, 0, 1, 0, 0, 0, 9)
	return append(binary.BigEndian.AppendUint16(out, uint16(len(data))), data...)
}

// bothPorts listens on one port with tcp and with udp. Another program can hold a port for one of them.
func bothPorts(t *testing.T) (tcp net.Listener, udp net.PacketConn) {
	require.Eventually(t, func() bool {
		var err error
		if tcp, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return false
		}
		if udp, err = net.ListenPacket("udp", tcp.Addr().String()); err != nil {
			tcp.Close()
		}
		return err == nil
	}, 10*time.Second, time.Millisecond)
	return tcp, udp
}

// serveDNS answers each question with the flags and the records given. The answer over udp is cut when cut is set.
func serveDNS(t *testing.T, flags uint16, cut bool, records ...[]byte) {
	t.Serial("the test puts its own server in place of the ones of resolv.conf")
	tcp, udp := bothPorts(t)
	t.Cleanup(func() { tcp.Close(); udp.Close() })
	file := filepath.Join(t.TempDir(), "resolv.conf")
	require.NoError(t, os.WriteFile(file, []byte("search x\noptions edns0 trust-ad\nnameserver "+udp.LocalAddr().String()+"\n"), 0o600))
	real := resolvConf
	t.Cleanup(func() { resolvConf = real })
	resolvConf = file
	reply := func(query []byte, flags uint16) []byte {
		// The question goes back without the record that carries its options.
		out := append([]byte(nil), query[:len(query)-11]...)
		binary.BigEndian.PutUint16(out[2:], 0x8000|flags)
		binary.BigEndian.PutUint16(out[6:], uint16(len(records)))
		out[11] = 0
		for _, r := range records {
			out = append(out, r...)
		}
		return out
	}
	go func() {
		for {
			query := make([]byte, 512)
			n, from, err := udp.ReadFrom(query)
			if err != nil {
				return
			}
			with := flags
			if cut {
				with |= 0x200
			}
			_, _ = udp.WriteTo([]byte("noise from elsewhere"), from)
			_, _ = udp.WriteTo(reply(query[:n], with), from)
		}
	}()
	go func() {
		for {
			conn, err := tcp.Accept()
			if err != nil {
				return
			}
			var size [2]byte
			_, _ = io.ReadFull(conn, size[:])
			query := make([]byte, binary.BigEndian.Uint16(size[:]))
			_, _ = io.ReadFull(conn, query)
			answer := reply(query, flags)
			_, _ = conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(answer))), answer...))
			conn.Close()
		}
	}()
}

func TestTheDNSNamesTheKeysOfAHost(t *testing.T) {
	t.Serial("resolv.conf of this process is one variable, and the last case here names a file that is not there")
	for _, cut := range []bool{false, true} {
		serveDNS(t, 0x20, cut, record(5, []byte("alias")), record(typeSSHFP, []byte{4, 2, 7, 8, 9}), record(typeSSHFP, []byte{1}))
		got, secure, err := Fingerprints(t.Context(), "box.example.")
		require.NoError(t, err)
		assert.True(t, secure)
		assert.Equal(t, []Fingerprint{{Algorithm: 4, Hash: 2, Digest: []byte{7, 8, 9}}}, got)
	}
	text, err := os.ReadFile(resolvConf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(resolvConf, bytes.ReplaceAll(text, []byte("trust-ad"), nil), 0o600))
	_, secure, err := Fingerprints(t.Context(), "box")
	require.NoError(t, err)
	assert.False(t, secure, "the word of a server counts only where resolv.conf trusts it")
	serveDNS(t, 0, false)
	got, secure, err := Fingerprints(t.Context(), "box")
	require.NoError(t, err)
	assert.False(t, secure)
	assert.Empty(t, got)
	serveDNS(t, 3, false)
	_, _, err = Fingerprints(t.Context(), "box")
	assert.ErrorContains(t, err, "error 3")
	_, _, err = Fingerprints(t.Context(), "a..b")
	assert.Error(t, err)
	resolvConf = filepath.Join(t.TempDir(), "none")
	_, _, err = Fingerprints(t.Context(), "box")
	assert.ErrorContains(t, err, "no server")
}

func TestACutAnswerOfTheDNSIsAnError(t *testing.T) {
	query, err := question("box")
	require.NoError(t, err)
	whole := append(append([]byte(nil), query[:len(query)-11]...), record(typeSSHFP, []byte{4, 2, 7})...)
	binary.BigEndian.PutUint16(whole[2:], 0x8000)
	whole[7], whole[11] = 1, 0
	for size := 12; size < len(whole); size++ {
		_, _, err := answered(whole[:size])
		assert.Error(t, err, size)
	}
	got, _, err := answered(whole)
	require.NoError(t, err)
	assert.Len(t, got, 1)
}
