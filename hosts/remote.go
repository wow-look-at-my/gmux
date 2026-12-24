// remote.go holds a remote program: a pane's backend whose program runs in a tmux window on another host.

package hosts

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

const (
	// queueLimit bounds the input kept for a program the host has not started yet.
	queueLimit = 1 << 20
	// settle is how long after the last resize a pane is read again.
	settle = 400 * time.Millisecond
)

// remote is one program in a tmux window of a host.
type remote struct {
	h     *host
	key   string
	sink  mux.Sink
	spawn mux.RemoteSpawn

	mu sync.Mutex
	// window and pane are tmux's ids. bound is set while they are valid on the connection there is now.
	window, pane string
	paneNumber   int
	bound        bool
	// started is set once the host has the program, and starting while it is asked to.
	started, starting bool
	cols, rows        int
	queued            []byte
	process           mux.Process
	closed            bool
	settleTimer       *time.Timer
	// carrier runs the program on a host with no gmux and no tmux. It is nil on any other host.
	carrier carrier
	// resyncs counts the resyncs tmux has not answered yet.
	resyncs int

	done     chan struct{}
	finished bool
	status   int
	why      string
}

func newRemote(h *host, key string, spawn mux.RemoteSpawn, sink mux.Sink) *remote {
	return &remote{
		h: h, key: key, sink: sink, spawn: spawn, cols: max(1, spawn.Cols), rows: max(1, spawn.Rows),
		done: make(chan struct{}),
	}
}

// Write types into the program. Input for a program the host has not started waits for it. Input while the link is
// down is dropped: keys that arrive minutes later are not what the user meant.
func (r *remote) Write(b []byte) error {
	r.mu.Lock()
	if r.finished {
		r.mu.Unlock()
		return errors.New("the program has ended")
	}
	if c := r.carrier; c != nil {
		r.mu.Unlock()
		return c.write(b)
	}
	if !r.started {
		if len(r.queued)+len(b) <= queueLimit {
			r.queued = append(r.queued, b...)
		}
		r.mu.Unlock()
		return nil
	}
	bound, pane := r.bound, r.pane
	r.mu.Unlock()
	if c := r.h.connection(); c != nil && bound {
		sendKeys(c, pane, b)
	}
	return nil
}

// sendKeys types bytes into a pane, a few commands to a line.
func sendKeys(c *tmuxctl.Client, pane string, b []byte) {
	cmds := tmuxctl.Keys(pane, b)
	for len(cmds) > 0 {
		n := min(len(cmds), 16)
		_ = c.Send(nil, cmds[:n]...)
		cmds = cmds[n:]
	}
}

// Resize sizes the program's window on the host, and reads the pane again once the sizes settle.
func (r *remote) Resize(cols, rows int) {
	r.mu.Lock()
	if cols == r.cols && rows == r.rows {
		r.mu.Unlock()
		return
	}
	r.cols, r.rows = cols, rows
	if c := r.carrier; c != nil {
		r.mu.Unlock()
		c.resize(cols, rows)
		return
	}
	bound, window := r.bound, r.window
	if bound {
		if r.settleTimer != nil {
			r.settleTimer.Stop()
		}
		r.settleTimer = time.AfterFunc(settle, r.resync)
	}
	r.mu.Unlock()
	// tmux sizes the panes of a mirror itself: this size is the one it gave.
	if c := r.h.connection(); c != nil && bound && r.h.mirror == nil {
		_ = c.Send(nil, resizeWindow(window, cols, rows))
	}
}

func resizeWindow(window string, cols, rows int) tmuxctl.Cmd {
	return tmuxctl.Cmd{"resize-window", "-t", window, "-x", itoa(cols), "-y", itoa(rows)}
}

// Close ends the program. A program on a host out of reach leaves the pane at once, and the host ends it at the
// next connect.
func (r *remote) Close() {
	r.mu.Lock()
	if r.finished || r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	bound, started, window, pane := r.bound, r.started, r.window, r.pane
	c := r.carrier
	r.mu.Unlock()
	if c != nil {
		c.end()
		r.finish(-1, "closed")
		return
	}
	if r.h.mirror != nil {
		// A pane of a mirror shares its window with others: only the pane goes, and tmux reports the new structure.
		if c := r.h.connection(); c != nil && bound {
			_ = c.Send(nil, tmuxctl.Cmd{"kill-pane", "-t", pane})
			return
		}
		r.finish(-1, "closed")
		return
	}
	if c := r.h.connection(); c != nil && bound {
		// The window's close notification takes the pane away.
		_ = c.Send(nil, tmuxctl.Cmd{"kill-window", "-t", window})
		return
	}
	if started {
		r.h.killLater(r.key)
	}
	r.finish(-1, "closed")
}

// Release lets go of the program and leaves it running on the host.
func (r *remote) Release() {
	r.h.mu.Lock()
	r.h.released = true
	r.h.mu.Unlock()
	r.finish(0, "released")
}

func (r *remote) Done() <-chan struct{} { return r.done }

func (r *remote) Exit() (int, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status, r.why
}

func (r *remote) Process() mux.Process {
	r.mu.Lock()
	c := r.carrier
	process := r.process
	r.mu.Unlock()
	if c != nil {
		return c.process()
	}
	return process
}

func (r *remote) Host() string { return r.h.cfg.Name }

func (r *remote) Key() string { return r.key }

// Answers is false where tmux answers the program's queries itself.
func (r *remote) Answers() bool { return r.carried() != nil }

// AnswersClipboard reports whether tmux on the host answers a program that
// asks what the clipboard holds.
func (r *remote) AnswersClipboard() bool {
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	return r.h.clipboard
}

// finish ends the backend once. The host forgets it, and the pane leaves.
func (r *remote) finish(status int, why string) {
	r.mu.Lock()
	if r.finished {
		r.mu.Unlock()
		return
	}
	r.finished, r.status, r.why = true, status, why
	if r.settleTimer != nil {
		r.settleTimer.Stop()
	}
	c := r.carrier
	r.mu.Unlock()
	if c != nil {
		c.stop()
	}
	r.h.forget(r)
	close(r.done)
}

// start asks the host for the program, at the size the pane has now. The caller holds no lock.
func (r *remote) start(c *tmuxctl.Client, session string) {
	r.mu.Lock()
	if r.started || r.starting || r.closed || r.finished {
		r.mu.Unlock()
		return
	}
	r.starting = true
	cols, rows := r.cols, r.rows
	r.mu.Unlock()

	create := tmuxctl.Cmd{"new-window", "-d", "-t", session + ":", "-P", "-F", "#{window_id}\t#{pane_id}"}
	if r.spawn.Dir != "" {
		create = append(create, "-c", tmuxctl.Literal(r.spawn.Dir))
	}
	env := []string{"COLORTERM=truecolor"}
	r.h.mu.Lock()
	if !r.h.gmux {
		// The tmux that keeps the program is not the user's. With no TMUX, a tmux the program runs is one of its own.
		env = append(env, "TMUX=")
	}
	shared := r.h.shared
	r.h.mu.Unlock()
	for _, entry := range append(env, r.spawn.Env...) {
		create = append(create, "-e", entry)
	}
	create = append(create, "--")
	create = append(create, r.spawn.Command...)
	// A new window takes the session's default size, so the program starts at the pane's size.
	size := tmuxctl.Cmd{"set-option", "-t", session, "default-size", itoa(cols) + "x" + itoa(rows)}
	if shared {
		size = tmuxctl.Cmd{"display-message", "-p", "gmux"}
	}
	err := c.Send(func(results []tmuxctl.Result) { r.created(c, results) }, size, create)
	if err != nil {
		r.finish(-1, err.Error())
	}
}

// created binds the window tmux made for the program, tags it, and types what waited for it. It runs on the
// reader of the connection, ahead of any output of the new pane.
func (r *remote) created(c *tmuxctl.Client, results []tmuxctl.Result) {
	for _, result := range results {
		if result.Err {
			r.finish(-1, "tmux could not start the program: "+result.Error())
			return
		}
	}
	window, pane, ok := windowAndPane(results[1].Lines)
	if !ok {
		r.finish(-1, "tmux did not say which window it made")
		return
	}
	tag := r.h.tag(r.key)
	var closed bool
	// The size and the keys that waited for the window go to tmux in the step that binds it. A size or a key that
	// comes while tmux makes the window is then neither lost nor sent out of order.
	r.h.bind(r, window, pane, func() {
		r.starting, r.started = false, true
		if closed = r.closed; closed {
			return
		}
		queued := r.queued
		r.queued = nil
		// A mirror that listed the window before its tag lists it again, and leaves it to this pane.
		_ = c.Send(func([]tmuxctl.Result) { r.h.m.retag(r.h.cfg.Name) },
			tmuxctl.Cmd{"set-option", "-w", "-t", window, tagOption, tag},
			tmuxctl.Cmd{"set-option", "-w", "-t", window, "remain-on-exit", "off"},
			resizeWindow(window, r.cols, r.rows),
		)
		if len(queued) > 0 {
			sendKeys(c, pane, queued)
		}
	})
	if closed {
		_ = c.Send(nil, tmuxctl.Cmd{"kill-window", "-t", window})
	}
}

// rebind takes the window a connection found for the program, and reads the program's screen again.
func (r *remote) rebind(c *tmuxctl.Client, window, pane string, cols, rows int) {
	var closed bool
	r.h.bind(r, window, pane, func() {
		r.started, r.starting = true, false
		if closed = r.closed; closed {
			return
		}
		if r.cols != cols || r.rows != rows {
			_ = c.Send(nil, resizeWindow(window, r.cols, r.rows))
		}
	})
	if closed {
		_ = c.Send(nil, tmuxctl.Cmd{"kill-window", "-t", window})
		return
	}
	r.resyncOn(c)
	// A mirror that shows the session of this window leaves the window to this pane.
	r.h.m.retag(r.h.cfg.Name)
}

// resync reads the program's whole screen from the host and gives the pane a new one built from it.
func (r *remote) resync() {
	if c := r.h.connection(); c != nil {
		r.resyncOn(c)
	}
}

// resyncOn reads the program's screen over a connection, which may still be in its handshake.
func (r *remote) resyncOn(c *tmuxctl.Client) {
	r.mu.Lock()
	bound, pane := r.bound, r.pane
	r.mu.Unlock()
	if !bound {
		return
	}
	// A gmux replays a pane exactly in one answer. tmux takes a pause and several captures.
	cmds, parse := tmuxctl.Resync(pane, r.h.pauses()), tmuxctl.ParseResync
	r.h.mu.Lock()
	if r.h.gmux {
		cmds, parse = tmuxctl.Replay(pane), tmuxctl.ParseReplay
	}
	r.h.mu.Unlock()
	r.mu.Lock()
	r.resyncs++
	r.mu.Unlock()
	answered := func() {
		r.mu.Lock()
		r.resyncs--
		r.mu.Unlock()
	}
	err := c.Send(func(results []tmuxctl.Result) {
		answered()
		screen, err := parse(results)
		if err != nil {
			r.h.logf("%s: cannot read %s again: %v", r.h.cfg.Name, pane, err)
			return
		}
		r.sink.Replace(mux.Snapshot{Cols: screen.Cols, Rows: screen.Rows, Bytes: screen.Bytes})
	}, cmds...)
	if err != nil {
		// Nothing was sent, so no answer comes.
		answered()
	}
}

// paused is tmux's notice that it stopped sending the pane's output.
func (r *remote) paused() {
	r.mu.Lock()
	busy := r.resyncs > 0
	r.mu.Unlock()
	if !busy {
		r.resync()
	}
}

// output is output of the program.
func (r *remote) output(data []byte) { r.sink.Output(data) }

// unbind marks the program's ids stale: the connection they belong to ended.
func (r *remote) unbind() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bound = false
}

// windowAndPane reads the ids new-window printed.
func windowAndPane(lines []string) (window, pane string, ok bool) {
	if len(lines) != 1 {
		return "", "", false
	}
	window, pane, ok = strings.Cut(lines[0], "\t")
	if _, isWindow := tmuxctl.WindowID(window); !isWindow {
		return "", "", false
	}
	if _, isPane := tmuxctl.PaneID(pane); !isPane {
		return "", "", false
	}
	return window, pane, ok
}

func itoa(n int) string { return strconv.Itoa(n) }
