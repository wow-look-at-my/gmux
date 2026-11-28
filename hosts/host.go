// host.go holds one host: its link, the connection there is now, and the programs it keeps.

package hosts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

const (
	// tagOption is the window option that names a program's owner and key on its host.
	tagOption = "@gmux"
	// beat is how often a connection reads its panes, which also proves tmux still answers.
	beat = time.Second
	// beatLimit is how long tmux may go without an answer before the connection counts as dead.
	beatLimit = 10 * time.Second
	// promptGrace is how long the transport's terminal must stay unanswered before a pane shows it.
	promptGrace  = time.Second
	windowFormat = "#{window_id}\t#{pane_id}\t#{" + tagOption + "}\t#{window_width}\t#{window_height}"
	paneFormat   = "#{pane_id}\t#{pane_current_command}\t#{pane_current_path}\t#{pane_dead}\t#{pane_dead_status}"
	// minimumTmux is the oldest tmux whose control mode has what gmux uses.
	minimumTmux = "3.2"
)

// errDrop ends a connection as a dead one, which the link starts again.
var errDrop = errors.New("tmux stopped answering")

// host is one host and the programs gmux keeps there.
type host struct {
	m    *Manager
	cfg  Host
	link *link.Link

	mu       sync.Mutex
	state    link.State
	promptAt time.Time
	// client is the connection there is now, and ready is set once its handshake is done.
	client  *tmuxctl.Client
	ready   bool
	end     func(error)
	session string
	version string
	remotes []*remote
	byPane  map[int]*remote
	// kills are the keys of programs to end at the next connect.
	kills []string

	wake chan struct{}
	stop chan struct{}
	once sync.Once
}

func newHost(m *Manager, cfg Host) *host {
	h := &host{m: m, cfg: cfg, byPane: map[int]*remote{}, wake: make(chan struct{}, 1), stop: make(chan struct{})}
	h.link = link.New(link.Options{
		Name: cfg.Name, Transport: cfg.Transport(), Driver: h, Notify: h.changed, Wake: h.drew,
		Retry: m.o.Retry, Patience: m.o.Patience,
	})
	h.state = h.link.State()
	go h.tell()
	return h
}

func (h *host) logf(format string, args ...any) { h.m.o.Logf(format, args...) }

// tag is the value of tagOption on a program's window.
func (h *host) tag(key string) string { return h.m.o.Owner + "/" + key }

// Command runs tmux on the host in control mode, in gmux's session. A session that does not exist yet starts with
// an anchor window: a tmux client that only waits, so the session outlives its last program.
func (h *host) Command() []string {
	tmux := h.cfg.tmux()
	argv := append(append([]string(nil), tmux...), "-u", "-C", "new-session", "-A", "-s", h.cfg.session(), "-n", "gmux")
	return append(argv, tmux[0], "wait-for", "gmux-anchor")
}

// Run speaks control mode over one connection.
func (h *host) Run(ctx context.Context, in io.Reader, out io.Writer, up func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := tmuxctl.New(notes{h: h})
	var (
		mu     sync.Mutex
		reason error
	)
	end := func(err error) {
		mu.Lock()
		if reason == nil {
			reason = err
		}
		mu.Unlock()
		cancel()
	}
	h.mu.Lock()
	h.client, h.ready, h.end, h.session = c, false, end, ""
	h.mu.Unlock()
	err := c.Run(ctx, in, out, func() {
		up()
		h.handshake(c)
	})
	h.dropped(c)
	mu.Lock()
	defer mu.Unlock()
	switch {
	case errors.Is(reason, errDrop):
		// A connection that stopped answering is a network failure: no error, so the link starts it again.
		return nil
	case reason != nil:
		return reason
	}
	return err
}

// fail ends a connection, if it is still the one there is.
func (h *host) fail(c *tmuxctl.Client, err error) {
	h.mu.Lock()
	end := h.end
	current := h.client == c
	h.mu.Unlock()
	if current && end != nil {
		h.logf("%s: %v", h.cfg.Name, err)
		end(err)
	}
}

// handshake checks tmux's version and learns gmux's session on the host.
func (h *host) handshake(c *tmuxctl.Client) {
	_ = c.Send(func(r []tmuxctl.Result) {
		if r[0].Err || len(r[0].Lines) == 0 {
			h.fail(c, fmt.Errorf("tmux on %s did not say its version: %s", h.cfg.Name, r[0].Error()))
			return
		}
		version, session, _ := strings.Cut(r[0].Lines[0], "\t")
		if !supported(version) {
			h.fail(c, fmt.Errorf("%s runs tmux %s, and gmux needs tmux %s or later", h.cfg.Name, version, minimumTmux))
			return
		}
		if _, ok := tmuxctl.SessionID(session); !ok {
			h.fail(c, fmt.Errorf("tmux on %s named no session: %q", h.cfg.Name, session))
			return
		}
		h.mu.Lock()
		h.version, h.session = version, session
		h.mu.Unlock()
		h.prepare(c, session)
	}, tmuxctl.Cmd{"display-message", "-p", "#{version}\t#{session_id}"})
}

// prepare sets gmux's options on its own session, and lists the windows there. Every option is the session's: gmux
// changes nothing else on the host.
func (h *host) prepare(c *tmuxctl.Client, session string) {
	_ = c.Send(func(r []tmuxctl.Result) {
		for _, result := range r {
			if result.Err {
				h.fail(c, fmt.Errorf("tmux on %s refused gmux's settings: %s", h.cfg.Name, result.Error()))
				return
			}
		}
		h.claim(c, session, r[3].Lines)
	},
		tmuxctl.Cmd{"refresh-client", "-f", "ignore-size,pause-after=5"},
		tmuxctl.Cmd{"set-option", "-t", session, "history-limit", strconv.Itoa(h.m.o.Scrollback)},
		tmuxctl.Cmd{"set-option", "-t", session, "destroy-unattached", "off"},
		tmuxctl.Cmd{"list-windows", "-t", session, "-F", windowFormat},
	)
}

// found is a window of this server that a connection found on the host.
type found struct {
	window, pane string
	cols, rows   int
}

// claim matches the windows on the host with the programs this server keeps there. A program finds its window
// again by its tag. A started program whose window is gone ended while the host was out of reach. A program that
// has not started yet starts now.
func (h *host) claim(c *tmuxctl.Client, session string, lines []string) {
	owned := map[string]found{}
	prefix := h.m.o.Owner + "/"
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			continue
		}
		key, ok := strings.CutPrefix(fields[2], prefix)
		if !ok {
			continue
		}
		cols, _ := strconv.Atoi(fields[3])
		rows, _ := strconv.Atoi(fields[4])
		owned[key] = found{window: fields[0], pane: fields[1], cols: cols, rows: rows}
	}
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	kills := h.kills
	h.kills = nil
	h.mu.Unlock()

	for _, key := range kills {
		if f, ok := owned[key]; ok {
			_ = c.Send(nil, tmuxctl.Cmd{"kill-window", "-t", f.window})
			delete(owned, key)
		}
	}
	var fresh []*remote
	for _, r := range remotes {
		if f, ok := owned[r.key]; ok {
			r.rebind(c, f.window, f.pane, f.cols, f.rows)
			delete(owned, r.key)
			continue
		}
		r.mu.Lock()
		started := r.started
		r.starting = false
		r.mu.Unlock()
		if started {
			r.finish(-1, "the program ended while its host was out of reach")
			continue
		}
		fresh = append(fresh, r)
	}
	for key := range owned {
		h.logf("%s: a window of this server has no pane here: %s", h.cfg.Name, key)
	}
	h.mu.Lock()
	h.ready = h.client == c
	h.mu.Unlock()
	h.poke()
	for _, r := range fresh {
		r.start(c, session)
	}
	go h.beat(c, session)
}

// beat reads the host's panes every second: what each program runs and where, and which have died. A connection
// whose tmux stops answering ends, and the link starts it again.
func (h *host) beat(c *tmuxctl.Client, session string) {
	ticker := time.NewTicker(beat)
	defer ticker.Stop()
	var mu sync.Mutex
	answered := time.Now()
	for {
		select {
		case <-ticker.C:
		case <-h.stop:
			return
		}
		if h.current() != c {
			return
		}
		mu.Lock()
		silent := time.Since(answered)
		mu.Unlock()
		if silent > beatLimit {
			h.fail(c, errDrop)
			return
		}
		_ = c.Send(func(r []tmuxctl.Result) {
			mu.Lock()
			answered = time.Now()
			mu.Unlock()
			if !r[0].Err {
				h.panes(c, r[0].Lines)
			}
		}, tmuxctl.Cmd{"list-panes", "-s", "-t", session, "-F", paneFormat})
	}
}

// panes takes what tmux said about each pane.
func (h *host) panes(c *tmuxctl.Client, lines []string) {
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			continue
		}
		number, ok := tmuxctl.PaneID(fields[0])
		if !ok {
			continue
		}
		r := h.byNumber(number)
		if r == nil {
			continue
		}
		r.mu.Lock()
		r.process = mux.Process{Name: fields[1], Dir: fields[2]}
		window := r.window
		r.mu.Unlock()
		if fields[3] == "1" {
			// A dead pane stays only where something set remain-on-exit, so this side ends it.
			status, _ := strconv.Atoi(fields[4])
			_ = c.Send(nil, tmuxctl.Cmd{"kill-window", "-t", window})
			r.finish(status, "")
		}
	}
}

// dropped forgets a connection that ended. Its ids name nothing on the next one.
func (h *host) dropped(c *tmuxctl.Client) {
	h.mu.Lock()
	if h.client != c {
		h.mu.Unlock()
		return
	}
	h.client, h.ready, h.end = nil, false, nil
	h.byPane = map[int]*remote{}
	remotes := append([]*remote(nil), h.remotes...)
	h.mu.Unlock()
	for _, r := range remotes {
		r.unbind()
	}
	h.poke()
}

// current is the connection there is now, ready or not.
func (h *host) current() *tmuxctl.Client {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.client
}

// connection is the connection there is now, once its handshake is done, else nil.
func (h *host) connection() *tmuxctl.Client {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.ready {
		return nil
	}
	return h.client
}

// readyConnection is the connection and gmux's session on it, once the handshake is done.
func (h *host) readyConnection() (*tmuxctl.Client, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.ready {
		return nil, ""
	}
	return h.client, h.session
}

// add keeps a new program.
func (h *host) add(r *remote) {
	h.mu.Lock()
	h.remotes = append(h.remotes, r)
	h.mu.Unlock()
	h.poke()
}

// bind records the ids of a program's window on the connection there is now.
func (h *host) bind(r *remote, window, pane string) {
	number, _ := tmuxctl.PaneID(pane)
	h.mu.Lock()
	h.byPane[number] = r
	h.mu.Unlock()
	r.mu.Lock()
	r.window, r.pane, r.paneNumber, r.bound = window, pane, number, true
	r.mu.Unlock()
}

// forget lets go of a program that ended.
func (h *host) forget(r *remote) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, kept := range h.remotes {
		if kept == r {
			h.remotes = append(h.remotes[:i], h.remotes[i+1:]...)
			break
		}
	}
	for number, kept := range h.byPane {
		if kept == r {
			delete(h.byPane, number)
		}
	}
}

// killLater ends a program at the next connect.
func (h *host) killLater(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.kills = append(h.kills, key)
}

func (h *host) byNumber(number int) *remote {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.byPane[number]
}

func (h *host) byWindow(window string) *remote {
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	h.mu.Unlock()
	for _, r := range remotes {
		r.mu.Lock()
		match := r.bound && r.window == window
		r.mu.Unlock()
		if match {
			return r
		}
	}
	return nil
}

// changed takes a new state of the link. The link calls it with no lock held.
func (h *host) changed(s link.State) {
	h.mu.Lock()
	if s.Prompt && !h.state.Prompt {
		h.promptAt = time.Now()
		time.AfterFunc(promptGrace, h.poke)
	}
	if !s.Prompt {
		h.promptAt = time.Time{}
	}
	h.state = s
	h.mu.Unlock()
	h.poke()
}

// drew asks the panes of the host for a frame: the console drew something.
func (h *host) drew() {
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	h.mu.Unlock()
	for _, r := range remotes {
		r.sink.Wake()
	}
}

// poke asks tell to give the panes the link's state.
func (h *host) poke() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// tell gives each pane of the host the link's state, in order, from one goroutine.
func (h *host) tell() {
	for {
		select {
		case <-h.wake:
		case <-h.stop:
			return
		}
		h.mu.Lock()
		info := h.info()
		sinks := make([]mux.Sink, 0, len(h.remotes))
		for _, r := range h.remotes {
			sinks = append(sinks, r.sink)
		}
		h.mu.Unlock()
		for _, sink := range sinks {
			sink.Link(info)
		}
	}
}

// info is what a pane shows of the link. The caller holds the host's lock.
func (h *host) info() mux.LinkInfo {
	s := h.state
	info := mux.LinkInfo{Host: h.cfg.Name, Since: s.Since, Message: s.Message, Console: h.link.Console()}
	prompting := s.Prompt && !h.promptAt.IsZero() && time.Since(h.promptAt) >= promptGrace
	switch {
	case s.Phase == link.Up && h.ready:
		info.State = mux.LinkUp
	case s.Phase == link.Waiting || s.Phase == link.Idle || prompting:
		info.State = mux.LinkWaiting
	case s.EverUp:
		info.State = mux.LinkStale
	default:
		info.State = mux.LinkStarting
	}
	return info
}

// close stops the host for good.
func (h *host) close() {
	h.once.Do(func() { close(h.stop) })
	h.link.Close()
}

// notes takes what tmux writes outside its answers.
type notes struct{ h *host }

func (n notes) Output(pane int, data []byte) {
	if r := n.h.byNumber(pane); r != nil {
		r.output(data)
	}
}

func (n notes) Notify(name, rest string) {
	switch name {
	case "pause":
		// tmux stopped sending a pane's output to a reader that fell behind. A resync reads it again and goes on.
		if number, ok := tmuxctl.PaneID(strings.TrimSpace(rest)); ok {
			if r := n.h.byNumber(number); r != nil {
				r.resync()
			}
		}
	case "window-close", "unlinked-window-close":
		if fields := strings.Fields(rest); len(fields) > 0 {
			if r := n.h.byWindow(fields[0]); r != nil {
				r.finish(0, "")
			}
		}
	}
}

// supported reports whether a tmux version has the control mode gmux speaks.
func supported(version string) bool {
	version = strings.TrimPrefix(version, "next-")
	if version == "master" {
		return true
	}
	major, rest, _ := strings.Cut(version, ".")
	minor := rest
	for i, r := range rest {
		if r < '0' || r > '9' {
			minor = rest[:i]
			break
		}
	}
	ma, err := strconv.Atoi(major)
	if err != nil {
		return false
	}
	mi, _ := strconv.Atoi(minor)
	return ma > 3 || (ma == 3 && mi >= 2)
}
