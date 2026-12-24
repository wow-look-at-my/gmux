// native.go reaches an ssh host with the ssh client of this process. Its connections are shared: each link to the
// host and each one-shot command is a session on one.

package link

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/sshc"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// programFor is how long the ssh program stands in for a host whose config only it can follow.
const programFor = time.Minute

// aliveLimit is how long a connection lasts on which nothing comes from its host.
const aliveLimit = AliveEvery * (AliveMisses + 1) * time.Second

// Native is gmux's own ssh to one host.
type Native struct {
	name, dest string
	args       []string
	persist    time.Duration
	logf       func(format string, args ...any)

	mu    sync.Mutex
	conns []*shared
	// program is why the ssh program is used for the host, until the time in until.
	program string
	until   time.Time
}

// shared is a connection with the number of its sessions.
type shared struct {
	*sshc.Conn
	users int
	idle  *time.Timer
}

// NewNative makes the client of a host. command is the user's ssh command for it, and persist how long a
// connection outlives its last session. It is nil when the user named another program than ssh.
func NewNative(name string, command []string, dest string, persist time.Duration, logf func(string, ...any)) *Native {
	n := &Native{name: name, dest: dest, persist: persist, logf: logf}
	if len(command) > 0 {
		if command[0] != "ssh" {
			return nil
		}
		n.args = command[1:]
	}
	return n
}

// errProgram says that the ssh program has to reach the host.
var errProgram = errors.New("the ssh program reaches this host")

// live are the connections that are up, the newest last. The caller holds the lock.
func (n *Native) live() []*shared {
	up := n.conns[:0]
	for _, c := range n.conns {
		if c.Live() {
			up = append(up, c)
		}
	}
	n.conns = up
	return up
}

// Live reports whether a connection to the host is up.
func (n *Native) Live() bool {
	if n == nil {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.live()) > 0
}

// held is a session, and the hold it has on its connection.
type held struct {
	*sshc.Session
	release func()
}

func (h *held) wait() int {
	status := h.Wait()
	h.release()
	return status
}

func (h *held) close() { h.Close() }

// session runs a line of the host's shell on a connection that is up.
func (n *Native) session(line string, stdin io.Reader, stdout, stderr io.Writer) (*held, error) {
	n.mu.Lock()
	up := append([]*shared(nil), n.live()...)
	for _, c := range up {
		c.users++
	}
	n.mu.Unlock()
	err := errors.New("no connection to the host is up")
	var got *held
	for i := len(up) - 1; i >= 0; i-- {
		c := up[i]
		if got == nil {
			var s *sshc.Session
			if s, err = c.Start(line, stdin, stdout, stderr, nil); err == nil {
				got = &held{Session: s, release: sync.OnceFunc(func() { n.release(c) })}
				continue
			}
		}
		n.release(c)
	}
	if got != nil {
		return got, nil
	}
	return nil, err
}

// release ends one use of a connection. A connection nobody uses for a time closes.
func (n *Native) release(c *shared) {
	n.mu.Lock()
	defer n.mu.Unlock()
	c.users--
	if c.users > 0 {
		return
	}
	if c.idle != nil {
		c.idle.Stop()
	}
	c.idle = time.AfterFunc(n.persist, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if c.users == 0 {
			c.Close()
		}
	})
}

// dial makes a connection to the host and signs in. errProgram is for a host that needs the ssh program.
func (n *Native) dial(ctx context.Context, console sshc.Console, noTouch bool) error {
	n.mu.Lock()
	program := n.program != "" && time.Now().Before(n.until)
	n.mu.Unlock()
	if program {
		return errProgram
	}
	conf, err := sshconf.Resolve(n.args, n.dest)
	var conn *sshc.Conn
	if err == nil {
		conn, err = sshc.Dial(ctx, conf, sshc.Options{
			Console: console, NoTouch: noTouch, Wait: ConnectWait * time.Second, ProxyWait: ProxyWait * time.Second,
			Alive: aliveLimit, Logf: n.logf,
		})
		var why *sshc.Error
		if err != nil && (!errors.As(err, &why) || why.Kind != sshc.Program) {
			return err
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if err != nil {
		if said := err.Error(); n.program != said {
			n.program = said
			n.logf("%s: the ssh program reaches it, not gmux's own ssh: %s", n.name, said)
		}
		n.until = time.Now().Add(programFor)
		return errProgram
	}
	n.program = ""
	c := &shared{Conn: conn, users: 1}
	n.conns = append(n.live(), c)
	// The caller opens its session at once, and until then nothing uses the connection.
	time.AfterFunc(time.Second, func() { n.release(c) })
	return nil
}

// nativeFailure is the class of a try of gmux's own ssh that failed, and its message.
func nativeFailure(err error) (Failure, string) {
	var why *sshc.Error
	if errors.As(err, &why) && why.Kind == sshc.Auth {
		return Auth, cut(err.Error())
	}
	return Network, cut(err.Error())
}

// nativeOnce runs one command as Once does, on a connection of gmux's own ssh.
func (t Transport) nativeOnce(ctx context.Context, remote []string, input string, sign bool) (string, error) {
	if sign {
		if err := t.Native.dial(ctx, nil, t.noTouch); err != nil {
			if errors.Is(err, errProgram) {
				return "", err
			}
			failure, message := nativeFailure(err)
			if ctx.Err() != nil {
				message = "no answer in time"
			}
			return "", &OnceError{Failure: failure, Status: -1, Message: message}
		}
	}
	var stdout, stderr bytes.Buffer
	s, err := t.Native.session(remoteLine(remote), strings.NewReader(input), &stdout, &stderr)
	if err != nil {
		return "", &OnceError{Failure: Network, Status: -1, Message: cut(err.Error())}
	}
	stop := context.AfterFunc(ctx, s.close)
	status := s.wait()
	stop()
	if status == 0 {
		return stdout.String(), nil
	}
	return stdout.String(), ended(ctx, status, strings.TrimSpace(stderr.String()))
}

// startNative runs a line of the host's shell in a session of gmux's own ssh.
func startNative(n *Native, line string) (*proc, error) {
	return wire(func(p *proc, stdin, stdout, console *os.File) error {
		s, err := n.session(line, stdin, stdout, console)
		if err != nil {
			return err
		}
		p.ride, p.kept = s, true
		return nil
	})
}

// signIn connects an attempt to its host with gmux's own ssh. The questions go to the console.
func (a *attempt) signIn(t Transport) error {
	l := a.link
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	c := &asker{a: a, typed: make(chan byte, 1<<10)}
	l.mu.Lock()
	a.running = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		a.running = false
		l.mu.Unlock()
	}()
	go c.listen(ctx, cancel)
	// A sign-in that is silent may wait for a touch of a security key.
	note := time.AfterFunc(l.o.Patience, func() {
		if l.quiet(a) && ctx.Err() == nil {
			l.maySignIn(a)
		}
	})
	defer note.Stop()
	return t.Native.dial(ctx, c, t.noTouch)
}

// asker is the console of a link as a sign-in uses it.
type asker struct {
	a     *attempt
	typed chan byte
}

// listen takes what the user types until the sign-in is over. Ctrl-C ends the sign-in.
func (c *asker) listen(ctx context.Context, interrupt func()) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.a.inSignal:
		}
		c.a.inMu.Lock()
		typed := c.a.in
		c.a.in = nil
		c.a.inMu.Unlock()
		for _, char := range typed {
			if char == ctrlC {
				interrupt()
				return
			}
			select {
			case c.typed <- char:
			default:
			}
		}
	}
}

func (c *asker) Write(b []byte) (int, error) {
	text := bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))
	c.a.link.console.write(text)
	c.a.link.wrote(c.a, text)
	return len(b), nil
}

// Ask is sshc.Console.
func (c *asker) Ask(ctx context.Context, prompt string, hidden bool) (string, error) {
	_, _ = io.WriteString(c, prompt)
	var line []byte
	for {
		select {
		case <-ctx.Done():
			return "", errors.New("the sign-in was stopped")
		case char := <-c.typed:
			switch {
			case char == '\r' || char == '\n':
				_, _ = io.WriteString(c, "\n")
				return string(line), nil
			case char == 0x7f || char == '\b':
				if len(line) == 0 {
					continue
				}
				line = trimRune(line)
				if !hidden {
					c.a.link.console.write([]byte("\b \b"))
				}
			case char < ' ':
			default:
				line = append(line, char)
				if !hidden {
					c.a.link.console.write([]byte{char})
				}
			}
		}
	}
}

// trimRune takes the last character off a line of UTF-8.
func trimRune(line []byte) []byte {
	end := len(line) - 1
	for end > 0 && line[end]&0xc0 == 0x80 {
		end--
	}
	return line[:end]
}
