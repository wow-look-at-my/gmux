// usermaster.go runs sessions on a connection that a control master of the user has.

package sshc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/internal/forward"
	"github.com/wow-look-at-my/go-tmux/internal/sshmux"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/sys/unix"
)

// ErrNoMaster says that no control master runs for a host.
var ErrNoMaster = errors.New("no control master of the ssh config is running")

// drainWait bounds the time that the outputs of a session on a master stay open once the session is over.
const drainWait = time.Second

// overMaster is the use of a control master. One session of it echoes what this side writes. That says whether the
// host still answers, and its end is the end of the master.
type overMaster struct {
	socket string
	// wait bounds the time a session has to open. Zero is no limit.
	wait time.Duration
	quit chan struct{}
	stop func()

	echo    *sshmux.Session
	in, out *os.File

	mu sync.Mutex
	// over is set once the use is.
	over     bool
	sessions set.Set[*Session]
}

// DialMaster gives a Conn on the connection that the master at the ControlPath of a config has. It starts no master,
// and its Close leaves the master as it is.
func DialMaster(ctx context.Context, conf *sshconf.Config, o Options) (*Conn, error) {
	at := conf.Value("controlpath")
	if at == "" || strings.EqualFold(at, "none") {
		return nil, ErrNoMaster
	}
	path, err := conf.Path(at)
	if err != nil {
		return nil, failed(Program, "ControlPath: %w", err)
	}
	m := &overMaster{socket: path, wait: o.Wait, quit: make(chan struct{})}
	m.stop = sync.OnceFunc(func() { close(m.quit) })
	if err := m.begin(ctx); err != nil {
		if errors.Is(err, sshmux.ErrGone) {
			return nil, ErrNoMaster
		}
		return nil, failed(Network, "the control master carries no session of gmux: %w", err)
	}
	c := &Conn{conf: conf, heard: &atomic.Int64{}, done: make(chan struct{}), logf: o.logf, master: m}
	c.heard.Store(int64(sinceStart()))
	go c.listen(o.Alive)
	if o.Forwards {
		if err := c.forwardOnMaster(ctx); err != nil {
			c.Close()
			return nil, failed(Network, "%w", err)
		}
	}
	return c, nil
}

// forwardOnMaster has the master open the ports of the config, as an ssh that shares it does. The ports stay with the
// master. A port that does not open is a line of the log, or an error with ExitOnForwardFailure.
func (c *Conn) forwardOnMaster(ctx context.Context) error {
	rules, err := forward.Rules(c.conf)
	if err != nil {
		return err
	}
	var failures []error
	for _, rule := range rules {
		kind, target := uint32(sshmux.Local), sshmux.Place{Host: rule.Host, Port: rule.Port, Path: rule.Path}
		switch rule.Kind {
		case forward.Dynamic:
			kind, target.Host = sshmux.Dynamic, "socks"
		case forward.Remote:
			kind = sshmux.Remote
		case forward.RemoteDynamic:
			kind, target.Host = sshmux.Remote, "socks"
		}
		limited, cancel := c.master.limited(ctx)
		port, err := sshmux.Forward(limited, c.master.socket, kind,
			sshmux.Place{Host: rule.ListenHost, Port: rule.ListenPort, Path: rule.ListenPath}, target)
		cancel()
		switch {
		case err != nil:
			err = fmt.Errorf("the forward of %s: %w", rule.Listens(), err)
			c.logf("%s: Warning: %v", c.conf.Name, err)
			failures = append(failures, err)
		case port > 0:
			c.logf("%s: Allocated port %d for remote forward to %s", c.conf.Name, port, rule.Target())
		}
	}
	if c.conf.Yes("exitonforwardfailure") {
		return errors.Join(failures...)
	}
	return nil
}

// limited is a context for one question to the master.
func (m *overMaster) limited(ctx context.Context) (context.Context, context.CancelFunc) {
	if m.wait > 0 {
		return context.WithTimeout(ctx, m.wait)
	}
	return context.WithCancel(ctx)
}

// begin starts the session that echoes, and waits for its first answer.
func (m *overMaster) begin(ctx context.Context) error {
	ctx, cancel := m.limited(ctx)
	defer cancel()
	theirs, in, err := os.Pipe()
	if err != nil {
		return err
	}
	defer theirs.Close()
	out, back, err := os.Pipe()
	if err != nil {
		in.Close()
		return err
	}
	defer back.Close()
	m.in, m.out = in, out
	m.echo, err = sshmux.Start(ctx, m.socket, sshmux.Command{Line: "exec cat", Files: [3]*os.File{theirs, back, back}})
	if err == nil {
		// The end of the session is an answer only while this process holds no copy.
		back.Close()
		stop := context.AfterFunc(ctx, func() { _ = out.SetReadDeadline(time.Now()) })
		if _, err = in.Write([]byte("\n")); err == nil {
			_, err = out.Read(make([]byte, 1))
		}
		if !stop() && err == nil {
			err = ctx.Err()
		}
	}
	if err == nil {
		return nil
	}
	m.end()
	if ctx.Err() != nil {
		return errors.New("no answer in time")
	}
	return err
}

func (m *overMaster) end() {
	if m.echo != nil {
		m.echo.Close()
	}
	m.in.Close()
	m.out.Close()
}

// listen asks the host for an echo from time to time, and ends the use of the master when none comes.
func (c *Conn) listen(limit time.Duration) {
	m := c.master
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for echo := make([]byte, 512); ; {
			if _, err := m.out.Read(echo); err != nil {
				return
			}
			c.heard.Store(int64(sinceStart()))
		}
	}()
	defer func() {
		m.end()
		<-ended
		m.mu.Lock()
		for s := range m.sessions.All() {
			s.hang()
		}
		m.over = true
		m.mu.Unlock()
		close(c.done)
	}()
	var tick <-chan time.Time
	if limit > 0 {
		ticker := time.NewTicker(limit / 5)
		defer ticker.Stop()
		tick = ticker.C
	}
	for {
		select {
		case <-ended:
			return
		case <-m.quit:
			return
		case <-tick:
		}
		if sinceStart()-time.Duration(c.heard.Load()) > limit {
			return
		}
		// The pipe has room for far more questions than fit in the limit, so this never waits.
		if _, err := m.in.Write([]byte("\n")); err != nil {
			return
		}
	}
}

// Mastered reports whether the connection is the one of a control master of the user.
func (c *Conn) Mastered() bool { return c.master != nil }

// add keeps a session for the end of the use. It is false when that is over.
func (m *overMaster) add(s *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.over {
		return false
	}
	m.sessions.Add(s)
	return true
}

func (m *overMaster) drop(s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions.Remove(s)
}

// startOnMaster is Start on a control master.
func (c *Conn) startOnMaster(line string, stdin io.Reader, stdout, stderr io.Writer, on *Terminal) (*Session, error) {
	ctx, cancel := c.master.limited(context.Background())
	defer cancel()
	e, err := newEnds(on)
	if err != nil {
		return nil, err
	}
	what := sshmux.Command{Line: line, Files: e.theirs}
	if on != nil {
		what.Terminal = on.Name
	}
	running, err := sshmux.Start(ctx, c.master.socket, what)
	if err == nil && on != nil {
		// The master has read the settings by now. The terminal of the host is the one that acts on what is typed.
		if err = raw(e.theirs[0]); err != nil {
			running.Close()
		}
	}
	e.leave()
	switch {
	case err == nil:
	case ctx.Err() != nil:
		e.close()
		c.Close()
		return nil, errors.New("the control master gave no answer in time")
	case errors.Is(err, sshmux.ErrRefused):
		e.close()
		return nil, fmt.Errorf("%w: %w", ErrFull, err)
	default:
		e.close()
		return nil, err
	}
	s := &Session{ended: make(chan struct{}), closed: make(chan struct{}), status: lost, hang: running.Close}
	s.resize = func(cols, rows int) error {
		if on == nil {
			return errors.New("the command has no terminal")
		}
		return errors.Join(pty.SetSize(e.in, cols, rows), running.Resized())
	}
	if !c.master.add(s) {
		running.Close()
	}
	go func() {
		_, _ = io.Copy(e.in, stdin)
		if on == nil {
			e.in.Close()
		}
	}()
	var copies sync.WaitGroup
	copies.Go(func() { _, _ = io.Copy(&gate{s, stdout}, e.out) })
	if e.said != nil {
		copies.Go(func() { _, _ = io.Copy(&gate{s, stderr}, e.said) })
	}
	go func() {
		s.status = running.Wait()
		c.master.drop(s)
		// The master holds the other ends, and one that hangs must not hold the caller.
		late := time.AfterFunc(drainWait, e.close)
		copies.Wait()
		late.Stop()
		e.close()
		close(s.ended)
	}()
	return s, nil
}

// ends are the files of a session. The master gets theirs.
type ends struct {
	in, out *os.File
	// said is the error of the command. A terminal has it in its output.
	said   *os.File
	theirs [3]*os.File
}

func newEnds(on *Terminal) (*ends, error) {
	if on != nil {
		here, there, err := pty.Open(on.Cols, on.Rows)
		if err != nil {
			return nil, err
		}
		return &ends{in: here, out: here, theirs: [3]*os.File{there, there, there}}, nil
	}
	e := &ends{}
	for i, mine := range []**os.File{&e.in, &e.out, &e.said} {
		read, write, err := os.Pipe()
		if err != nil {
			e.leave()
			e.close()
			return nil, err
		}
		if *mine, e.theirs[i] = read, write; i == 0 {
			*mine, e.theirs[i] = write, read
		}
	}
	return e, nil
}

// leave closes the copies of this process of what the master has.
func (e *ends) leave() { closeAll(e.theirs[:]...) }

func (e *ends) close() { closeAll(e.in, e.out, e.said) }

func closeAll(files ...*os.File) {
	for _, file := range files {
		if file != nil {
			file.Close()
		}
	}
}

// raw has a terminal pass on each byte as it is.
func raw(terminal *os.File) error {
	conn, err := terminal.SyscallConn()
	if err != nil {
		return err
	}
	var failure error
	err = conn.Control(func(fd uintptr) {
		var t *unix.Termios
		if t, failure = unix.IoctlGetTermios(int(fd), unix.TCGETS); failure != nil {
			return
		}
		t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
		t.Oflag &^= unix.OPOST
		t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
		t.Cflag = t.Cflag&^(unix.CSIZE|unix.PARENB) | unix.CS8
		t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
		failure = unix.IoctlSetTermios(int(fd), unix.TCSETS, t)
	})
	return errors.Join(err, failure)
}
