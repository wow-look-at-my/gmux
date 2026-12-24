package wire

import (
	"crypto"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// peer is a host that speaks the protocol packet by packet, so that a test can say what no real host says.
type peer struct {
	*transport
	signer Signer
	init   kexInitMsg
	// reply answers the first message of a key exchange. Nil is curve25519.
	reply func(p *peer, x *kexRun, packet []byte) (*kexResult, error)
	// guess goes after the kexInit, as a host does that guesses the method.
	guess []byte

	clientVersion []byte
	sessionID     []byte
	clientInit    kexInitMsg
	algs          *NegotiatedAlgorithms
	exchanges     int
	// held are packets that came while a key exchange began.
	held [][]byte
}

func newSigner(t *testing.T) Signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	return signer
}

// newPeer returns the address of a host that runs serve on its first connection. The test fails when serve does.
func newPeer(t *testing.T, change func(*peer), serve func(p *peer) error) (address string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	done := make(chan error, 1)
	p := &peer{signer: newSigner(t), init: kexInitMsg{
		KexAlgos:                []string{KeyExchangeCurve25519, kexStrictServer},
		ServerHostKeyAlgos:      []string{ssh.KeyAlgoED25519},
		CiphersClientServer:     []string{CipherAES128GCM},
		CiphersServerClient:     []string{CipherAES128GCM},
		MACsClientServer:        []string{HMACSHA256},
		MACsServerClient:        []string{HMACSHA256},
		CompressionClientServer: []string{CompressionNone},
		CompressionServerClient: []string{CompressionNone},
	}}
	if change != nil {
		change(p)
	}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		p.transport = newTransport(conn, rand.Reader)
		p.reader.dir, p.writer.dir = clientKeys, serverKeys
		done <- serve(p)
	}()
	t.Cleanup(func() {
		listener.Close()
		select {
		case err := <-done:
			require.NoError(t, err, "the host of the test failed")
		case <-time.After(10 * time.Second):
			require.Fail(t, "the host of the test did not end")
		}
	})
	return listener.Addr().String()
}

const peerVersion = "SSH-2.0-peer"

// send sends a message, or a packet as it is.
func (p *peer) send(msg any) error {
	if packet, ok := msg.([]byte); ok {
		return p.writePacket(slices.Clone(packet))
	}
	return p.writePacket(ssh.Marshal(msg))
}

func (p *peer) receive(msg any) error {
	packet, err := p.readPacket()
	if err != nil {
		return err
	}
	return ssh.Unmarshal(packet, msg)
}

// swapVersions sends the version line and reads the client's.
func (p *peer) swapVersions() (err error) {
	if _, err := io.WriteString(p.Closer.(net.Conn), peerVersion+"\r\n"); err != nil {
		return err
	}
	p.clientVersion, err = readVersion(p.bufReader)
	return err
}

// start does the first key exchange.
func (p *peer) start() error {
	if err := p.swapVersions(); err != nil {
		return err
	}
	return p.exchangeKeys(nil)
}

// exchangeKeys does a key exchange. The packet is the client's kexInit, or nil when it did not come yet.
func (p *peer) exchangeKeys(packet []byte) error {
	mine := ssh.Marshal(&p.init)
	if err := p.writePacket(slices.Clone(mine)); err != nil {
		return err
	}
	if p.guess != nil && p.exchanges == 0 {
		if err := p.writePacket(slices.Clone(p.guess)); err != nil {
			return err
		}
	}
	// Data can come before the client's kexInit. It waits for serve.
	for packet == nil || packet[0] != msgKexInit {
		var err error
		if packet, err = p.readPacket(); err != nil {
			return err
		}
		if packet[0] != msgKexInit {
			p.held = append(p.held, packet)
		}
	}
	p.clientInit = kexInitMsg{}
	if err := ssh.Unmarshal(packet, &p.clientInit); err != nil {
		return err
	}
	algs, err := findAgreedAlgorithms(&p.clientInit, &p.init)
	if err != nil {
		return err
	}
	if p.exchanges == 0 && slices.Contains(p.init.KexAlgos, kexStrictServer) {
		if err := p.setStrictMode(); err != nil {
			return err
		}
	}
	x := &kexRun{conn: p.transport, rand: rand.Reader, groupBits: algs.groupBits(), magics: &handshakeMagics{
		clientVersion: p.clientVersion, serverVersion: []byte(peerVersion), clientKexInit: packet, serverKexInit: mine,
	}}
	first, err := p.readPacket()
	if err != nil {
		return err
	}
	reply := p.reply
	if reply == nil {
		reply = replyCurve25519
	}
	result, err := reply(p, x, first)
	if err != nil {
		return err
	}
	if p.exchanges == 0 {
		p.sessionID = result.H
	}
	result.SessionID = p.sessionID
	algs.Read, algs.Write = algs.Write, algs.Read
	p.algs = algs
	if err := p.prepareKeyChange(algs, result); err != nil {
		return err
	}
	if err := p.writePacket([]byte{msgNewKeys}); err != nil {
		return err
	}
	if packet, err = p.readPacket(); err != nil {
		return err
	}
	if packet[0] != msgNewKeys {
		return unexpectedMessageError(msgNewKeys, packet[0])
	}
	p.setInitialKEXDone()
	p.exchanges++
	return nil
}

// sign makes the last message of a key exchange.
func (p *peer) sign(x *kexRun, hash crypto.Hash, group, theirs, mine, secret []byte, number byte) (*kexResult, error) {
	blob := p.signer.PublicKey().Marshal()
	h := x.exchangeHash(hash, blob, group, theirs, mine, secret)
	sig, err := p.signer.Sign(rand.Reader, h)
	if err != nil {
		return nil, err
	}
	err = x.send(number, &kexReplyMsg{blob, mine, ssh.Marshal(sig)})
	return &kexResult{H: h, K: secret, Hash: hash}, err
}

func replyCurve25519(p *peer, x *kexRun, packet []byte) (*kexResult, error) {
	var msg kexShareMsg
	if err := ssh.Unmarshal(packet, &msg); err != nil {
		return nil, err
	}
	half, err := startCurve(ecdh.X25519())(rand.Reader)
	if err != nil {
		return nil, err
	}
	secret, err := half.agree(msg.Share)
	if err != nil {
		return nil, err
	}
	return p.sign(x, crypto.SHA256, nil, msg.Share, half.public, secret, msgKexReply)
}

// welcome does the first key exchange and refuses the method none, with the methods the host takes.
func (p *peer) welcome(methods ...string) error {
	if err := p.start(); err != nil {
		return err
	}
	var service serviceRequestMsg
	if err := p.receive(&service); err != nil {
		return err
	}
	if err := p.send(&serviceAcceptMsg{service.Service}); err != nil {
		return err
	}
	var none userAuthRequestMsg
	if err := p.receive(&none); err != nil {
		return err
	}
	if none.Method != "none" || none.Service != serviceSSH || none.User != "me" {
		return fmt.Errorf("the first request is %+v", none)
	}
	if len(methods) == 0 {
		return p.success()
	}
	return p.send(&userAuthFailureMsg{Methods: methods})
}

// request reads a request of a method and what comes after the name.
func (p *peer) request(method string, payload any) (userAuthRequestMsg, error) {
	var msg userAuthRequestMsg
	if err := p.receive(&msg); err != nil {
		return msg, err
	}
	if msg.Method != method {
		return msg, fmt.Errorf("got a request of %q, not of %q", msg.Method, method)
	}
	if payload == nil {
		return msg, nil
	}
	return msg, ssh.Unmarshal(msg.Payload, payload)
}

// success lets the client in.
func (p *peer) success() error {
	if err := p.writePacket([]byte{msgUserAuthSuccess}); err != nil {
		return err
	}
	p.setSignedIn()
	return nil
}

// serve answers each global request with its own data until the client is gone. After one with the name rekey it
// exchanges keys.
func (p *peer) serve() error {
	for {
		var packet []byte
		var err error
		if len(p.held) > 0 {
			packet, p.held = p.held[0], p.held[1:]
		} else if packet, err = p.readPacket(); err != nil {
			// The client closes the connection when the test is over.
			return nil
		}
		switch packet[0] {
		case msgKexInit:
			err = p.exchangeKeys(packet)
		case msgGlobalRequest:
			var msg globalRequestMsg
			if err = ssh.Unmarshal(packet, &msg); err == nil && msg.WantReply {
				err = p.send(&globalRequestSuccessMsg{msg.Data})
			}
			if err == nil && msg.Type == "rekey" {
				err = p.exchangeKeys(nil)
			}
		default:
			err = fmt.Errorf("the client sent message %d", packet[0])
		}
		if err != nil {
			return err
		}
	}
}

// peerConfig signs in to a peer.
func peerConfig(auth ...AuthMethod) *ClientConfig {
	return &ClientConfig{
		User: "me", HostKeyCallback: InsecureIgnoreHostKey(), Auth: auth, Timeout: 10 * time.Second,
	}
}

func dialPeer(t *testing.T, address string, config *ClientConfig) *Client {
	t.Helper()
	client, err := Dial("tcp", address, config)
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() })
	return client
}

// ask sends data to a peer that serves, and compares the answer.
func ask(t *testing.T, client *Client, size int) {
	t.Helper()
	data := testData(size)
	ok, answer, err := client.SendRequest("echo", true, data)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, data, answer)
}

// failPeer dials a peer that is to be refused, and returns the error. The peer's own error does not count.
func failPeer(t *testing.T, config *ClientConfig, change func(*peer), serve func(p *peer) error) error {
	t.Helper()
	address := newPeer(t, change, func(p *peer) error {
		if err := serve(p); err != nil && !errors.Is(err, io.EOF) {
			t.Logf("the host ended with: %v", err)
		}
		return nil
	})
	client, err := Dial("tcp", address, config)
	if err == nil {
		defer client.Close()
		ended := make(chan error, 1)
		go func() { ended <- client.Wait() }()
		select {
		case err = <-ended:
		case <-time.After(10 * time.Second):
			require.Fail(t, "the connection still stands")
		}
	}
	require.Error(t, err)
	return err
}
