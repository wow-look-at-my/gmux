// master.go runs sessions on a connection that a control master of the user has.

package sshc

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wow-look-at-my/go-tmux/sshc/wire"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// ErrNoMaster says that no control master runs for a host.
var ErrNoMaster = errors.New("no control master of the ssh config is running")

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
	var dialer net.Dialer
	raw, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, ErrNoMaster
	}
	heard := &atomic.Int64{}
	heard.Store(int64(sinceStart()))
	under := &counted{Conn: raw, heard: heard}
	stop := context.AfterFunc(ctx, func() { under.Close() })
	if o.Wait > 0 {
		_ = raw.SetDeadline(time.Now().Add(o.Wait))
	}
	inner, channels, requests, err := wire.NewMasterConn(under)
	if err != nil {
		stop()
		return nil, failed(Network, "%w", err)
	}
	c := &Conn{conf: conf, wire: under, heard: heard, done: make(chan struct{}), logf: o.logf, mastered: true}
	c.client = wire.NewClient(inner, channels, requests)
	err = c.takes()
	if err == nil && !stop() {
		err = context.Cause(ctx)
	}
	if err != nil {
		stop()
		c.client.Close()
		return nil, failed(Network, "the control master takes no session: %w", err)
	}
	_ = raw.SetDeadline(time.Time{})

	if idle, err := timeouts(conf); err == nil && idle != nil {
		c.client.SetChannelTimeouts(idle)
	}
	// The master answers the host for its agent.
	c.agent, _ = forwardedAgent(conf)
	if os.Getenv("DISPLAY") != "" && conf.Yes("forwardx11") {
		o.logf("%s: X11 is not forwarded on the connection of a control master", conf.Name)
	}
	shared := make(chan struct{})
	close(shared)
	go c.watch(o.Alive, shared)
	return c, nil
}

// takes reports whether the host still answers the master, and opens one more session on it.
func (c *Conn) takes() error {
	channel, requests, err := c.client.OpenChannel("session", nil)
	if err != nil {
		return err
	}
	go wire.DiscardRequests(requests)
	return channel.Close()
}

// Mastered reports whether the connection is the one of a control master of the user.
func (c *Conn) Mastered() bool { return c.mastered }

// ask has the host send something. On a master an open session has to carry the question. With no use of the
// connection there is nothing to ask, and quiet is set.
func (c *Conn) ask() (question func(), quiet bool) {
	if !c.mastered {
		return func() { _, _, _ = c.client.SendRequest("keepalive@openssh.com", true, nil) }, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for s := range c.sessions {
		return func() { _, _ = s.channel.SendRequest("keepalive@openssh.com", true, nil) }, false
	}
	return func() {}, c.uses == 0
}

// used counts a session from the moment it is asked for. The function it returns ends that.
func (c *Conn) used() (over func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.uses++
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.uses--
	}
}

// runs keeps a session for the questions to its host until it ends.
func (c *Conn) runs(s *Session, over func()) {
	c.mu.Lock()
	if c.sessions == nil {
		c.sessions = map[*Session]struct{}{}
	}
	c.sessions[s] = struct{}{}
	c.mu.Unlock()
	go func() {
		select {
		case <-s.ended:
		case <-s.closed:
		}
		c.mu.Lock()
		delete(c.sessions, s)
		c.mu.Unlock()
		over()
	}()
}
