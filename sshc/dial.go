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
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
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
	client *ssh.Client
	conf   *sshconf.Config
	// wire is the connection under it, and heard when the host last sent something on it.
	wire  net.Conn
	heard *atomic.Int64
	done  chan struct{}
	// through is the jump host that carries the connection. It ends with it.
	through *Conn
	agent   string
}

// Dial connects to the host of a config and signs in. The end of ctx ends a try, and no connection that is up.
func Dial(ctx context.Context, conf *sshconf.Config, o Options) (*Conn, error) {
	if err := follows(conf); err != nil {
		return nil, err
	}
	for _, keyword := range []string{"compression", "ipqos", "channeltimeout"} {
		if conf.Yes(keyword) || len(conf.List(keyword)) > 0 {
			o.logf("%s: gmux's own ssh does without the %s of the ssh config", conf.Name, keyword)
		}
	}
	jump, err := conf.Jump()
	if err != nil {
		return nil, failed(Program, "%w", err)
	}
	var through *Conn
	if jump != nil {
		if through, err = Dial(ctx, jump, o); err != nil {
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

// follows refuses a config with a setting this client does not have.
func follows(conf *sshconf.Config) *Error {
	for _, keyword := range []string{
		"bindinterface", "casignaturealgorithms", "knownhostscommand", "pkcs11provider", "rekeylimit", "revokedhostkeys",
	} {
		if conf.Set(keyword) {
			return failed(Program, "the ssh config sets %s", keyword)
		}
	}
	for _, keyword := range []string{"hostbasedauthentication", "proxyusefdpass"} {
		if conf.Yes(keyword) {
			return failed(Program, "the ssh config sets %s", keyword)
		}
	}
	if conf.Yes("permitlocalcommand") && conf.Set("localcommand") {
		return failed(Program, "the ssh config has a LocalCommand")
	}
	if how := strings.ToLower(conf.Value("verifyhostkeydns")); how != "" && how != "no" && how != "false" {
		return failed(Program, "the ssh config sets VerifyHostKeyDNS")
	}
	if how := strings.ToLower(conf.Value("tunnel")); how != "" && how != "no" && how != "false" {
		return failed(Program, "the ssh config sets Tunnel")
	}
	if conf.Yes("forwardx11") && os.Getenv("DISPLAY") != "" {
		return failed(Program, "the ssh config forwards X11")
	}
	return nil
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
	wire := &counted{Conn: raw, heard: heard}
	stop := context.AfterFunc(ctx, func() { wire.Close() })

	s := &signIn{ctx: ctx, conf: conf, o: o}
	defer s.close()
	config, err := s.config()
	if err != nil {
		wire.Close()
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
	inner, channels, requests, err := ssh.NewClientConn(wire, s.address, config)
	if err != nil {
		wire.Close()
		if s.why != nil {
			return nil, s.why
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, failed(Auth, "%s@%s: %w", conf.User, conf.HostName, err)
		}
		return nil, timedOut(err)
	}
	if !stop() {
		wire.Close()
		return nil, timedOut(context.Cause(ctx))
	}
	c := &Conn{
		client: ssh.NewClient(inner, channels, requests), conf: conf, wire: wire, heard: heard,
		done: make(chan struct{}), through: through,
	}
	if c.agent, err = forwardedAgent(conf); err != nil {
		c.client.Close()
		return nil, failed(Program, "ForwardAgent: %w", err)
	}
	c.forwardAgent()
	if o.Alive == 0 {
		every, _ := duration(conf.Value("serveraliveinterval"))
		misses, _ := strconv.Atoi(conf.Value("serveralivecountmax"))
		o.Alive = every * time.Duration(misses+1)
	}
	go c.watch(o.Alive)
	return c, nil
}

// duration reads a time as ssh writes one: seconds, or numbers with a unit.
func duration(text string) (time.Duration, error) {
	if seconds, err := strconv.Atoi(text); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second, nil
	}
	return time.ParseDuration(strings.ToLower(text))
}

// reach opens the connection under ssh: over a jump host, through a proxy command, or straight to the host.
func reach(ctx context.Context, conf *sshconf.Config, o Options, through *Conn) (net.Conn, error) {
	network := "tcp"
	switch strings.ToLower(conf.Value("addressfamily")) {
	case "inet":
		network = "tcp4"
	case "inet6":
		network = "tcp6"
	}
	address := net.JoinHostPort(conf.HostName, strconv.Itoa(conf.Port))
	if through != nil {
		return through.client.DialContext(ctx, "tcp", address)
	}
	if conf.Set("proxycommand") {
		return proxied(conf, o)
	}
	dialer := &net.Dialer{}
	if bind := conf.Value("bindaddress"); bind != "" {
		local, err := net.ResolveTCPAddr(network, net.JoinHostPort(bind, "0"))
		if err != nil {
			return nil, err
		}
		dialer.LocalAddr = local
	}
	tries, err := strconv.Atoi(conf.Value("connectionattempts"))
	if err != nil {
		return nil, failed(Program, "ConnectionAttempts: %w", err)
	}
	for {
		conn, err := dialName(ctx, dialer, network, conf.HostName, strconv.Itoa(conf.Port))
		if err == nil {
			return conn, nil
		}
		if tries--; tries <= 0 {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(time.Second):
		}
	}
}

// proxied runs the ProxyCommand of a config and speaks through its input and
// output. The config names a program here, so this is started.
func proxied(conf *sshconf.Config, o Options) (net.Conn, error) {
	line, err := conf.Command("proxycommand")
	if err != nil {
		return nil, failed(Program, "ProxyCommand: %w", err)
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer inR.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		inW.Close()
		return nil, err
	}
	defer outW.Close()
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell, "-c", "exec "+line)
	cmd.Stdin, cmd.Stdout = inR, outW
	if o.Console != nil {
		cmd.Stderr = o.Console
	}
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := pty.Begin(cmd); err != nil {
		inW.Close()
		outR.Close()
		return nil, err
	}
	gone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(gone)
	}()
	return &piped{Reader: outR, WriteCloser: inW, out: outR, pid: cmd.Process.Pid, gone: gone, to: conf.HostName}, nil
}

// proxyGrace is how long a proxy command has to end by itself and say why.
const proxyGrace = 200 * time.Millisecond

// piped is the connection through a proxy command.
type piped struct {
	io.Reader
	io.WriteCloser
	out  *os.File
	pid  int
	gone chan struct{}
	to   string
	once sync.Once
}

func (p *piped) Close() error {
	p.once.Do(func() {
		p.WriteCloser.Close()
		select {
		case <-p.gone:
		case <-time.After(proxyGrace):
			// The program is not reaped before gone closes, so its group is still its own.
			_ = syscall.Kill(-p.pid, syscall.SIGTERM)
		}
		p.out.Close()
	})
	return nil
}

func (p *piped) LocalAddr() net.Addr              { return named("proxy command") }
func (p *piped) RemoteAddr() net.Addr             { return named(net.JoinHostPort(p.to, "0")) }
func (p *piped) SetDeadline(time.Time) error      { return os.ErrNoDeadline }
func (p *piped) SetReadDeadline(time.Time) error  { return os.ErrNoDeadline }
func (p *piped) SetWriteDeadline(time.Time) error { return os.ErrNoDeadline }

// named is the address of an end that has only a name.
type named string

func (n named) Network() string { return "proxy" }
func (n named) String() string  { return string(n) }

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
