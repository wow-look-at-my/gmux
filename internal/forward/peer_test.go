package forward

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	// The server half stays this package, whatever carries the client.
	host "golang.org/x/crypto/ssh"
)

// peer is an ssh server in the test, for what a real one does not do on command.
type peer struct {
	conn host.Conn
	// opens are the channels the client opens, and requests what it asks of the connection.
	opens    <-chan host.NewChannel
	requests <-chan *host.Request
}

// peers joins a client to a server in the test.
func peers(t *testing.T) (*clientHalf, *peer) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := host.NewSignerFromKey(key)
	require.NoError(t, err)
	config := &host.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	made := make(chan *peer, 1)
	go func() {
		defer close(made)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		if c, opens, requests, err := host.NewServerConn(conn, config); err == nil {
			made <- &peer{c, opens, requests}
		}
	}()
	conn := reach(t, "tcp", listener.Addr().String())
	client := clientOn(t, conn, "me")
	server := <-made
	require.NotNil(t, server)
	return client, server
}

// tcpOpen is the payload of a channel of a remote forward.
func tcpOpen(address string, port uint32) []byte {
	return host.Marshal(struct {
		Host   string
		Port   uint32
		Origin string
		From   uint32
	}{address, port, "127.0.0.1", 1})
}

// answerAll grants every request of the client.
func (p *peer) answerAll() {
	for request := range p.requests {
		if request.WantReply {
			_ = request.Reply(true, nil)
		}
	}
}

func TestAChannelNobodyAskedForIsRefused(t *testing.T) {
	client, server := peers(t)
	go server.answerAll()
	conf := resolve(t, "RemoteForward 9000 localhost:1", "RemoteForward /tmp/r.sock localhost:1")
	rules, err := Rules(conf)
	require.NoError(t, err)
	log := &said{}
	f, err := Open(client, conf, rules, log.options())
	require.NoError(t, err)
	defer f.Close()
	for _, one := range []struct {
		kind    string
		payload []byte
		reason  host.RejectionReason
	}{
		{"forwarded-tcpip", tcpOpen("localhost", 9001), host.Prohibited},
		{"forwarded-tcpip", tcpOpen("elsewhere", 9000), host.Prohibited},
		{"forwarded-tcpip", []byte("junk"), host.Prohibited},
		{"forwarded-tcpip", tcpOpen("localhost", 9000), host.ConnectionFailed},
		{"forwarded-streamlocal@openssh.com", host.Marshal(struct{ Path, More string }{"/tmp/x.sock", ""}), host.Prohibited},
		{"x11", host.Marshal(struct {
			Origin string
			From   uint32
		}{"127.0.0.1", 1}), host.UnknownChannelType},
	} {
		_, _, err := server.conn.OpenChannel(one.kind, one.payload)
		var refusal *host.OpenChannelError
		if assert.ErrorAs(t, err, &refusal, one.kind) {
			assert.Equal(t, one.reason, refusal.Reason, one.kind)
		}
	}
	assert.Contains(t, log.text(), "nobody asked for: localhost port 9001")
}

func TestAChannelThatComesAfterCloseIsRefused(t *testing.T) {
	client, server := peers(t)
	go server.answerAll()
	conf := resolve(t, "RemoteForward 9000 localhost:1")
	rules, err := Rules(conf)
	require.NoError(t, err)
	f, err := Open(client, conf, rules, Options{})
	require.NoError(t, err)
	f.Close()
	// A channel with no answer waits until the connection is over.
	late := time.AfterFunc(patience, func() { client.Close() })
	defer late.Stop()
	_, _, err = server.conn.OpenChannel("forwarded-tcpip", tcpOpen("localhost", 9000))
	var refusal *host.OpenChannelError
	require.ErrorAs(t, err, &refusal, "a channel that comes after Close gets an answer")
	assert.Equal(t, host.Prohibited, refusal.Reason)
}

func TestAPortTheHostDoesNotNameIsAFailure(t *testing.T) {
	client, server := peers(t)
	go server.answerAll()
	conf := resolve(t, "RemoteForward 0 localhost:1")
	log := &said{}
	f, err := Open(client, conf, []Rule{{Kind: Remote, Host: "localhost", Port: 1}}, log.options())
	require.NoError(t, err)
	defer f.Close()
	assert.Empty(t, f.Bound())
	assert.Contains(t, log.text(), "gave no port")
}

func TestCloseDoesNotWaitForAHostThatIsSilent(t *testing.T) {
	t.Serial("the silent host leaves work behind until its connection ends, and then the process must have none")
	client, server := peers(t)
	granted := make(chan struct{})
	go func() {
		first := <-server.requests
		_ = first.Reply(true, nil)
		close(granted)
	}()
	conf := resolve(t, "RemoteForward 9000 localhost:1")
	rules, err := Rules(conf)
	require.NoError(t, err)
	f, err := Open(client, conf, rules, Options{})
	require.NoError(t, err)
	<-granted
	began := time.Now()
	f.Close()
	assert.Less(t, time.Since(began), closeWait+patience/2)
	require.NoError(t, client.Close())
	noneStays(t)
}
