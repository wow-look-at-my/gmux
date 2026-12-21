// control_channel.go holds the channels of a control client. Consider a gmux on another host. That gmux shows
// each session of this server through a control session of its own, and all of them share the connection of
// one client.

package server

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// channels runs a command that opens or closes a channel. It reports whether the command was one.
func (c *control) channels(cmd tmuxctl.Cmd) (handled, ok bool) {
	var err error
	switch cmd[0] {
	case "open-channel":
		err = c.openChannel(cmd[1:])
	case "close-channel":
		err = c.closeChannel(cmd[1:])
	default:
		return false, false
	}
	if err != nil {
		c.block(1, []string{err.Error()}, true)
		return true, false
	}
	return true, true
}

// openChannel starts a control session that mirrors a session of this server.
// All it writes goes out through this client, in the stream this client
// compresses.
func (c *control) openChannel(args []string) error {
	if c.parent != nil || c.mirror != nil {
		return errors.New("only the client of a connection opens a channel")
	}
	if len(args) != 2 {
		return errors.New("open-channel takes a channel and a session")
	}
	id, err := strconv.Atoi(args[0])
	if err != nil || id < 0 {
		return fmt.Errorf("not a channel: %q", args[0])
	}
	found, err := c.s.mux.Find(args[1])
	if err == nil && found.Name != args[1] {
		err = fmt.Errorf("no session named %q", args[1])
	}
	if err != nil {
		return err
	}
	c.s.mu.Lock()
	c.s.nextID++
	sub := &control{
		s: c.s, id: c.s.nextID, parent: c, channel: id, mirror: found, packed: true,
		taps: map[int]func(){}, paused: map[int]bool{}, defSize: [2]int{mux.DefaultCols, mux.DefaultRows},
	}
	c.s.mu.Unlock()
	c.mu.Lock()
	switch {
	case !c.packed:
		err = errors.New("a channel needs the stream of this client compressed first")
	case c.closed:
		err = errors.New("the client is closing")
	case c.subs[id] != nil:
		err = fmt.Errorf("the channel %d is open", id)
	}
	if err != nil {
		c.mu.Unlock()
		return err
	}
	if c.subs == nil {
		c.subs = map[int]*control{}
	}
	c.subs[id] = sub
	// The answer goes out before anything of the channel, so the far side knows the channel is there.
	c.blockLocked(1, nil, false)
	c.mu.Unlock()
	stop := sub.mirrorWatch()
	sub.mu.Lock()
	ended := sub.closed
	sub.stop = stop
	sub.mu.Unlock()
	if ended {
		// The session ended before the watch was kept, and leave found none to stop.
		stop()
		return nil
	}
	sub.block(0, nil, false)
	sub.tapMirror()
	return nil
}

// closeChannel ends the control session of a channel.
func (c *control) closeChannel(args []string) error {
	if len(args) != 1 {
		return errors.New("close-channel takes a channel")
	}
	id, err := strconv.Atoi(args[0])
	if err != nil {
		return fmt.Errorf("not a channel: %q", args[0])
	}
	c.mu.Lock()
	sub := c.subs[id]
	c.mu.Unlock()
	if sub != nil {
		sub.close()
	}
	c.block(1, nil, false)
	return nil
}

// route gives a command line to the control session of its channel.
func (c *control) route(id int, line string) {
	c.mu.Lock()
	sub := c.subs[id]
	c.mu.Unlock()
	if sub != nil {
		sub.run(line)
	}
}

// leave takes the control session of a channel out of its client, and lets go of the session it showed.
func (c *control) leave() {
	p := c.parent
	p.mu.Lock()
	if p.subs[c.channel] == c {
		delete(p.subs, c.channel)
	}
	p.mu.Unlock()
	c.mu.Lock()
	stop := c.stop
	c.stop = nil
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
	c.s.mux.Detach(c.mirror, c.id)
}

// behind reports whether the client has more output queued than it may fall behind on. The caller holds the lock.
func (c *control) behind() bool {
	if p := c.parent; p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.queued > controlQueue
	}
	return c.queued > controlQueue
}
