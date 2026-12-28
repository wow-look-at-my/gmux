// host.go holds one host: its link, the connection there is now, and the programs it keeps.

package hosts

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

const (
	// tagOption is the window option that names a program's owner and key on its host.
	tagOption = "@gmux"
	// beat is how often a connection reads its panes, which also proves tmux still answers.
	beat = time.Second
	// beatCheck is how often a connection looks at when it last heard from its host.
	beatCheck = 250 * time.Millisecond
	// beatLimit is how long a host may send nothing before the connection counts as dead.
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
	// self is set while that gmux is this server.
	self bool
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
	// inGmux is set once a keeper of such a host spoke to its gmux, which then holds the programs of this server.
	inGmux bool
	// spoke is set once the keeper of this connection answered as a keeper gmux can use.
	spoke bool
	// misses counts the connections in a row that ended before their keeper answered.
	misses int
	// missed is set when a connection ended before its keeper answered.
	missed bool
	// anchor is the id of gmux's session on the host, once a connection learned it. It outlives the connection.
	anchor string
	// own is set when that session has this server's mark. shared is set when it is a session of the user's.
	own, shared bool
	// seat names the machine, the tmux server and the session the keeper was in last. A gmux host has none.
	seat string
	// retired is set once the manager let go of a keeper that keeps nothing.
	retired bool
	// released is set once this server let a program go and left it running on the host.
	released bool
	// risk is what the gmux there said can end it with every session, and shield the shell line that ends the risk.
	risk, shield string
	// riders are the mirrors that ride the connection of this keeper, or wait for it.
	riders []*host
	// channels are the streams of the riders on the connection there is now, by channel.
	channels    map[int]*stream
	nextChannel int
	// carrying is set while the try that runs now started the line of a keeper that only carries mirrors.
	carrying bool
	// carrier is the keeper whose connection this mirror rides or waits for, and riding the channel it has now.
	carrier *host
	riding  *ride
	// solo is set on a mirror that has a link of its own for good, and gone on a mirror that closed.
	solo, gone bool
	// everUp is set once a channel of this mirror was up.
	everUp bool
	// heard is when the connection there is now last read a byte from the host: nanoseconds since this process started.
	heard atomic.Int64

	wake chan struct{}
	stop chan struct{}
	once sync.Once
}

func newHost(m *Manager, cfg Host) *host {
	h := &host{m: m, cfg: cfg, byPane: map[int]*remote{}, wake: make(chan struct{}, 1), stop: make(chan struct{})}
	h.link = link.New(link.Options{
		Name: cfg.Name, Transport: cfg.Transport(), Driver: h, Notify: h.changed, Wake: h.drew,
		Retry: m.o.Retry, Patience: m.o.Patience, Gate: m.gate(cfg),
		Resume: func() { m.resume(h.link, cfg.Name) },
	})
	h.state = h.link.State()
	go h.tell()
	return h
}

func (h *host) logf(format string, args ...any) { h.m.o.Logf(format, args...) }

// tag is the value of tagOption on a program's window.
func (h *host) tag(key string) string { return h.m.o.Owner + "/" + key }

// Command runs tmux on the host in control mode, in the session of this server. The session is known by its mark
// and its windows by their tags, never by a name. A session that does not exist yet starts with an anchor window:
// a tmux client that only waits. A host whose user named no command picks for itself: its gmux, else its tmux.
func (h *host) Command() []string {
	if h.cfg.auto() {
		if h.mirror != nil {
			return autoMirror(h.m.o.ID, h.mirror.target)
		}
		h.mu.Lock()
		skip, inGmux := h.skip, h.inGmux
		// A keeper with nothing to keep is there for its mirrors, and starts nothing on the host.
		h.carrying = len(h.riders) > 0 && len(h.remotes) == 0 && len(h.kills) == 0
		carrying := h.carrying
		h.mu.Unlock()
		if carrying {
			return autoCarrier(h.m.o.ID)
		}
		return autoKeeper(h.cfg.session(), h.m.o.Owner, skip, h.startedKeys(), h.m.lone(h), inGmux)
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
	return tmuxKeeper(tmux, h.cfg.session(), h.m.o.Owner, h.startedKeys(), h.m.lone(h))
}

// lone reports whether no other keeper of this server is in the session this
// was in last. Names of one machine are keepers in one session.
func (m *Manager) lone(h *host) bool {
	h.mu.Lock()
	seat := h.seat
	h.mu.Unlock()
	if seat == "" {
		return true
	}
	m.mu.Lock()
	others := make([]*host, 0, len(m.hosts))
	for _, other := range m.hosts {
		if other != h {
			others = append(others, other)
		}
	}
	m.mu.Unlock()
	for _, other := range others {
		other.mu.Lock()
		same := other.seat == seat
		other.mu.Unlock()
		if same {
			return false
		}
	}
	return true
}

// startedKeys are the keys of the programs the host already runs for this server.
func (h *host) startedKeys() []string {
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	// A program that is to end is found where it runs, as one a pane holds is.
	keys := append([]string(nil), h.kills...)
	h.mu.Unlock()
	for _, r := range remotes {
		r.mu.Lock()
		if r.started && r.key != "" {
			keys = append(keys, r.key)
		}
		r.mu.Unlock()
	}
	return keys
}

// errMirrorDone ends the link of a mirror whose tmux client is done, so that the link does not try again.
var errMirrorDone = errors.New("tmux ended the mirror: the session ended, or a client detached it")

// Run speaks control mode over one connection.
func (h *host) Run(ctx context.Context, in io.Reader, out io.Writer, up func()) error {
	in = listening{r: in, at: &h.heard}
	if h.cfg.auto() && h.mirror == nil {
		// A host that picked for itself and has neither a gmux nor a tmux says so first.
		first := bufio.NewReader(in)
		if kind, why, ok := bareKind(first); ok {
			return h.runBare(ctx, first, out, up, kind, why)
		}
		in = first
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	h.mu.Lock()
	riding := h.riding != nil
	h.mu.Unlock()
	c := tmuxctl.New(notes{h: h})
	if riding {
		c = tmuxctl.NewChannel(notes{h: h})
	}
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
	h.missed = h.cfg.auto() && h.mirror == nil && !h.spoke && !h.carrying
	h.mu.Unlock()
	if h.mirror != nil {
		// What tmux said of a session it does not have is in the error.
		if err != nil && h.vanished(err.Error()) {
			return errMirrorDone
		}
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
		// A connection that stopped answering is a network failure: no error, so the link starts it again at once.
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

// ServerVar is the format variable in which a gmux says which server it is (Options.ID). tmux and an older gmux leave it empty.
const ServerVar = "gmux_server"

// handshake checks tmux's version and learns gmux's session on the host.
func (h *host) handshake(c *tmuxctl.Client) {
	_ = c.Send(func(r []tmuxctl.Result) {
		if r[0].Err || len(r[0].Lines) == 0 {
			h.fail(c, fmt.Errorf("tmux on %s did not say its version: %s", h.cfg.Name, r[0].Error()))
			return
		}
		fields := append(strings.Split(r[0].Lines[0], "\t"), "", "", "", "", "", "", "", "", "")
		version, session, clipboard := fields[0], fields[1], fields[2] == "on"
		h.stands(fields[3], fields[4])
		// The session is this server's own when it has this server's mark.
		own := fields[5] == h.m.o.Owner
		// A session with no mark in a server of the user's is the user's.
		gmux := strings.HasPrefix(version, "gmux")
		shared := !own && !gmux && (!h.cfg.auto() || path.Base(fields[6]) == "default")
		self := gmux && h.m.o.ID != "" && fields[9] == h.m.o.ID
		// The machine, its tmux server and the session say where this keeper sits.
		seat := ""
		if !gmux && fields[7] != "" && fields[8] != "" {
			seat = strings.Join([]string{fields[7], fields[8], fields[6], session}, "\x00")
		}
		if !gmux && !supported(version) {
			h.fail(c, fmt.Errorf("%s runs tmux %s, and gmux needs tmux %s or later", h.cfg.Name, version, minimumTmux))
			return
		}
		if _, ok := tmuxctl.SessionID(session); !ok {
			h.fail(c, fmt.Errorf("tmux on %s named no session: %q", h.cfg.Name, session))
			return
		}
		if self && h.mirror != nil {
			// A view of a session in its own server is one more session of that server to show.
			h.logf("%s: its gmux is this server, which already has the session %s", h.cfg.Name, h.mirror.target)
			h.mu.Lock()
			h.mirror.exited = true
			h.mu.Unlock()
			h.fail(c, errMirrorDone)
			return
		}
		h.mu.Lock()
		h.version, h.session, h.gmux, h.clipboard, h.spoke, h.misses = version, session, gmux, clipboard, true, 0
		h.self = self
		if h.mirror == nil {
			h.anchor, h.own, h.shared, h.seat = session, own, shared, seat
			if !h.carrying {
				h.inGmux = gmux
			}
		}
		// The connection that carries a channel compresses it.
		riding := h.riding != nil
		h.packed = h.packed || riding && h.client == c
		h.mu.Unlock()
		if gmux && !riding {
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
	}, tmuxctl.Cmd{"display-message", "-p", "#{version}\t#{session_id}\t#{set-clipboard}\t" + standingFormat +
		"\t#{" + keeperMark + "}\t#{socket_path}\t#{host}\t#{pid}\t#{" + ServerVar + "}"})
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
	}, append(append(h.clientFlags("ignore-size,"+h.m.o.pauseFlag()), h.sessionOptions(session)...),
		tmuxctl.Cmd{"list-windows", "-t", session, "-F", windowFormat},
	)...)
}

// sessionOptions are the commands that set gmux's options on its session. A session of the user's gets none.
func (h *host) sessionOptions(session string) []tmuxctl.Cmd {
	h.mu.Lock()
	shared := h.shared
	h.mu.Unlock()
	if shared {
		return nil
	}
	return []tmuxctl.Cmd{
		{"set-option", "-t", session, "history-limit", strconv.Itoa(h.m.o.Scrollback)},
		{"set-option", "-t", session, "destroy-unattached", "off"},
	}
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

// dropped forgets a connection that ended. Its ids name nothing on the next one.
func (h *host) dropped(c *tmuxctl.Client) {
	h.mu.Lock()
	if h.client != c {
		h.mu.Unlock()
		return
	}
	h.client, h.ready, h.end, h.orphans = nil, false, nil, nil
	h.byPane = map[int]*remote{}
	h.closeStreams()
	remotes := append([]*remote(nil), h.remotes...)
	h.mu.Unlock()
	for _, r := range remotes {
		r.unbind()
	}
	h.poke()
	h.carry()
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
	h.leave()
	h.link.Close()
}
