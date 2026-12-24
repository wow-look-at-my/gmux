// join.go carries the bytes of one connection.

package forward

import (
	"context"
	"io"
	"net"
	"sync"

	"github.com/wow-look-at-my/go-tmux/sshc/wire"
)

// far is a channel to the host. in reads it, after what was read of it before.
type far struct {
	wire.Channel
	in       io.Reader
	requests <-chan *wire.Request
}

// join carries bytes between a connection and a channel until both directions are over, or ctx is. near reads the
// connection. The end of one direction leaves the other open.
func join(ctx context.Context, conn net.Conn, near io.Reader, ch far) {
	var parts sync.WaitGroup
	defer parts.Wait()
	defer context.AfterFunc(ctx, func() {
		ch.Close()
		conn.Close()
	})()
	written, read := make(chan struct{}), make(chan struct{})
	parts.Go(func() {
		if _, err := io.Copy(conn, ch.in); err == nil {
			closeWrite(conn)
		}
		close(written)
		// A connection that takes no more may still send, so the channel stays and its data goes nowhere.
		_, _ = io.Copy(io.Discard, ch.in)
	})
	parts.Go(func() {
		_, _ = io.Copy(ch, near)
		_ = ch.CloseWrite()
		close(read)
	})
	parts.Go(func() {
		refuse(ch.requests)
		// The host closed the channel, so what the connection still sends has nowhere to go.
		<-written
		conn.Close()
	})
	<-written
	<-read
	ch.Close()
	conn.Close()
}

// refuse answers each request of a channel until the channel is closed. A forward serves none.
func refuse(requests <-chan *wire.Request) {
	for request := range requests {
		if request.WantReply {
			_ = request.Reply(false, nil)
		}
	}
}

// closeWrite tells the connection that no more bytes come.
func closeWrite(conn net.Conn) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
}
