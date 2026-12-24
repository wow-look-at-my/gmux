// keyagent.go talks to the key agent of the user: its keys, the keys it gets, and the agent as a host sees it.

package sshc

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// agentSocket is the socket of the user's key agent, or empty for none.
func agentSocket(conf *sshconf.Config) (string, error) {
	return socketOf(conf, conf.Value("identityagent"))
}

func socketOf(conf *sshconf.Config, value string) (string, error) {
	switch {
	case value == "" || value == "SSH_AUTH_SOCK":
		return os.Getenv("SSH_AUTH_SOCK"), nil
	case strings.EqualFold(value, "none"):
		return "", nil
	case value[0] == '$' && !strings.HasPrefix(value, "${"):
		return os.Getenv(value[1:]), nil
	}
	return conf.Path(value)
}

// forwardedAgent is the socket of the agent the config lends to the host, or empty for none.
func forwardedAgent(conf *sshconf.Config) (string, error) {
	switch value := conf.Value("forwardagent"); strings.ToLower(value) {
	case "", "no", "false":
		return "", nil
	case "yes", "true":
		return agentSocket(conf)
	default:
		return socketOf(conf, value)
	}
}

// bind tells an agent which host its signatures are for. An agent with keys that are for some hosts only needs it.
func bind(socket net.Conn, conn ssh.ConnMetadata, forwarding bool) {
	on, ok := conn.(ssh.HandshakeMetadata)
	if !ok || on.HostKey() == nil {
		return
	}
	// An agent of an older release does not know the message, and that is no failure.
	_ = tellAgent(socket, append([]byte{agentExtension}, ssh.Marshal(struct {
		Name                    string
		Key, Session, Signature []byte
		Forwarding              bool
	}{"session-bind@openssh.com", on.HostKey().Marshal(), on.SessionID(), on.HostKeySignature(), forwarding})...))
}

// openAgent connects to the user's agent. The keyring stays nil for a user with none.
func (s *signIn) openAgent() {
	if s.keyring != nil {
		return
	}
	socket, err := agentSocket(s.conf)
	if err != nil || socket == "" {
		return
	}
	var dialer net.Dialer
	if s.socket, err = dialer.DialContext(s.ctx, "unix", socket); err != nil {
		s.socket = nil
		s.o.logf("%s: the key agent gives no answer: %v", s.conf.Name, err)
		return
	}
	// A key that waits for a touch holds the question open. The end of the try ends it.
	context.AfterFunc(s.ctx, s.close)
	if s.meta != nil {
		bind(s.socket, s.meta, false)
	}
	s.keyring = agent.NewClient(s.socket)
}

// agentKeys are the keys of the user's agent.
func (s *signIn) agentKeys() []ssh.Signer {
	s.openAgent()
	if s.keyring == nil {
		return nil
	}
	keys, err := s.keyring.Signers()
	if err != nil {
		s.o.logf("%s: the key agent lists no keys: %v", s.conf.Name, err)
		return nil
	}
	var out []ssh.Signer
	for _, signer := range keys {
		public, err := ssh.ParsePublicKey(signer.PublicKey().Marshal())
		with, ok := signer.(ssh.AlgorithmSigner)
		if err != nil || !ok {
			s.o.logf("%s: a key of the agent is of no use here: %s: %v", s.conf.Name, signer.PublicKey().Type(), err)
			continue
		}
		out = append(out, agentKey{with, public})
	}
	return out
}

// agentKey signs through the agent. The key that the library lists says neither its size nor what its certificate has.
type agentKey struct {
	ssh.AlgorithmSigner
	public ssh.PublicKey
}

func (k agentKey) PublicKey() ssh.PublicKey { return k.public }

type lending struct {
	adds, asks, confirms bool
	life                 time.Duration
}

func lends(conf *sshconf.Config) lending {
	words := conf.List("addkeystoagent")
	if len(words) == 0 {
		return lending{}
	}
	switch strings.ToLower(words[0]) {
	case "no", "false":
		return lending{}
	case "yes", "true":
		return lending{adds: true}
	case "ask":
		return lending{adds: true, asks: true}
	case "confirm":
		l := lending{adds: true, confirms: true}
		if len(words) > 1 {
			l.life, _ = duration(words[1])
		}
		return l
	}
	life, err := duration(words[0])
	return lending{adds: err == nil, life: life}
}

// lend gives a key that was opened to the agent, when the config says to. raw is the key, or the handle of a security
// key.
func (s *signIn) lend(raw any, public ssh.PublicKey, path string) {
	how := lends(s.conf)
	if !how.adds {
		return
	}
	socket, err := agentSocket(s.conf)
	if err != nil || socket == "" {
		return
	}
	// The sign-in has a connection of its own, on which an agent leaves out the keys that are not for this host.
	var dialer net.Dialer
	conn, err := dialer.DialContext(s.ctx, "unix", socket)
	if err != nil {
		s.o.logf("%s: the key agent gives no answer: %v", s.conf.Name, err)
		return
	}
	defer conn.Close()
	defer context.AfterFunc(s.ctx, func() { conn.Close() })()
	ring := agent.NewClient(conn)
	// An agent drops the limits of a key it has when it gets the key again.
	held, err := ring.List()
	if err != nil || slices.ContainsFunc(held, func(key *agent.Key) bool { return string(key.Blob) == string(public.Marshal()) }) {
		return
	}
	if how.asks {
		if !s.asks() {
			return
		}
		answer, err := s.ask(s.ctx, fmt.Sprintf("Add key %s (%s) to agent? (yes/no): ", path, public.Type()), false)
		if err != nil || !strings.EqualFold(strings.TrimSpace(answer), "yes") {
			return
		}
	}
	if handle, ok := raw.([]byte); ok {
		err = s.lendHandle(conn, handle, path, how)
	} else {
		err = ring.Add(agent.AddedKey{
			PrivateKey: raw, Comment: path, LifetimeSecs: uint32(how.life / time.Second), ConfirmBeforeUse: how.confirms,
		})
	}
	if err != nil {
		s.o.logf("%s: the key agent did not take %s: %v", s.conf.Name, path, err)
	}
}

// The numbers of the agent protocol that a security key needs.
const (
	agentAddConstrained = 25
	agentSuccess        = 6
	agentExtension      = 27
	// agentAnswerMax is the longest answer an agent gives, as ssh has it.
	agentAnswerMax     = 256 << 10
	constrainLifetime  = 1
	constrainConfirm   = 2
	constrainExtension = 255
)

// lendHandle gives the agent a security key. It needs the provider that reaches the key.
func (s *signIn) lendHandle(conn net.Conn, handle []byte, comment string, how lending) error {
	message := append([]byte{agentAddConstrained}, handle...)
	message = append(message, ssh.Marshal(struct{ Comment string }{comment})...)
	if how.life > 0 {
		message = binary.BigEndian.AppendUint32(append(message, constrainLifetime), uint32(how.life/time.Second))
	}
	if how.confirms {
		message = append(message, constrainConfirm)
	}
	message = append(message, constrainExtension)
	message = append(message, ssh.Marshal(struct{ Name, Provider string }{"sk-provider@openssh.com", securityProvider(s.conf)})...)
	return tellAgent(conn, message)
}

// tellAgent sends an agent one message on a socket nothing else reads, and waits for its answer.
func tellAgent(socket net.Conn, message []byte) error {
	packet := append(binary.BigEndian.AppendUint32(nil, uint32(len(message))), message...)
	if _, err := socket.Write(packet); err != nil {
		return err
	}
	var size [4]byte
	if _, err := io.ReadFull(socket, size[:]); err != nil {
		return err
	}
	length := binary.BigEndian.Uint32(size[:])
	if length == 0 || length > agentAnswerMax {
		return errors.New("the agent gives no answer that can be read")
	}
	answer := make([]byte, length)
	if _, err := io.ReadFull(socket, answer); err != nil {
		return err
	}
	if answer[0] != agentSuccess {
		return errors.New("the agent refused")
	}
	return nil
}

// serveAgent lends the user's agent to the host: each channel of the host is a connection to it.
func (c *Conn) serveAgent() {
	if c.agent == "" {
		return
	}
	// The first name is the one of OpenSSH, and the other is of RFC 9987.
	for _, name := range []string{"auth-agent@openssh.com", "agent-connect"} {
		channels := c.client.HandleChannelOpen(name)
		go func() {
			for request := range channels {
				go c.agentChannel(request)
			}
		}()
	}
}

func (c *Conn) agentChannel(request ssh.NewChannel) {
	socket, err := net.Dial("unix", c.agent)
	if err != nil {
		_ = request.Reject(ssh.ConnectionFailed, "the agent gives no answer")
		return
	}
	defer socket.Close()
	bind(socket, c.client.Conn, true)
	channel, requests, err := request.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	defer channel.Close()
	go func() {
		_, _ = io.Copy(socket, channel)
		_ = socket.(*net.UnixConn).CloseWrite()
	}()
	_, _ = io.Copy(channel, socket)
}
