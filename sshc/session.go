// session.go runs commands on a connection.

package sshc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/wow-look-at-my/go-tmux/internal/forward"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
)

// lost is the status of a command that ended with its connection, as ssh reports it.
const lost = 255

// ErrFull is the answer of a host that opens no more sessions on a connection.
var ErrFull = errors.New("the host opens no more sessions on this connection")

// Session is a command that runs on a host.
type Session struct {
	// hang ends the session on the connection, and resize tells its terminal a size.
	hang   func()
	resize func(cols, rows int) error
	ended  chan struct{}
	status int
	once   sync.Once
	// closed is closed when this side ends the session. Nothing is written for it after that.
	closed chan struct{}
	out    sync.Mutex
}

// Terminal is the terminal a command gets on the host.
type Terminal struct {
	Name       string
	Cols, Rows int
}

// Start runs a line of the host's shell. The session reads stdin until it ends, and writes to stdout and stderr.
// With no terminal it closes none of them.
func (c *Conn) Start(line string, stdin io.Reader, stdout, stderr io.Writer, on *Terminal) (*Session, error) {
	if c.master != nil {
		return c.startOnMaster(line, stdin, stdout, stderr, on)
	}
	set, err := environment(c.conf)
	if err != nil {
		return nil, err
	}
	return c.start(wanted{"exec", line, on, true, true, set}, stdin, stdout, stderr)
}

// wanted is what a session asks the host for.
type wanted struct {
	// kind is exec, shell or subsystem, and line what it runs.
	kind, line string
	on         *Terminal
	agent, x11 bool
	variables  []string
}

func (c *Conn) start(want wanted, stdin io.Reader, stdout, stderr io.Writer) (*Session, error) {
	channel, requests, err := c.client.OpenChannel("session", nil)
	if err != nil {
		var refused *ssh.OpenChannelError
		if errors.As(err, &refused) {
			return nil, fmt.Errorf("%w: %s", ErrFull, refused.Message)
		}
		return nil, err
	}
	s := &Session{hang: func() { channel.Close() }, ended: make(chan struct{}), closed: make(chan struct{}), status: lost}
	s.resize = func(cols, rows int) error {
		size := struct{ Cols, Rows, PixelsWide, PixelsHigh uint32 }{Cols: uint32(cols), Rows: uint32(rows)}
		_, err := channel.SendRequest("window-change", false, ssh.Marshal(size))
		return err
	}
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
	if err := c.prepare(channel, want); err != nil {
		channel.Close()
		return nil, err
	}
	go func() {
		if every := pace(c.conf); want.on != nil && every > 0 && c.client.Ping(nil) == nil {
			paced(channel, stdin, every, func() error { return c.client.Ping([]byte("PING!")) })
		} else {
			_, _ = io.Copy(channel, stdin)
		}
		_ = channel.CloseWrite()
	}()
	var copies sync.WaitGroup
	copies.Go(func() { _, _ = io.Copy(&gate{s, stdout}, channel) })
	copies.Go(func() { _, _ = io.Copy(&gate{s, stderr}, channel.Stderr()) })
	go func() {
		copies.Wait()
		<-exited
		// A host can send the status before the end of the output. A connection that is lost in between lost output too.
		if with, ok := channel.(ssh.ChannelCloseMetadata); !ok || !with.ClosedByPeer() {
			s.status = lost
		}
		channel.Close()
		close(s.ended)
	}()
	return s, nil
}

func (c *Conn) prepare(channel ssh.Channel, want wanted) error {
	if c.agent != "" && want.agent {
		if _, err := channel.SendRequest(c.client.AgentForwardRequest(), false, nil); err != nil {
			return err
		}
	}
	if c.x11 != nil && want.x11 {
		err := c.x11.Request(channel)
		if errors.Is(err, forward.ErrRefused) {
			c.logf("%s: %v", c.conf.Name, err)
		} else if err != nil {
			return err
		}
	}
	if on := want.on; on != nil {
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
	for _, entry := range want.variables {
		name, value, _ := strings.Cut(entry, "=")
		if _, err := channel.SendRequest("env", false, ssh.Marshal(struct{ Name, Value string }{name, value})); err != nil {
			return err
		}
	}
	var line []byte
	if want.kind != "shell" {
		line = ssh.Marshal(struct{ Line string }{want.line})
	}
	ok, err := channel.SendRequest(want.kind, true, line)
	if err == nil && !ok {
		err = errors.New("the host does not run the command")
	}
	return err
}

// environment is what the config gives the commands on the host: variables of this process, and its own.
func environment(conf *sshconf.Config) ([]string, error) {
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
	set, err := conf.Environment()
	if err != nil {
		return nil, err
	}
	return append(out, set...), nil
}

// Wait returns the status of the command once it is over and all it wrote is out.
func (s *Session) Wait() int {
	select {
	case <-s.ended:
		return s.status
	case <-s.closed:
		return lost
	}
}

// Close ends the session. A command that still runs then has no status. The
// host can keep it running for a time.
func (s *Session) Close() {
	s.once.Do(func() {
		close(s.closed)
		s.hang()
	})
}

// gate is one output of a session. It drops what comes after a Close.
type gate struct {
	s  *Session
	to io.Writer
}

func (g *gate) Write(b []byte) (int, error) {
	g.s.out.Lock()
	defer g.s.out.Unlock()
	select {
	case <-g.s.closed:
		return len(b), nil
	default:
		return g.to.Write(b)
	}
}

// Resize tells the terminal of the command its size.
func (s *Session) Resize(cols, rows int) error { return s.resize(cols, rows) }
