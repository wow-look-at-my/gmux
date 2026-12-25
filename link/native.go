// native.go reaches an ssh host with the ssh client of this process. Its connections are shared: each link to the
// host and each one-shot command is a session on one.

package link

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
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

// Uses are what a host lets gmux use of its ssh config.
type Uses struct {
	// Forwards has one connection open the ports and the tunnel of the config.
	Forwards bool
	// Share runs everything on the connection of the control master of the config, while that master runs.
	Share bool
	// Lend has each ssh of the user run on a connection of gmux, where the config has a ControlMaster.
	Lend bool
}

// Native is gmux's own ssh to one host.
type Native struct {
	name, dest string
	args       []string
	persist    time.Duration
	Uses
	logf func(format string, args ...any)

	mu    sync.Mutex
	conns []*shared
	// program is why the ssh program is used for the host, until the time in until.
	program string
	until   time.Time
	// apart is why the last connection is not the one of the control master of the config.
	apart string
}

// shared is a connection with the number of its sessions.
type shared struct {
	*sshc.Conn
	users int
	// ports is set for the connection that holds the ports of the config.
	ports bool
	idle  *time.Timer
}

// NewNative makes the client of a host. command is the user's ssh command for it, and persist how long a
// connection outlives its last session. It is nil when the user named another program than ssh.
func NewNative(name string, command []string, dest string, uses Uses, persist time.Duration, logf func(string, ...any)) *Native {
	n := &Native{name: name, dest: dest, Uses: uses, persist: persist, logf: logf}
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
		switch {
		case c.users > 0:
		case c.Lent() > 0:
			// An ssh of the user is on the connection.
			c.idle.Reset(n.persist)
		case c.ports && slices.ContainsFunc(n.live(), func(other *shared) bool { return other.users > 0 }):
			// The ports stay open while anything of gmux uses the host.
			c.idle.Reset(n.persist)
		default:
			c.Close()
		}
	})
}

// lends reports whether the next connection is for each ssh of the user too. One at a time is.
func (n *Native) lends() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.Lend && !slices.ContainsFunc(n.live(), func(c *shared) bool { return c.Lends() })
}

// open makes a connection to the host and signs in. errProgram is for a host that needs the ssh program.
func (n *Native) open(ctx context.Context, console sshc.Console, noTouch, ports bool, alive time.Duration) (*sshc.Conn, error) {
	n.mu.Lock()
	program := n.program != "" && time.Now().Before(n.until)
	n.mu.Unlock()
	if program && !n.Share {
		return nil, errProgram
	}
	conf, err := sshconf.Resolve(ctx, n.args, n.dest)
	var conn *sshc.Conn
	o := sshc.Options{
		Console: console, NoTouch: noTouch, Wait: ConnectWait * time.Second, ProxyWait: ProxyWait * time.Second,
		Alive: alive, Forwards: ports, Lend: n.lends(), Logf: n.logf,
	}
	if err == nil && n.Share {
		if conn := n.share(ctx, conf, o); conn != nil {
			return conn, nil
		}
	}
	if program {
		return nil, errProgram
	}
	if err == nil {
		conn, err = sshc.Dial(ctx, conf, o)
		var why *sshc.Error
		if err != nil && (!errors.As(err, &why) || why.Kind != sshc.Program) {
			return nil, err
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
		return nil, errProgram
	}
	n.program = ""
	return conn, nil
}

// share gives the connection of the control master of the config, or nil when none carries gmux.
func (n *Native) share(ctx context.Context, conf *sshconf.Config, o sshc.Options) *sshc.Conn {
	conn, err := sshc.DialMaster(ctx, conf, o)
	said := ""
	if err != nil {
		said = err.Error()
	}
	n.mu.Lock()
	changed := n.apart != said
	n.apart = said
	n.mu.Unlock()
	if err != nil && changed && ctx.Err() == nil {
		n.logf("%s: gmux signs in for itself: %v", n.name, err)
	}
	return conn
}

// dial adds a connection to the ones that are shared.
func (n *Native) dial(ctx context.Context, console sshc.Console, noTouch bool) error {
	n.mu.Lock()
	ports := n.Forwards && !slices.ContainsFunc(n.live(), func(c *shared) bool { return c.ports })
	n.mu.Unlock()
	conn, err := n.open(ctx, console, noTouch, ports, aliveLimit)
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	c := &shared{Conn: conn, users: 1, ports: ports}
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

// nativeOnce runs one command as Once does, on a connection of gmux's own ssh. With sign it signs in when no
// connection takes the command.
func (t Transport) nativeOnce(ctx context.Context, remote []string, input string, sign bool) (string, error) {
	var stdout, stderr output
	begin := func() (*held, error) {
		return t.Native.session(remoteLine(remote), strings.NewReader(input), &stdout, &stderr)
	}
	s, err := begin()
	if err != nil && sign {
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
		s, err = begin()
	}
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

// output is what a command wrote. It is read while a last write can still be on its way.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *output) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.Write(b)
}

func (t *output) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.String()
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

// native starts the command of an attempt with gmux's own ssh. A connection that is up carries it. With none, or
// with one that takes no more sessions, the attempt signs in, unless it only rides. It gives no session and no
// error where another way reaches the host.
func (a *attempt) native(t Transport, line string, rides bool) (*proc, error) {
	if t.Native == nil {
		return nil, nil
	}
	if t.Native.Live() {
		if p, err := startNative(t.Native, line); err == nil {
			return p, nil
		}
	}
	if rides {
		return nil, nil
	}
	if err := a.signIn(t); err != nil {
		if errors.Is(err, errProgram) {
			return nil, nil
		}
		return nil, err
	}
	return startNative(t.Native, line)
}

// signIn connects an attempt to its host with gmux's own ssh. The questions go to the console.
func (a *attempt) signIn(t Transport) error {
	l := a.link
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	c := newAsker(func(b []byte) {
		l.console.write(b)
		l.wrote(a, b)
	}, l.console.write, cancel)
	l.mu.Lock()
	a.running = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		a.running = false
		l.mu.Unlock()
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-a.inSignal:
			}
			a.inMu.Lock()
			typed := a.in
			a.in = nil
			a.inMu.Unlock()
			c.input(typed)
		}
	}()
	// A sign-in that is silent may wait for a touch of a security key.
	note := time.AfterFunc(l.o.Patience, func() {
		if l.quiet(a) && ctx.Err() == nil {
			l.maySignIn(a)
		}
	})
	defer note.Stop()
	return t.Native.dial(ctx, c, t.noTouch)
}
