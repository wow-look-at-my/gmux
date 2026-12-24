// Package sshc is an ssh client that runs in this process and does what the user's OpenSSH config says.
//
// Dial gives an error of the kind Program for a host that needs something only the ssh program has.
package sshc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/forward"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/sshc/wire"
)

// Kind says what kind of thing kept a connection from coming up.
type Kind int

const (
	// Network is a host that is out of reach, or a connection that ended.
	Network Kind = iota + 1
	// Auth is a sign-in the host or this machine refused.
	Auth
	// Program is a config that only the ssh program can follow.
	Program
)

// Error is why a connection did not come up.
type Error struct {
	Kind Kind
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func failed(kind Kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Err: fmt.Errorf(format, args...)}
}

// Console is where a sign-in talks to the user.
type Console interface {
	io.Writer
	// Ask writes a prompt and waits for a line. The line of a hidden prompt does not show.
	Ask(ctx context.Context, prompt string, hidden bool) (string, error)
}

// Options say how one connection is made.
type Options struct {
	// Console asks the user. A sign-in with none asks nothing and fails instead.
	Console Console
	// NoTouch leaves out each key that waits for a touch.
	NoTouch bool
	// Wait bounds the time to a host that says nothing, and ProxyWait the same behind a proxy command.
	Wait, ProxyWait time.Duration
	// Alive is how long a connection lasts on which nothing comes from the host. Zero leaves that to the config.
	Alive time.Duration
	// Forwards opens the ports and the tunnel of the config. A second connection to a host leaves them to the first.
	Forwards bool
	// Logf writes a line for the log.
	Logf func(format string, args ...any)
}

func (o Options) logf(format string, args ...any) {
	if o.Logf != nil {
		o.Logf(format, args...)
	}
}

// Conn is a connection to a host that is signed in.
type Conn struct {
	client *wire.Client
	conf   *sshconf.Config
	// wire is the connection under it, and heard when the host last sent something on it.
	wire  net.Conn
	heard *atomic.Int64
	done  chan struct{}
	// through is the jump host that carries the connection. It ends with it.
	through *Conn
	agent   string
	// x11, forwards and tunnel are nil for a connection with none.
	x11      *forward.X11
	forwards *forward.Forwards
	tunnel   *forward.Tunnel
}

// Dial connects to the host of a config and signs in. The end of ctx ends a try, and no connection that is up.
func Dial(ctx context.Context, conf *sshconf.Config, o Options) (*Conn, error) {
	jump, err := conf.Jump(ctx)
	if err != nil {
		return nil, failed(Program, "%w", err)
	}
	var through *Conn
	if jump != nil {
		over := o
		over.Forwards = false
		if through, err = Dial(ctx, jump, over); err != nil {
			var why *Error
			if errors.As(err, &why) {
				return nil, failed(why.Kind, "the jump host %s: %w", jump.Name, why.Err)
			}
			return nil, err
		}
	}
	c, err := dialOn(ctx, conf, o, through)
	if err != nil && through != nil {
		through.Close()
	}
	return c, err
}

func dialOn(ctx context.Context, conf *sshconf.Config, o Options, through *Conn) (*Conn, error) {
	wait := o.Wait
	if conf.Set("proxycommand") {
		wait = o.ProxyWait
	}
	if text := conf.Value("connecttimeout"); text != "" && !strings.EqualFold(text, "none") {
		limit, err := duration(text)
		if err != nil {
			return nil, failed(Program, "ConnectTimeout: %w", err)
		}
		wait = limit
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	silent := make(chan struct{})
	var once sync.Once
	var late *time.Timer
	if wait > 0 {
		late = time.AfterFunc(wait, func() {
			once.Do(func() { close(silent) })
			cancel()
		})
		defer late.Stop()
	}
	timedOut := func(err error) *Error {
		select {
		case <-silent:
			return failed(Network, "%s gave no answer in %s", conf.HostName, wait)
		default:
			return failed(Network, "%w", err)
		}
	}
	raw, err := reach(ctx, conf, o, through)
	if err != nil {
		var why *Error
		if errors.As(err, &why) && why.Kind == Program {
			return nil, why
		}
		return nil, timedOut(err)
	}
	heard := &atomic.Int64{}
	heard.Store(int64(sinceStart()))
	under := &counted{Conn: raw, heard: heard}
	stop := context.AfterFunc(ctx, func() { under.Close() })

	s := &signIn{ctx: ctx, conf: conf, o: o, wire: raw}
	defer s.close()
	config, err := s.config()
	if err != nil {
		under.Close()
		return nil, err
	}
	check := config.HostKeyCallback
	config.HostKeyCallback = func(name string, remote net.Addr, key ssh.PublicKey) error {
		// The host answers. What comes next can wait for the user.
		if late != nil {
			late.Stop()
		}
		return check(name, remote, key)
	}
	inner, channels, requests, err := wire.NewClientConn(under, s.address, config)
	if err != nil {
		under.Close()
		if s.why != nil {
			return nil, s.why
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, failed(Auth, "%s@%s: %w", conf.User, conf.HostName, err)
		}
		return nil, timedOut(err)
	}
	if !stop() {
		under.Close()
		return nil, timedOut(context.Cause(ctx))
	}
	s.warnWeak(inner.Algorithms().KeyExchange)
	c := &Conn{conf: conf, wire: under, heard: heard, done: make(chan struct{}), through: through}
	rest, learned := c.learn(s.keys, inner, requests)
	c.client = wire.NewClient(inner, channels, rest)
	if s.keys.learns && s.keys.updates() == "ask" {
		select {
		case <-learned:
		case <-time.After(learnWait):
		}
	}
	if err := c.share(ctx, s); err != nil {
		c.client.Close()
		c.unshare()
		return nil, err
	}
	if o.Alive == 0 {
		every, _ := duration(conf.Value("serveraliveinterval"))
		misses, _ := strconv.Atoi(conf.Value("serveralivecountmax"))
		o.Alive = every * time.Duration(misses+1)
	}
	go c.watch(o.Alive)
	return c, nil
}

// duration reads a time as ssh writes one. None and an empty one are zero.
func duration(text string) (time.Duration, error) {
	if text == "" || strings.EqualFold(text, "none") {
		return 0, nil
	}
	seconds, err := sshconf.Seconds(text)
	return time.Duration(seconds) * time.Second, err
}

// counted notes when the other end last sent something.
type counted struct {
	net.Conn
	heard *atomic.Int64
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.heard.Store(int64(sinceStart()))
	}
	return n, err
}

var started = time.Now()

// sinceStart is a clock that a new wall time does not move.
func sinceStart() time.Duration { return time.Since(started) }

// watch asks the host for an answer from time to time, and ends the connection when none comes.
func (c *Conn) watch(limit time.Duration) {
	ended := make(chan struct{})
	go func() {
		_ = c.client.Wait()
		close(ended)
	}()
	defer close(c.done)
	defer func() {
		c.unshare()
		if c.through != nil {
			c.through.Close()
		}
	}()
	if limit <= 0 {
		<-ended
		return
	}
	ticker := time.NewTicker(limit / 5)
	defer ticker.Stop()
	asking := make(chan struct{}, 1)
	for {
		select {
		case <-ended:
			return
		case <-ticker.C:
		}
		if sinceStart()-time.Duration(c.heard.Load()) > limit {
			c.wire.Close()
			<-ended
			return
		}
		select {
		case asking <- struct{}{}:
			go func() {
				_, _, _ = c.client.SendRequest("keepalive@openssh.com", true, nil)
				<-asking
			}()
		default:
		}
	}
}

// Live reports whether the connection is up.
func (c *Conn) Live() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// Done is closed once the connection is over.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Close ends the connection and every session on it.
func (c *Conn) Close() { c.wire.Close() }

// assemble works out a list of algorithms from what the config writes and from the names this client has. A list
// starts with a sign when it changes the default.
func assemble(spec string, usual, all []string) ([]string, error) {
	if spec == "" {
		return usual, nil
	}
	sign := spec[0]
	if strings.IndexByte("+-^", sign) >= 0 {
		spec = spec[1:]
	}
	patterns := strings.Split(spec, ",")
	matches := func(name string) bool {
		return slices.ContainsFunc(patterns, func(pattern string) bool {
			ok, err := path.Match(pattern, name)
			return err == nil && ok
		})
	}
	var picked []string
	for _, pattern := range patterns {
		for _, name := range all {
			if ok, err := path.Match(pattern, name); err == nil && ok && !slices.Contains(picked, name) {
				picked = append(picked, name)
			}
		}
	}
	others := slices.DeleteFunc(slices.Clone(usual), matches)
	switch sign {
	case '-':
		picked = others
	case '+':
		picked = append(others, picked...)
	case '^':
		picked = append(picked, others...)
	}
	if len(picked) == 0 {
		return nil, fmt.Errorf("no algorithm of %q is known here", spec)
	}
	return picked, nil
}
