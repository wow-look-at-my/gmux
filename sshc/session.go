// session.go runs commands on a connection.

package sshc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// lost is the status of a command that ended with its connection, as ssh reports it.
const lost = 255

// ErrFull is the answer of a host that opens no more sessions on a connection.
var ErrFull = errors.New("the host opens no more sessions on this connection")

// Session is a command that runs on a host.
type Session struct {
	channel ssh.Channel
	ended   chan struct{}
	status  int
	once    sync.Once
	closed  atomic.Bool
}

// Terminal is the terminal a command gets on the host.
type Terminal struct {
	Name       string
	Cols, Rows int
}

func (c *Conn) forwardAgent() {
	if c.agent != "" {
		if err := agent.ForwardToRemote(c.client, c.agent); err != nil {
			c.agent = ""
		}
	}
}

// Start runs a line of the host's shell. The session reads stdin until it ends, and writes to stdout and stderr.
// With no terminal it closes none of them.
func (c *Conn) Start(line string, stdin io.Reader, stdout, stderr io.Writer, on *Terminal) (*Session, error) {
	channel, requests, err := c.client.OpenChannel("session", nil)
	if err != nil {
		var refused *ssh.OpenChannelError
		if errors.As(err, &refused) {
			return nil, fmt.Errorf("%w: %s", ErrFull, refused.Message)
		}
		return nil, err
	}
	s := &Session{channel: channel, ended: make(chan struct{}), status: lost}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		for request := range requests {
			if request.Type == "exit-status" {
				var said struct{ Status uint32 }
				if ssh.Unmarshal(request.Payload, &said) == nil {
					s.status = int(said.Status)
				}
			}
			if request.WantReply {
				_ = request.Reply(false, nil)
			}
		}
	}()
	if err := c.prepare(channel, line, on); err != nil {
		channel.Close()
		return nil, err
	}
	go func() {
		_, _ = io.Copy(channel, stdin)
		_ = channel.CloseWrite()
	}()
	var copies sync.WaitGroup
	copies.Go(func() { _, _ = io.Copy(stdout, channel) })
	copies.Go(func() { _, _ = io.Copy(stderr, channel.Stderr()) })
	go func() {
		copies.Wait()
		<-exited
		channel.Close()
		close(s.ended)
	}()
	return s, nil
}

func (c *Conn) prepare(channel ssh.Channel, line string, on *Terminal) error {
	if c.agent != "" {
		if _, err := channel.SendRequest("auth-agent-req@openssh.com", false, nil); err != nil {
			return err
		}
	}
	if on != nil {
		request := struct {
			Name                   string
			Cols, Rows             uint32
			PixelsWide, PixelsHigh uint32
			Modes                  string
		}{Name: on.Name, Cols: uint32(on.Cols), Rows: uint32(on.Rows), Modes: "\x00"}
		if ok, err := channel.SendRequest("pty-req", true, ssh.Marshal(request)); err != nil || !ok {
			return errors.Join(errors.New("the host gives no terminal"), err)
		}
	}
	for _, entry := range environment(c.conf) {
		name, value, _ := strings.Cut(entry, "=")
		if _, err := channel.SendRequest("env", false, ssh.Marshal(struct{ Name, Value string }{name, value})); err != nil {
			return err
		}
	}
	ok, err := channel.SendRequest("exec", true, ssh.Marshal(struct{ Line string }{line}))
	if err == nil && !ok {
		err = errors.New("the host does not run the command")
	}
	return err
}

// environment is what the config gives the commands on the host: variables of this process, and its own.
func environment(conf *sshconf.Config) []string {
	var out []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		for _, pattern := range conf.List("sendenv") {
			if sshconf.MatchPattern(name, pattern) {
				out = append(out, entry)
				break
			}
		}
	}
	return append(out, conf.List("setenv")...)
}

// Wait returns the status of the command once it is over and all it wrote is out.
func (s *Session) Wait() int {
	<-s.ended
	if s.closed.Load() {
		return lost
	}
	return s.status
}

// Close ends the session. A command that still runs then has no status.
func (s *Session) Close() {
	s.once.Do(func() {
		select {
		case <-s.ended:
		default:
			s.closed.Store(true)
		}
		s.channel.Close()
	})
}

// Resize tells the terminal of the command its size.
func (s *Session) Resize(cols, rows int) error {
	size := struct{ Cols, Rows, PixelsWide, PixelsHigh uint32 }{Cols: uint32(cols), Rows: uint32(rows)}
	_, err := s.channel.SendRequest("window-change", false, ssh.Marshal(size))
	return err
}
