// proxied.go serves what an ssh asks a control master for besides sessions: the proxy mode, and facts of the connection.

package sshc

import (
	"cmp"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

func (l *lender) Allow() error { return l.allow("Allow multiplex proxy connection? ") }

// Proxy joins each channel that an ssh opens to one of the same kind on the host. A forward by the host is refused:
// `ssh -O forward` asks for one.
func (l *lender) Proxy(conn net.Conn) {
	use := &Session{ended: make(chan struct{}), closed: make(chan struct{})}
	l.use(use)
	defer close(use.ended)
	near, channels, requests := ssh.NewControlServerConn(conn)
	defer near.Close()
	go ssh.DiscardRequests(requests)
	var work sync.WaitGroup
	defer work.Wait()
	for asked := range channels {
		work.Go(func() { l.bridge(asked) })
	}
}

func (l *lender) bridge(asked ssh.NewChannel) {
	far, answers, err := l.c.client.OpenChannel(asked.ChannelType(), asked.ExtraData())
	if err != nil {
		reason, message := ssh.ConnectionFailed, err.Error()
		if refused, ok := err.(*ssh.OpenChannelError); ok {
			reason, message = refused.Reason, refused.Message
		}
		_ = asked.Reject(reason, message)
		return
	}
	defer far.Close()
	near, requests, err := asked.Accept()
	if err != nil {
		return
	}
	defer near.Close()
	go func() {
		// An ssh that leaves closes its channel, and the program on the host then ends as well.
		pass(requests, far)
		far.Close()
	}()
	go func() {
		_, _ = io.Copy(far, near)
		_ = far.CloseWrite()
	}()
	var output, back sync.WaitGroup
	output.Go(func() { _, _ = io.Copy(near, far) })
	output.Go(func() { _, _ = io.Copy(near.Stderr(), far.Stderr()) })
	back.Go(func() { pass(answers, near) })
	if asked.ChannelType() == "session" {
		// An ssh takes no status after the end of the output, so the status goes first.
		back.Wait()
	}
	output.Wait()
	_ = near.CloseWrite()
	back.Wait()
}

// pass gives each request of one channel to another, with its answer.
func pass(requests <-chan *ssh.Request, to ssh.Channel) {
	for request := range requests {
		ok, err := to.SendRequest(request.Type, request.WantReply, request.Payload)
		if request.WantReply {
			_ = request.Reply(ok && err == nil, nil)
		}
	}
}

// About answers ssh -O conninfo and ssh -O channels.
func (l *lender) About(what string) (string, bool) {
	switch what {
	case "connection":
		return l.connection(), true
	case "channels":
		return fmt.Sprintf("The connection of gmux has %d uses by ssh\r\n", l.c.Lent()), true
	}
	return "info request type not supported", false
}

func (l *lender) connection() string {
	here, _ := os.Hostname()
	var out strings.Builder
	say := func(format string, args ...any) { fmt.Fprintf(&out, format+"\r\n", args...) }
	say("Connection information for %s pid %d", here, os.Getpid())
	say("  versions %s -> %s", l.c.client.ClientVersion(), l.c.client.ServerVersion())
	if l.c.wire.RemoteAddr() != nil && ipOf(l.c.wire.RemoteAddr()) != "" {
		say("  tcp %s -> %s", l.c.wire.LocalAddr(), l.c.wire.RemoteAddr())
	}
	say("  duration %s", time.Since(l.since).Round(time.Second))
	if with, ok := l.c.client.Conn.(ssh.AlgorithmsConnMetadata); ok {
		algorithms := with.Algorithms()
		say("  kexalgorithm %s", algorithms.KeyExchange)
		say("  hostkeyalgorithm %s", algorithms.HostKey)
		say("  cipher %s", both(algorithms.Read.Cipher, algorithms.Write.Cipher))
		say("  mac %s", both(implicit(algorithms.Read.MAC), implicit(algorithms.Write.MAC)))
		say("  compression %s", both(algorithms.Read.Compression(), algorithms.Write.Compression()))
	}
	if with, ok := l.c.client.Conn.(ssh.CompressionStatsConnMetadata); ok {
		if s := with.CompressionStats(); s.ReadPlain+s.WrittenPlain > 0 {
			say("    compressed %d/%d in, %d/%d out", s.Read, s.ReadPlain, s.Written, s.WrittenPlain)
		}
	}
	return out.String()
}

// both names the algorithms of the directions, one time when they are the same.
func both(in, out string) string {
	if in == out {
		return in
	}
	return in + " in, " + out + " out"
}

func implicit(mac string) string { return cmp.Or(mac, "<implicit>") }
