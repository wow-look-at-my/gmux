// lend.go lets each ssh of the user run on this connection, as on the control master that its config asks for.

package sshc

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/forward"
	"github.com/wow-look-at-my/go-tmux/internal/sshmux"
	"github.com/wow-look-at-my/go-tmux/pty"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

// lender is the control master of a connection.
type lender struct {
	c      *Conn
	server *sshmux.Server
	// asks is set for a config where the user allows each use.
	asks  bool
	logf  func(format string, args ...any)
	since time.Time

	mu       sync.Mutex
	forwards *forward.Forwards
	// own are the forwards of the config, which stay when the lender ends.
	own   bool
	count int
}

// lend listens at the ControlPath of the config, where the config has a ControlMaster.
func (c *Conn) lend() error {
	how := strings.ToLower(c.conf.Value("controlmaster"))
	switch how {
	case "", "no", "false":
		return errors.New("the ssh config has no ControlMaster for it")
	}
	at := c.conf.Value("controlpath")
	if at == "" || strings.EqualFold(at, "none") {
		return errors.New("the ssh config has no ControlPath for it")
	}
	path, err := c.conf.Path(at)
	if err != nil {
		return fmt.Errorf("ControlPath: %w", err)
	}
	l := &lender{c: c, since: time.Now(), asks: strings.Contains(how, "ask"), logf: func(format string, args ...any) {
		c.logf(c.conf.Name+": "+format, args...)
	}}
	if l.forwards = c.forwards; l.forwards != nil {
		l.own = true
	}
	if l.server, err = sshmux.Serve(path, l); err != nil {
		return err
	}
	c.lent.Store(l)
	select {
	case <-c.done:
		// The connection ended meanwhile.
		l.server.Close()
		l.end()
	default:
	}
	return nil
}

// Lent is how many uses of this connection an ssh of the user has.
func (c *Conn) Lent() int {
	l := c.lent.Load()
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	count := l.count
	if l.forwards != nil && !l.own {
		count += len(l.forwards.Bound())
	}
	return count
}

// Lends reports whether this connection is a control master. After an ssh -O stop it is one until the last use ends.
func (c *Conn) Lends() bool {
	l := c.lent.Load()
	return l != nil && (l.server.Listens() || c.Lent() > 0)
}

// allow asks the user, where the config wants that. The program that ssh has for it asks.
func (l *lender) allow(format string, args ...any) error {
	if !l.asks {
		return nil
	}
	program := cmp.Or(os.Getenv("SSH_ASKPASS"), "/usr/X11R6/bin/ssh-askpass")
	cmd := exec.Command(program, fmt.Sprintf(format, args...))
	cmd.Env = append(os.Environ(), "SSH_ASKPASS_PROMPT=confirm")
	out, err := pty.Output(cmd)
	if answer := strings.TrimSpace(string(out)); err != nil || answer != "" && !strings.EqualFold(answer, "yes") {
		return sshmux.ErrDenied
	}
	return nil
}

// use counts one use until its end.
func (l *lender) use(s *Session) *Session {
	l.mu.Lock()
	l.count++
	l.mu.Unlock()
	go func() {
		select {
		case <-s.ended:
		case <-s.closed:
		}
		l.mu.Lock()
		l.count--
		l.mu.Unlock()
	}()
	return s
}

func (l *lender) Session(asked sshmux.Asked) (sshmux.Lent, error) {
	if err := l.allow("Allow shared connection to %s? ", l.c.conf.HostName); err != nil {
		return nil, err
	}
	set, err := l.c.conf.Environment()
	if err != nil {
		return nil, err
	}
	want := wanted{line: asked.Line, agent: asked.Agent, x11: asked.X11, variables: append(asked.Environment, set...)}
	switch {
	case asked.Subsystem:
		want.kind = "subsystem"
	case asked.Line == "":
		want.kind = "shell"
	default:
		want.kind = "exec"
	}
	in, err := newWakeable(asked.Files[0])
	if err != nil {
		return nil, err
	}
	var stdin io.Reader = in
	var s *Session
	if asked.Terminal {
		want.on = &Terminal{Name: asked.Name}
		want.on.Cols, want.on.Rows = sizeOf(asked.Files[0])
		if asked.Escape >= 0 {
			stdin = &escapes{in: in, mark: byte(asked.Escape), start: true, leave: func() { go s.Close() }}
		}
	}
	started := make(chan struct{})
	s, err = l.c.start(want, &after{started, stdin}, asked.Files[1], asked.Files[2])
	if err != nil {
		in.wake()
		return nil, err
	}
	close(started)
	if asked.Terminal {
		go s.follow(asked.Files[0])
	}
	return &lentSession{l.use(s), in}, nil
}

// after is a reader that waits for the start of its session.
type after struct {
	started <-chan struct{}
	in      io.Reader
}

func (a *after) Read(b []byte) (int, error) {
	<-a.started
	return a.in.Read(b)
}

// lentSession leaves the terminal of the ssh alone once it is over.
type lentSession struct {
	*Session
	in *wakeable
}

func (s *lentSession) Wait() int {
	status := s.Session.Wait()
	s.in.wake()
	return status
}

func (s *lentSession) Close() {
	s.Session.Close()
	s.in.wake()
}

func sizeOf(terminal *os.File) (cols, rows int) {
	cols, rows = 80, 24
	if raw, err := terminal.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) {
			if size, err := unix.IoctlGetWinsize(int(fd), unix.TIOCGWINSZ); err == nil && size.Col > 0 && size.Row > 0 {
				cols, rows = int(size.Col), int(size.Row)
			}
		})
	}
	return cols, rows
}

// follow tells the host each new size of a terminal. An ssh passes the signal of its terminal on to its master.
func (s *Session) follow(terminal *os.File) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGWINCH)
	defer signal.Stop(signals)
	for {
		select {
		case <-signals:
			_ = s.Resize(sizeOf(terminal))
		case <-s.ended:
			return
		case <-s.closed:
			return
		}
	}
}

func (l *lender) Connect(to sshmux.Place, in, out *os.File) (sshmux.Lent, error) {
	kind, name := "direct-tcpip", fmt.Sprintf("[%s]:%d", to.Host, to.Port)
	payload := ssh.Marshal(struct {
		Host   string
		Port   uint32
		Origin string
		From   uint32
	}{to.Host, uint32(to.Port), "127.0.0.1", 65535})
	if to.Path != "" {
		kind, name = "direct-streamlocal@openssh.com", "path "+to.Path
		payload = ssh.Marshal(struct {
			Path     string
			Reserved string
			Unused   uint32
		}{to.Path, "", 0})
	}
	if err := l.allow("Allow forward to %s? ", name); err != nil {
		return nil, err
	}
	channel, requests, err := l.c.client.OpenChannel(kind, payload)
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(requests)
	near, err := newWakeable(in)
	if err != nil {
		channel.Close()
		return nil, err
	}
	s := &Session{hang: func() { channel.Close() }, ended: make(chan struct{}), closed: make(chan struct{})}
	go func() {
		_, _ = io.Copy(channel, near)
		_ = channel.CloseWrite()
	}()
	go func() {
		_, _ = io.Copy(&gate{s, out}, channel)
		channel.Close()
		close(s.ended)
	}()
	return &lentSession{l.use(s), near}, nil
}

// rule is a forward in the words of the config.
func rule(kind uint32, listen, target sshmux.Place) forward.Rule {
	r := forward.Rule{
		ListenHost: listen.Host, ListenPort: listen.Port, ListenPath: listen.Path, Host: target.Host, Port: target.Port, Path: target.Path,
	}
	switch {
	case kind == sshmux.Local:
		r.Kind = forward.Local
	case kind == sshmux.Dynamic:
		r.Kind, r.Host = forward.Dynamic, ""
	case target.Path == "" && target.Port == 0:
		r.Kind, r.Host = forward.RemoteDynamic, ""
	default:
		r.Kind = forward.Remote
	}
	return r
}

func (l *lender) Forward(kind uint32, listen, target sshmux.Place) (int, error) {
	r := rule(kind, listen, target)
	if err := l.allow("Open %s on %s? ", r.Target(), l.c.conf.HostName); err != nil {
		return 0, err
	}
	l.mu.Lock()
	if l.forwards == nil {
		var err error
		if l.forwards, err = forward.Open(l.c.client, l.c.conf, nil, forward.Options{Logf: l.logf}); err != nil {
			l.mu.Unlock()
			return 0, err
		}
	}
	forwards := l.forwards
	l.mu.Unlock()
	bound, err := forwards.Add(r)
	return bound.ListenPort, err
}

func (l *lender) Cancel(kind uint32, listen, target sshmux.Place) error {
	l.mu.Lock()
	forwards := l.forwards
	l.mu.Unlock()
	if forwards == nil {
		return forward.ErrNotOpen
	}
	return forwards.Cancel(rule(kind, listen, target))
}

// Exit ends what this connection lends. The connection is of gmux, and stays.
func (l *lender) Exit() error {
	if err := l.allow("Terminate shared connection to %s? ", l.c.conf.HostName); err != nil {
		return err
	}
	l.end()
	return nil
}

func (l *lender) end() {
	l.c.lent.CompareAndSwap(l, nil)
	l.mu.Lock()
	forwards := l.forwards
	l.mu.Unlock()
	if forwards != nil && !l.own {
		forwards.Close()
	}
}

// wakeable reads a file that an ssh reads too, such as its terminal. A read
// that waits ends with wake.
type wakeable struct {
	file      *os.File
	quit, end *os.File
	wake      func()
}

func newWakeable(file *os.File) (*wakeable, error) {
	quit, end, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	w := &wakeable{file: file, quit: quit, end: end}
	w.wake = sync.OnceFunc(func() { end.Close() })
	return w, nil
}

func (w *wakeable) Read(b []byte) (int, error) {
	raw, err := w.file.SyscallConn()
	if err != nil {
		return 0, err
	}
	n := 0
	var failed error
	err = raw.Control(func(fd uintptr) {
		waits := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}, {Fd: int32(w.quit.Fd()), Events: unix.POLLIN}}
		for {
			if _, failed = unix.Poll(waits, -1); failed == nil {
				if waits[1].Revents != 0 {
					failed = io.EOF
					return
				}
				n, failed = unix.Read(int(fd), b)
			}
			if !errors.Is(failed, unix.EINTR) && !errors.Is(failed, unix.EAGAIN) {
				return
			}
		}
	})
	switch err = errors.Join(err, failed); {
	case failed == io.EOF:
		return 0, io.EOF
	case err != nil:
		return 0, err
	case n == 0:
		return 0, io.EOF
	}
	return n, nil
}

// escapes takes the commands to ssh itself out of the input: at the start of a line, the mark. A dot ends the
// session, and marks are one.
type escapes struct {
	in            io.Reader
	mark          byte
	start, marked bool
	leave         func()
}

func (e *escapes) Read(b []byte) (int, error) {
	if len(b) < 2 {
		return 0, io.ErrShortBuffer
	}
	raw := make([]byte, len(b)/2)
	for {
		n, err := e.in.Read(raw)
		out := b[:0]
		for _, c := range raw[:n] {
			switch {
			case e.marked:
				e.marked = false
				if c == '.' {
					e.leave()
					return len(out), io.EOF
				}
				if c != e.mark {
					out = append(out, e.mark)
				}
			case e.start && c == e.mark:
				e.marked = true
				continue
			}
			out = append(out, c)
			e.start = c == '\r' || c == '\n'
		}
		if len(out) > 0 || err != nil {
			return len(out), err
		}
	}
}
