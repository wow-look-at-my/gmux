package forward

import (
	"net"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// keeps reads whether a socket sends keepalives.
func keeps(t *testing.T, conn net.Conn) bool {
	t.Helper()
	raw, err := conn.(syscall.Conn).SyscallConn()
	require.NoError(t, err)
	var on int
	var failure error
	require.NoError(t, raw.Control(func(fd uintptr) {
		on, failure = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_KEEPALIVE)
	}))
	require.NoError(t, failure)
	return on != 0
}

func TestTCPKeepAliveSaysWhichSocketsHaveKeepalives(t *testing.T) {
	for value, want := range map[string]struct{ host, others bool }{
		"yes": {host: true}, "transport": {host: true}, "no": {}, "all": {host: true, others: true},
	} {
		conf := resolve(t, "TCPKeepAlive "+value)
		listener, err := listenConfig(conf).Listen(t.Context(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer listener.Close()

		host, err := HostDialer(conf).Dial("tcp", listener.Addr().String())
		require.NoError(t, err)
		defer host.Close()
		assert.Equal(t, want.host, keeps(t, host), "%s: the host", value)

		target, err := socketDialer(conf).Dial("tcp", listener.Addr().String())
		require.NoError(t, err)
		defer target.Close()
		assert.Equal(t, want.others, keeps(t, target), "%s: the target of a forward", value)

		taken, err := listener.Accept()
		require.NoError(t, err)
		defer taken.Close()
		assert.Equal(t, want.others, keeps(t, taken), "%s: a connection that a forward takes", value)
	}
}
