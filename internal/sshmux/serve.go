// serve.go is a control master: it takes the requests of ssh over a socket.

package sshmux

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// These messages go to a master only.
const (
	terminate     = 0x10000005
	closeForward  = 0x10000007
	stdioForward  = 0x10000008
	stopListening = 0x10000009
	proxyMode     = 0x1000000f
	information   = 0x20000001
	proxied       = 0x8000000f
	informed      = 0x90000001
)

// greetWait bounds how long an ssh takes for its greeting.
const greetWait = 10 * time.Second

// ErrDenied is the error of a request that the user does not allow.
var ErrDenied = errors.New("Permission denied")

// ErrTaken is the error of a socket that another master has.
var ErrTaken = errors.New("another control master has the socket")

// Asked is the session that an ssh asks for.
type Asked struct {
	// Line is empty for a login shell. For a subsystem it is the name.
	Line      string
	Subsystem bool
	// Terminal is set when the command gets a terminal, of the name in Name.
	Terminal   bool
	Name       string
	X11, Agent bool
	Escape     int
	// Environment are the variables that the config of the ssh sends.
	Environment []string
	// Files are the input, the output and the error of the ssh.
	Files [3]*os.File
}

// Lent is one thing that runs for an ssh.
type Lent interface {
	Wait() int
	Close()
}

// Lender does what the requests ask for.
type Lender interface {
	Session(Asked) (Lent, error)
	// Connect joins files to a place that the host reaches.
	Connect(to Place, in, out *os.File) (Lent, error)
	// Forward opens a forward. port is the one the host picked for a remote forward that names none.
	Forward(kind uint32, listen, target Place) (port int, err error)
	Cancel(kind uint32, listen, target Place) error
	// Proxy serves an ssh that speaks the protocol of the channels itself, until it leaves.
	Proxy(conn net.Conn)
	// Allow asks the user about the use of that mode.
	Allow() error
	// About says what a master knows: connection or channels.
	About(what string) (text string, ok bool)
	// Exit is the wish of the user that the master ends.
	Exit() error
}

// Server is a control master that listens.
type Server struct {
	path     string
	file     fs.FileInfo
	listener *net.UnixListener
	lender   Lender
	stop     func()

	mu    sync.Mutex
	conns map[*Session]bool
	over  bool
	quiet bool
}

// Serve listens on a path. It takes the place of a socket that nothing listens on. Any other file stays.
func Serve(path string, lender Lender) (*Server, error) {
	if info, err := os.Lstat(path); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), greetWait)
		defer cancel()
		if info.Mode()&fs.ModeSocket == 0 || Runs(ctx, path) {
			return nil, ErrTaken
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	// The socket gets its name only once it listens and is closed to others.
	early := path + "." + strconv.FormatInt(time.Now().UnixNano(), 36)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: early, Net: "unix"})
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	defer os.Remove(early)
	if err = os.Chmod(early, 0o600); err == nil {
		err = os.Link(early, path)
	}
	if err != nil {
		listener.Close()
		if errors.Is(err, fs.ErrExist) {
			err = ErrTaken
		}
		return nil, err
	}
	s := &Server{path: path, listener: listener, lender: lender, conns: map[*Session]bool{}}
	s.file, _ = os.Lstat(path)
	s.stop = sync.OnceFunc(s.leave)
	go s.accept()
	return s, nil
}

// leave ends the listener, and takes away the socket if it is still this.
func (s *Server) leave() {
	s.mu.Lock()
	s.quiet = true
	s.mu.Unlock()
	if now, err := os.Lstat(s.path); err == nil && s.file != nil && os.SameFile(now, s.file) {
		_ = os.Remove(s.path)
	}
	s.listener.Close()
}

// Listens reports whether the master takes one more ssh.
func (s *Server) Listens() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.quiet
}

// Close ends the master with all that runs on it.
func (s *Server) Close() {
	s.stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.over = true
	for conn := range s.conns {
		conn.Close()
	}
}

func (s *Server) accept() {
	for {
		conn, err := s.listener.AcceptUnix()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(time.Second)
			continue
		}
		one := &Session{conn: conn}
		s.mu.Lock()
		if s.over {
			conn.Close()
		}
		s.conns[one] = true
		s.mu.Unlock()
		go func() {
			defer func() {
				one.Close()
				s.mu.Lock()
				delete(s.conns, one)
				s.mu.Unlock()
			}()
			s.serve(one)
		}()
	}
}

// serve answers one ssh until it leaves.
func (s *Server) serve(conn *Session) {
	// The extension is for the information about the connection.
	if err := conn.send(hello, text(text(words(version), "info"), "0")); err != nil {
		return
	}
	_ = conn.conn.SetReadDeadline(time.Now().Add(greetWait))
	kind, body, err := conn.read()
	if err != nil || kind != hello || len(body) < 4 || binary.BigEndian.Uint32(body) != version {
		return
	}
	_ = conn.conn.SetReadDeadline(time.Time{})
	for {
		kind, body, err := conn.read()
		if err != nil {
			return
		}
		ask := &reader{body: body}
		id := ask.word()
		if ask.failed {
			return
		}
		answer := func(err error) error {
			switch {
			case err == nil:
				return conn.send(done, words(id))
			case errors.Is(err, ErrDenied):
				return conn.send(denied, text(words(id), err.Error()))
			}
			return conn.send(failure, text(words(id), err.Error()))
		}
		switch kind {
		case aliveCheck:
			err = conn.send(alive, words(id, uint32(os.Getpid())))
		case newSession:
			s.session(conn, id, ask, answer)
			return
		case stdioForward:
			s.stdio(conn, id, ask, answer)
			return
		case openForward:
			err = s.forward(conn, id, ask, answer)
		case closeForward:
			kind, listen, target := ask.word(), ask.place(), ask.place()
			if ask.failed {
				return
			}
			err = answer(s.lender.Cancel(kind, listen, target))
		case proxyMode:
			if err := s.lender.Allow(); err != nil {
				_ = answer(err)
				return
			}
			if conn.send(proxied, words(id)) == nil {
				s.lender.Proxy(conn.conn)
			}
			return
		case information:
			said, ok := s.lender.About(ask.text())
			fine := uint32(0)
			if ok {
				fine = 1
			}
			err = conn.send(informed, text(words(id, fine), said))
		case stopListening:
			s.stop()
			err = answer(nil)
		case terminate:
			refused := s.lender.Exit()
			if refused == nil {
				// The path is free before the ssh hears that it is.
				s.stop()
			}
			err = answer(refused)
			if refused == nil {
				s.Close()
			}
		default:
			err = answer(errors.New("unsupported request"))
		}
		if err != nil {
			return
		}
	}
}

func (s *Server) forward(conn *Session, id uint32, ask *reader, answer func(error) error) error {
	kind, listen, target := ask.word(), ask.place(), ask.place()
	if ask.failed || kind < Local || kind > Dynamic {
		return answer(errors.New("invalid forwarding"))
	}
	port, err := s.lender.Forward(kind, listen, target)
	if err == nil && kind == Remote && listen.Path == "" && listen.Port == 0 {
		return conn.send(remotePort, words(id, uint32(port)))
	}
	return answer(err)
}

func (s *Server) session(conn *Session, id uint32, ask *reader, answer func(error) error) {
	_ = ask.text()
	asked := Asked{Terminal: ask.word() != 0, X11: ask.word() != 0, Agent: ask.word() != 0, Subsystem: ask.word() != 0}
	asked.Escape = -1
	if character := ask.word(); character != noEscape {
		asked.Escape = int(character)
	}
	asked.Name, asked.Line = ask.text(), ask.text()
	for len(ask.body) > 0 && !ask.failed {
		asked.Environment = append(asked.Environment, ask.text())
	}
	if ask.failed {
		return
	}
	files, err := conn.take(len(asked.Files))
	defer closeAll(files)
	if err != nil {
		_ = answer(err)
		return
	}
	copy(asked.Files[:], files)
	lent, err := s.lender.Session(asked)
	if status, ok := conn.follow(id, lent, err, answer); ok {
		_ = conn.send(exited, words(lentID, uint32(status)))
	}
}

func (s *Server) stdio(conn *Session, id uint32, ask *reader, answer func(error) error) {
	_ = ask.text()
	to := ask.place()
	if ask.failed {
		return
	}
	files, err := conn.take(2)
	defer closeAll(files)
	if err != nil {
		_ = answer(err)
		return
	}
	lent, err := s.lender.Connect(to, files[0], files[1])
	// An ssh -W takes no word at the end.
	conn.follow(id, lent, err, answer)
}

// lentID is the number of the thing that a connection runs.
const lentID = 1

// follow tells an ssh of what runs for it, and waits for the status. An ssh that leaves ends it.
func (s *Session) follow(id uint32, lent Lent, err error, answer func(error) error) (status int, ok bool) {
	if err != nil {
		_ = answer(err)
		return 0, false
	}
	defer lent.Close()
	if s.send(opened, words(id, lentID)) != nil {
		return 0, false
	}
	go func() {
		for {
			if _, _, err := s.read(); err != nil {
				lent.Close()
				return
			}
		}
	}()
	return lent.Wait(), true
}

// take receives files. One byte comes with each.
func (s *Session) take(count int) (files []*os.File, err error) {
	for range count {
		mark, control := make([]byte, 1), make([]byte, syscall.CmsgSpace(4))
		_, n, _, _, err := s.conn.ReadMsgUnix(mark, control)
		if err != nil {
			return files, err
		}
		messages, err := syscall.ParseSocketControlMessage(control[:n])
		if err != nil || len(messages) != 1 {
			return files, errors.New("did not receive file descriptors")
		}
		numbers, err := syscall.ParseUnixRights(&messages[0])
		if err != nil || len(numbers) != 1 {
			return files, errors.New("did not receive file descriptors")
		}
		syscall.CloseOnExec(numbers[0])
		files = append(files, os.NewFile(uintptr(numbers[0]), fmt.Sprintf("file %d of an ssh", len(files))))
	}
	return files, nil
}

func closeAll(files []*os.File) {
	for _, file := range files {
		file.Close()
	}
}

// reader takes a request apart. failed is set once the request is too short.
type reader struct {
	body   []byte
	failed bool
}

func (r *reader) word() uint32 {
	if len(r.body) < 4 {
		r.failed, r.body = true, nil
		return 0
	}
	word := binary.BigEndian.Uint32(r.body)
	r.body = r.body[4:]
	return word
}

func (r *reader) text() string {
	size := r.word()
	if uint64(size) > uint64(len(r.body)) {
		r.failed, r.body = true, nil
		return ""
	}
	text := string(r.body[:size])
	r.body = r.body[size:]
	return text
}

func (r *reader) place() Place {
	name, port := r.text(), r.word()
	switch {
	case port == socketPort:
		return Place{Path: name}
	case port > 0xffff:
		r.failed = true
	}
	return Place{Host: name, Port: int(port)}
}
