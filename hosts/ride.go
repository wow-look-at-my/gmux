// ride.go holds the connection to a gmux host. The keeper of the host has it,
// and each mirror of a session there rides it as a channel. A host that
// answers as tmux carries nothing: its mirrors have a link each.

package hosts

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// carries reports a host that may answer as a gmux, whose connection then carries its mirrors.
func (h Host) carries() bool { return h.Gmux || h.auto() }

// stream is what a keeper's connection read for one channel, until the channel's client reads it.
type stream struct {
	mu     sync.Mutex
	more   *sync.Cond
	buf    []byte
	closed bool
}

func newStream() *stream {
	s := &stream{}
	s.more = sync.NewCond(&s.mu)
	return s
}

// put adds bytes. It never waits for the reader.
func (s *stream) put(data string) {
	s.mu.Lock()
	if !s.closed {
		s.buf = append(s.buf, data...)
	}
	s.mu.Unlock()
	s.more.Signal()
}

func (s *stream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.buf) == 0 {
		if s.closed {
			return 0, io.EOF
		}
		s.more.Wait()
	}
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	return n, nil
}

func (s *stream) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.more.Broadcast()
}

// channelWriter sends the command lines of a channel's client through the connection that carries the channel.
type channelWriter struct {
	c  *tmuxctl.Client
	id int
}

func (w channelWriter) Write(lines []byte) (int, error) {
	w.c.Raw(tmuxctl.ChannelLines(w.id, lines))
	return len(lines), nil
}

// ride is one channel of a mirror on the connection of its host's keeper.
type ride struct {
	conn   *tmuxctl.Client
	id     int
	in     *stream
	cancel context.CancelFunc
}

// connect starts the connection of a host. A mirror of a host that may be a gmux asks the keeper of the host for a
// channel. Any other host starts its own link.
func (h *host) connect() {
	h.mu.Lock()
	own := h.mirror == nil || h.solo || !h.cfg.carries()
	h.mu.Unlock()
	if own {
		h.link.Connect()
		return
	}
	h.m.ride(h)
}

// ride gives a mirror to the keeper of its host, and starts that keeper when the host has none.
func (m *Manager) ride(r *host) {
	k, err := m.keep(r.cfg.Name, func(k *host) {
		if !slices.Contains(k.riders, r) {
			k.riders = append(k.riders, r)
		}
	})
	if err != nil {
		r.alone(nil, err.Error())
		return
	}
	r.mu.Lock()
	r.carrier = k
	r.mu.Unlock()
	m.mu.Lock()
	holding := m.holding
	m.mu.Unlock()
	if !holding {
		// A keeper the user stopped starts again.
		k.link.Connect()
	}
	k.carry()
}

// carry tells each mirror that rides this keeper what the keeper's connection is now. A gmux that compresses gives
// each a channel. A connection to anything else carries none, and each mirror then starts a link of its own. With
// no connection, a mirror shows the state of the keeper's link.
func (h *host) carry() {
	h.mu.Lock()
	riders := append([]*host(nil), h.riders...)
	c, ready, can, self, state := h.client, h.ready, h.gmux && h.packed, h.self, h.state
	h.mu.Unlock()
	for _, r := range riders {
		switch {
		case ready && self:
			// The tmux of this machine can have a session of the same name, which a link of its own finds.
			r.alone(h, "the gmux there is this server")
		case ready && !can:
			r.alone(h, "what keeps the programs there is no gmux that compresses")
		case ready:
			r.rideOn(h, c)
		default:
			r.wait(state)
		}
	}
}

// ran reports a state of a try whose command ran on the host and failed there, as apart from a connection that failed.
func (h *host) ran(s link.State) bool {
	if h.cfg.Transport().Kind == "ssh" {
		// ssh ends with a status of its own when it is the connection that failed.
		return s.Failure == link.Protocol || s.Status >= 0 && s.Status != sshFailed
	}
	return s.Failure == link.Protocol || s.Failure == link.Missing || s.Failure == link.Unknown
}

// cannotCarry sends each mirror of a keeper to a link of its own: the host has no gmux server to carry them.
func (h *host) cannotCarry(why string) {
	h.mu.Lock()
	riders := append([]*host(nil), h.riders...)
	h.mu.Unlock()
	for _, r := range riders {
		r.alone(h, why)
	}
	h.retireIfIdle()
}

// drop takes a mirror off the keeper it rode. A keeper with nothing left to keep goes.
func (h *host) drop(r *host) {
	h.mu.Lock()
	h.riders = slices.DeleteFunc(h.riders, func(other *host) bool { return other == r })
	h.mu.Unlock()
	h.retireIfIdle()
}

// alone gives a mirror a link of its own, for good: the way of a host that answers as tmux.
func (r *host) alone(k *host, why string) {
	r.mu.Lock()
	if r.gone || r.solo {
		r.mu.Unlock()
		return
	}
	r.solo, r.carrier = true, nil
	r.mu.Unlock()
	if k != nil {
		k.drop(r)
	}
	r.logf("%s: %s shows over a connection of its own: %s", r.cfg.Name, r.mirror.target, why)
	r.link.Connect()
}

// wait shows the state of the keeper's link on a mirror that has no channel.
func (r *host) wait(s link.State) {
	r.mu.Lock()
	skip := r.gone || r.solo || r.riding != nil
	r.mu.Unlock()
	if skip {
		return
	}
	if s.Phase == link.Up {
		// The keeper still finds its own programs, and gives channels after that.
		s = link.State{Phase: link.Connecting, Message: "connecting", Since: s.Since, EverUp: s.EverUp}
	}
	r.changed(s)
}

// shows gives a mirror a state of its channel.
func (r *host) shows(s link.State) {
	r.mu.Lock()
	r.everUp = r.everUp || s.Phase == link.Up
	s.EverUp, s.Since = r.everUp, time.Now()
	r.mu.Unlock()
	r.changed(s)
}

// rideOn opens a channel for a mirror on a connection of its keeper.
func (r *host) rideOn(k *host, c *tmuxctl.Client) {
	r.mu.Lock()
	if r.gone || r.solo || r.carrier != k || r.riding != nil {
		// A channel of an earlier connection asks again when it is over.
		r.mu.Unlock()
		return
	}
	rd := &ride{conn: c, in: newStream()}
	r.riding = rd
	r.mu.Unlock()
	id, ok := k.openStream(c, rd.in)
	if !ok {
		r.mu.Lock()
		r.riding = nil
		r.mu.Unlock()
		return
	}
	rd.id = id
	r.shows(link.State{Phase: link.Connecting, Message: "connecting"})
	_ = c.Send(func(res []tmuxctl.Result) {
		switch {
		case !res[0].Err:
			go r.runRide(k, rd)
		case res[0].Error() == tmuxctl.ErrClosed.Error():
			go r.rideOver(k, rd, nil)
		default:
			// The gmux there has no such session, or is older and has no channels.
			go r.refused(k, rd, res[0].Error())
		}
	}, tmuxctl.OpenChannel(id, r.mirror.target))
}

// refused ends a channel the host did not open. The mirror takes a link of its own, as to tmux.
func (r *host) refused(k *host, rd *ride, why string) {
	k.closeStream(rd)
	r.mu.Lock()
	r.riding = nil
	r.mu.Unlock()
	r.alone(k, why)
}

// runRide speaks control mode on a channel until the channel or its connection ends.
func (r *host) runRide(k *host, rd *ride) {
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	live := !r.gone && r.riding == rd
	rd.cancel = cancel
	r.mu.Unlock()
	var err error
	if live {
		err = r.Run(ctx, rd.in, channelWriter{c: rd.conn, id: rd.id}, func() { r.shows(link.State{Phase: link.Up}) })
	}
	cancel()
	r.rideOver(k, rd, err)
}

// rideOver takes a channel away, and asks the keeper for the next one.
func (r *host) rideOver(k *host, rd *ride, err error) {
	k.closeStream(rd)
	r.mu.Lock()
	r.riding = nil
	done := r.gone || r.solo
	r.mu.Unlock()
	if done || errors.Is(err, errMirrorDone) {
		return
	}
	message := "the connection to the host ended"
	if err != nil {
		message = err.Error()
	}
	r.shows(link.State{Phase: link.Retrying, Failure: link.Network, Message: message})
	if k.current() == rd.conn {
		// The channel ended on a connection that stands. The next one opens after the fixed wait.
		retry := r.m.o.Retry
		if retry <= 0 {
			retry = link.DefaultRetry
		}
		time.AfterFunc(retry, k.carry)
		return
	}
	k.carry()
}

// leave ends a mirror's part of its keeper's connection, for good.
func (r *host) leave() {
	r.mu.Lock()
	r.gone = true
	k, rd := r.carrier, r.riding
	r.carrier = nil
	var cancel context.CancelFunc
	if rd != nil {
		cancel = rd.cancel
	}
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if rd != nil {
		rd.in.close()
	}
	if k != nil {
		k.drop(r)
	}
}

// openStream keeps the stream of a new channel on a connection, and names the channel. It reports false for a
// connection that is not the one there is now.
func (h *host) openStream(c *tmuxctl.Client, in *stream) (int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.client != c || !h.ready {
		return 0, false
	}
	if h.channels == nil {
		h.channels = map[int]*stream{}
	}
	h.nextChannel++
	h.channels[h.nextChannel] = in
	return h.nextChannel, true
}

// closeStream ends the stream of a channel, and tells the host on a connection that still stands.
func (h *host) closeStream(rd *ride) {
	rd.in.close()
	h.mu.Lock()
	open := h.client == rd.conn && h.channels[rd.id] == rd.in
	if open {
		delete(h.channels, rd.id)
	}
	h.mu.Unlock()
	if open {
		_ = rd.conn.Send(nil, tmuxctl.CloseChannel(rd.id))
	}
}

// channelData gives a channel what the connection read for it.
func (h *host) channelData(rest string) {
	id, data, ok := tmuxctl.ParseChannel(rest)
	if !ok {
		return
	}
	h.mu.Lock()
	in := h.channels[id]
	h.mu.Unlock()
	if in != nil {
		in.put(data)
	}
}

// closeStreams ends every channel of a connection that ended. The caller holds the host's lock.
func (h *host) closeStreams() {
	for _, in := range h.channels {
		in.close()
	}
	h.channels = nil
}
