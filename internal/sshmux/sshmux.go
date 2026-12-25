// Package sshmux runs sessions on a control master of OpenSSH, over the master's socket. A session then starts no ssh
// on this machine. OpenSSH's PROTOCOL.mux has the protocol.
//
// The master is an ssh that read the user's config. It decides what of a session's environment and of its
// forwards the config lets through, so a session offers all of them.
package sshmux

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
)

// The messages of the protocol. No session here uses the proxy mode. A master of OpenSSH ends, with every session on it. This
// happens when a client of that mode leaves while the host has not opened one of its channels.
const (
	hello       = 0x00000001
	newSession  = 0x10000002
	aliveCheck  = 0x10000004
	openForward = 0x10000006
	done        = 0x80000001
	remotePort  = 0x80000007
	denied      = 0x80000002
	failure     = 0x80000003
	exited      = 0x80000004
	alive       = 0x80000005
	opened      = 0x80000006

	version = 4
	// noEscape is the escape character of a session with none.
	noEscape = 0xffffffff
	// packetMax is the longest packet either side sends.
	packetMax = 256 << 10
	// envMax leaves the rest of a packet to the command.
	envMax = 128 << 10
	// request is the number of the request of a connection.
	request = 1
)

// Lost is the status of a session whose master gave none, as ssh reports it.
const Lost = 255

// ErrRefused is the error of a master that opened no session.
var ErrRefused = errors.New("the control master opened no session")

// ErrGone is the error of a socket that no master listens on.
var ErrGone = errors.New("no control master is there")

// Command is what a session runs.
type Command struct {
	// Line is for the shell of the host.
	Line string
	// Terminal is the name of the terminal that the command gets on the host. Empty is no terminal.
	Terminal string
	// Files are the input, the output and the error. The master takes copies of them.
	Files [3]*os.File
}

// Session is one session on a control master.
type Session struct {
	conn *net.UnixConn
	once sync.Once
	// master is the process of the master, or zero for a session with no terminal.
	master int
}

// Runs reports whether a master listens on a socket. A master that gives no answer before ctx is done runs.
func Runs(ctx context.Context, socket string) bool {
	s, release, err := greet(ctx, socket)
	if err != nil {
		return ctx.Err() != nil
	}
	release()
	s.Close()
	return true
}

// Start opens a session on the master of a socket. The end of ctx ends a try, and no session that is open. The
// caller closes its own copies of the files.
func Start(ctx context.Context, socket string, c Command) (*Session, error) {
	s, release, err := greet(ctx, socket)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := s.open(c); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// greet connects to a master and reads its greeting. The connection ends when ctx does, until the caller calls
// release.
func greet(ctx context.Context, socket string) (s *Session, release func() bool, err error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrGone, err)
	}
	s = &Session{conn: conn.(*net.UnixConn)}
	release = context.AfterFunc(ctx, s.Close)
	kind, body, err := s.read()
	if err == nil && (kind != hello || len(body) < 4 || binary.BigEndian.Uint32(body) != version) {
		err = errors.New("the control master speaks another protocol")
	}
	if err != nil {
		release()
		s.Close()
		return nil, nil, err
	}
	return s, release, nil
}

func (s *Session) open(c Command) error {
	if err := s.send(hello, words(version)); err != nil {
		return err
	}
	name, onTerminal := os.Getenv("TERM"), uint32(0)
	if c.Terminal != "" {
		name, onTerminal = c.Terminal, 1
		if err := s.findMaster(); err != nil {
			return err
		}
	}
	body := text(words(request), "")
	// X11 and the agent are forwarded when the user's config says so. No subsystem.
	body = append(body, words(onTerminal, 1, 1, 0, noEscape)...)
	body = text(text(body, name), c.Line)
	for _, entry := range os.Environ() {
		if len(body)+len(entry) < envMax+len(c.Line) {
			body = text(body, entry)
		}
	}
	if err := s.send(newSession, body); err != nil {
		return err
	}
	for _, file := range c.Files {
		if err := s.pass(file); err != nil {
			return err
		}
	}
	kind, answer, err := s.read()
	switch {
	case err != nil:
		return err
	case kind == opened:
		return nil
	case (kind == denied || kind == failure) && len(answer) >= 8:
		return fmt.Errorf("%w: %s", ErrRefused, answer[8:])
	}
	return fmt.Errorf("the control master answered with message %#x", kind)
}

// findMaster asks for the process of the master.
func (s *Session) findMaster() error {
	if err := s.send(aliveCheck, words(request)); err != nil {
		return err
	}
	kind, answer, err := s.read()
	if err != nil {
		return err
	}
	if kind != alive || len(answer) < 8 {
		return fmt.Errorf("the control master answered with message %#x", kind)
	}
	s.master = int(binary.BigEndian.Uint32(answer[4:]))
	return nil
}

// Resized has the master read the size of the session's terminal again. It takes the signal of a terminal that
// changed, as from an ssh that shares it.
func (s *Session) Resized() error {
	if s.master <= 1 {
		return errors.New("the session has no terminal")
	}
	return syscall.Kill(s.master, syscall.SIGWINCH)
}

// Wait returns the exit status of the session's command once the session is over.
func (s *Session) Wait() int {
	status := Lost
	for {
		kind, body, err := s.read()
		if err != nil {
			s.Close()
			return status
		}
		// The master closes the connection after this, once all output is written.
		if kind == exited && len(body) >= 8 {
			status = int(binary.BigEndian.Uint32(body[4:]))
		}
	}
}

// Close ends the session, if it still runs. The master stays.
func (s *Session) Close() { s.once.Do(func() { s.conn.Close() }) }

func (s *Session) send(kind uint32, body []byte) error {
	packet := append(words(uint32(4+len(body)), kind), body...)
	_, err := s.conn.Write(packet)
	return err
}

func (s *Session) read() (kind uint32, body []byte, err error) {
	var size [4]byte
	if _, err := io.ReadFull(s.conn, size[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(size[:])
	if length < 4 || length > packetMax {
		return 0, nil, fmt.Errorf("a packet of %d bytes from the control master", length)
	}
	packet := make([]byte, length)
	if _, err := io.ReadFull(s.conn, packet); err != nil {
		return 0, nil, err
	}
	return binary.BigEndian.Uint32(packet), packet[4:], nil
}

// pass gives the master a file. The master reads one byte for each.
func (s *Session) pass(file *os.File) error {
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var sent error
	err = raw.Control(func(fd uintptr) {
		_, _, sent = s.conn.WriteMsgUnix([]byte{0}, syscall.UnixRights(int(fd)), nil)
	})
	return errors.Join(err, sent)
}

func words(values ...uint32) []byte {
	var out []byte
	for _, value := range values {
		out = binary.BigEndian.AppendUint32(out, value)
	}
	return out
}

func text(body []byte, value string) []byte {
	return append(binary.BigEndian.AppendUint32(body, uint32(len(value))), value...)
}
