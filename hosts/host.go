// host.go holds one host: its link, the connection there is now, and the programs it keeps.

package hosts

import (
	"bufio"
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
	minimumTmux = "3.0"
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
	// orphans are the windows of this server on the connection there is now that no program holds, by key.
	orphans map[string]found
	// mirror is set on a host that shows a session of the user's rather than keeping gmux's own.
	mirror *mirrorTarget
	// gmux is set while the connection there is now is to a gmux rather than to tmux.
	gmux bool
	// packed is set while the gmux there compresses what it sends.
	packed bool
	// clipboard is set while the tmux there answers a program that asks what the clipboard holds.
	clipboard bool
	// bare is the connection there is now to the keeper of a host with no gmux and no tmux.
	bare *bareConn
	// kind is what the last connection found such a host to be: bareKept or bareRaw. Empty is a gmux or a tmux.
	kind string
	// skip is how many kinds of keeper a host that picks for itself passes by: its gmux, then its tmux too.
	skip int
	// spoke is set once the keeper of this connection answered as a keeper gmux can use.
	spoke bool
	// missed is set when a connection ended before its keeper answered.
	missed bool
	// anchor is the id of gmux's session on the host, once a connection learned it. It outlives the connection.
	anchor string
	// retired is set once the manager let go of a keeper that keeps nothing.
	retired bool
	// released is set once this server let a program go and left it running on the host.
	released bool

	wake chan struct{}
	stop chan struct{}
	once sync.Once
}

func newHost(m *Manager, cfg Host) *host {
	h := &host{m: m, cfg: cfg, byPane: map[int]*remote{}, wake: make(chan struct{}, 1), stop: make(chan struct{})}
	h.link = link.New(link.Options{
		Name: cfg.Name, Transport: cfg.Transport(), Driver: h, Notify: h.changed, Wake: h.drew,
		Retry: m.o.Retry, Patience: m.o.Patience, Gate: m.gate(cfg),
	})
	h.state = h.link.State()
	go h.tell()
	return h
}

func (h *host) logf(format string, args ...any) { h.m.o.Logf(format, args...) }

// tag is the value of tagOption on a program's window.
func (h *host) tag(key string) string { return h.m.o.Owner + "/" + key }

// Command runs tmux on the host in control mode, in gmux's session. A session that does not exist yet starts with
// an anchor window: a tmux client that only waits. The session outlives a program that ends while another starts.
// A keeper runs only while this server keeps a program on the host, and its end takes the session away. A host
// whose user named no command picks for itself: its gmux when it has one, else its tmux.
func (h *host) Command() []string {
	if h.cfg.auto() {
		if h.mirror != nil {
			return autoMirror(h.mirror.target)
		}
		h.mu.Lock()
		skip := h.skip
		h.mu.Unlock()
		return autoKeeper(h.cfg.session(), h.m.o.Owner, skip)
	}
	tmux := h.cfg.tmux()
	if h.cfg.Gmux {
		// A gmux there keeps the programs in its own server, and speaks control mode for it.
		argv := append(append([]string(nil), tmux...), "server", "control")
		if h.mirror != nil {
			argv = append(argv, "--attach", h.mirror.target)
		}
		return argv
	}
	if h.mirror != nil {
		// A mirror attaches to the user's session as it is, by its exact name.
		return append(append([]string(nil), tmux...), "-u", "-C", "attach-session", "-t", "="+h.mirror.target)
	}
	argv := append(append([]string(nil), tmux...), "-u", "-C", "new-session", "-A", "-s", h.cfg.session(), "-n", "gmux")
	return append(argv, tmux[0], "wait-for", "gmux-anchor")
}

// errMirrorDone ends the link of a mirror whose tmux client is done, so that the link does not try again.
var errMirrorDone = errors.New("tmux ended the mirror: the session ended, or a client detached it")

// Run speaks control mode over one connection.
func (h *host) Run(ctx context.Context, in io.Reader, out io.Writer, up func()) error {
	if h.cfg.auto() && h.mirror == nil {
		// A host that picked for itself and has neither a gmux nor a tmux says so first.
		first := bufio.NewReader(in)
		if kind, ok := bareKind(first); ok {
			return h.runBare(ctx, first, out, up, kind)
		}
		in = first
	}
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
	h.client, h.ready, h.end, h.session, h.packed, h.kind, h.spoke = c, false, end, "", false, "", false
	h.mu.Unlock()
	err := c.Run(ctx, in, out, func() {
		up()
		h.handshake(c)
	})
	h.dropped(c)
	h.mu.Lock()
	// A keeper that ended before it answered may be one this host cannot use. changed decides.
	h.missed = h.cfg.auto() && h.mirror == nil && !h.spoke
	h.mu.Unlock()
	if h.mirror != nil {
		h.mu.Lock()
		exited := h.mirror.exited
		h.mu.Unlock()
		if exited {
			h.endMirror()
			return errMirrorDone
		}
	}
	mu.Lock()
	defer mu.Unlock()
	switch {
	case errors.Is(reason, errDrop):
		// A connection that stopped answering is a network failure: no error, so the link starts it again.
		h.stopMaster()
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
		fields := append(strings.Split(r[0].Lines[0], "\t"), "", "")
		version, session, clipboard := fields[0], fields[1], fields[2] == "on"
		gmux := strings.HasPrefix(version, "gmux")
		if !gmux && !supported(version) {
			h.fail(c, fmt.Errorf("%s runs tmux %s, and gmux needs tmux %s or later", h.cfg.Name, version, minimumTmux))
			return
		}
		if _, ok := tmuxctl.SessionID(session); !ok {
			h.fail(c, fmt.Errorf("tmux on %s named no session: %q", h.cfg.Name, session))
			return
		}
		h.mu.Lock()
		h.version, h.session, h.gmux, h.clipboard, h.spoke = version, session, gmux, clipboard, true
		if h.mirror == nil {
			h.anchor = session
		}
		h.mu.Unlock()
		if gmux {
			// The answer is where the stream changes, so the command goes before all the others.
			_ = c.Pack(func(ok bool) {
				if !ok {
					h.logf("%s: the gmux there is older and does not compress what it sends", h.cfg.Name)
					return
				}
				h.mu.Lock()
				if h.client == c {
					h.packed = true
				}
				h.mu.Unlock()
			})
		}
		if h.mirror != nil {
			if gmux {
				// Only the answer says that the session is a gmux's, which has floating panes and tabs.
				a := authority{h: h}
				h.mirror.mx.MirrorHas(h.mirrorSession(), a, a)
			}
			h.prepareMirror(c)
			return
		}
		h.prepare(c, session)
	}, tmuxctl.Cmd{"display-message", "-p", "#{version}\t#{session_id}\t#{set-clipboard}"})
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
		h.claim(c, session, r[len(r)-1].Lines)
	}, append(h.clientFlags("ignore-size,"+h.m.o.pauseFlag()),
		tmuxctl.Cmd{"set-option", "-t", session, "history-limit", strconv.Itoa(h.m.o.Scrollback)},
		tmuxctl.Cmd{"set-option", "-t", session, "destroy-unattached", "off"},
		tmuxctl.Cmd{"list-windows", "-t", session, "-F", windowFormat},
	)...)
}

// clientFlags is the command that sets flags on this connection's client.
func (h *host) clientFlags(flags string) []tmuxctl.Cmd {
	if !h.pauses() {
		return nil
	}
	return []tmuxctl.Cmd{{"refresh-client", "-f", flags}}
}

// pauses reports whether the host's tmux can pause a pane. A gmux there has its own way.
func (h *host) pauses() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return tmuxctl.Pauses(h.version)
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
		if r.carried() != nil {
			// The program started while the host had no tmux, and runs outside it.
			continue
		}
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
	h.settle(c, owned)
	h.poke()
	for _, r := range fresh {
		r.start(c, session)
	}
	go h.beat(c, session)
	// A connection that only had ends of programs to deliver leaves nothing to keep.
	h.retireIfIdle()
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
		if silent > h.m.o.BeatLimit {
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
		if fields[3] == "1" && h.mirror == nil {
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
	h.client, h.ready, h.end, h.orphans = nil, false, nil, nil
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

// add keeps a new program.
func (h *host) add(r *remote) {
	h.mu.Lock()
	h.remotes = append(h.remotes, r)
	h.mu.Unlock()
	h.poke()
}

// bind records the ids of a program's window on the connection there is now. bound, when given, runs in the same
// step under the program's lock. What it sends reaches tmux first: a size or a key that comes later finds the
// program bound, and goes to tmux after it.
func (h *host) bind(r *remote, window, pane string, bound func()) {
	number, _ := tmuxctl.PaneID(pane)
	h.mu.Lock()
	h.byPane[number] = r
	h.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.window, r.pane, r.paneNumber, r.bound = window, pane, number, true
	if bound != nil {
		bound()
	}
}

// forget lets go of a program that ended. A keeper with nothing left to keep goes.
func (h *host) forget(r *remote) {
	defer h.retireIfIdle()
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

// close stops the host for good.
func (h *host) close() {
	h.once.Do(func() { close(h.stop) })
	h.link.Close()
}
