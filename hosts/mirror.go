// mirror.go holds a mirror: a link that attaches to a tmux session the user already has on a host. It shows it
// with tmux's own windows and splits. gmux changes nothing on that session that the user did not ask for.

package hosts

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

const (
	// mirrorWindowFormat and mirrorPaneFormat describe a mirrored session's structure, one line for each window or pane.
	mirrorWindowFormat = "#{window_id}\t#{window_active}\t#{window_zoomed_flag}\t#{window_layout}\t" + innerFormat +
		"\t#{" + tagOption + "}\t#{window_name}"
	mirrorPaneFormat = "#{pane_id}\t#{pane_active}\t#{window_id}"
	// gmuxWindowFormat adds what only a gmux host has, before the name: the floating panes, the gutter, the tabs of
	// each place. The rows the tabs take.
	gmuxWindowFormat = "#{window_id}\t#{window_active}\t#{window_zoomed_flag}\t#{window_layout}\t#{" +
		tmuxctl.FloatsVar + "}\t#{" + tmuxctl.GutterVar + "}\t#{" + tmuxctl.TabsVar + "}\t#{" + tmuxctl.TabRowsVar + "}\t#{" + tmuxctl.TreeVar +
		"}\t#{window_name}"
	// sessionsWait bounds how long a listing of a host's sessions waits for the host.
	sessionsWait = 10 * time.Second
)

// mirrorTarget is what a host that mirrors a session keeps of it.
type mirrorTarget struct {
	target  string
	mx      *mux.Mux
	session *mux.Session
	// refreshing is set while a read of the structure is out, and again while another must follow it.
	refreshing, again bool
	// exited is set once tmux said the client is done: the session ended, or someone detached it.
	exited bool
}

// Mirror shows a tmux session of a host in a new session of a multiplexer. The session shows the link until tmux
// reports the structure. Closing it detaches, and the tmux session keeps running.
func (m *Manager) Mirror(mx *mux.Mux, name, target string) (*mux.Session, error) {
	if target == "" {
		return nil, errors.New("name the session to show")
	}
	cfg, err := m.find(name)
	if err != nil {
		return nil, err
	}
	if err := cfg.Check(); err != nil {
		return nil, err
	}
	cfg = m.mastered(cfg)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("the server is closing")
	}
	m.mu.Unlock()
	h := newHost(m, cfg)
	h.mirror = &mirrorTarget{target: target, mx: mx}
	a := authority{h: h}
	opts := mux.Mirror{
		Name: target, Host: name, Target: target, Authority: a, NewPane: h.mirrorPane, Waiting: h.waitingPane,
	}
	if cfg.Gmux {
		opts.Floats = a
		opts.Tabs = a
	}
	s, err := mx.NewMirror(opts)
	if err != nil {
		h.close()
		return nil, err
	}
	h.mu.Lock()
	h.mirror.session = s
	h.mu.Unlock()
	m.mu.Lock()
	m.mirrors = append(m.mirrors, h)
	m.mu.Unlock()
	h.connect()
	return s, nil
}

// waitingPane is the pane a mirror shows until tmux reports the structure. It shows the link and its console.
func (h *host) waitingPane(sink mux.Sink) mux.Backend {
	r := newRemote(h, "", mux.RemoteSpawn{}, sink)
	r.started = true
	h.add(r)
	return r
}

// mirrorPane is the backend of a pane of the mirrored session. It runs under the multiplexer's lock.
func (h *host) mirrorPane(number int, sink mux.Sink) (mux.Backend, error) {
	r := newRemote(h, "", mux.RemoteSpawn{}, sink)
	r.started = true
	h.add(r)
	if c := h.current(); c != nil {
		h.bind(r, "", "%"+strconv.Itoa(number), nil)
		r.resyncOn(c)
	}
	return r, nil
}

// prepareMirror sets what a mirror needs on its own client, and reads the structure. It sets nothing on the session.
func (h *host) prepareMirror(c *tmuxctl.Client) {
	h.mu.Lock()
	t := h.mirror
	h.mu.Unlock()
	// A client with no size takes no part in how tmux sizes the windows.
	cmds := h.clientFlags(h.m.o.pauseFlag())
	if info, ok := t.mx.Info(t.session); ok && info.Attached > 0 {
		cmds = append(cmds, tmuxctl.Cmd{"refresh-client", "-C", strconv.Itoa(info.Cols) + "x" + strconv.Itoa(info.Rows)})
	}
	_ = c.Send(func(r []tmuxctl.Result) {
		for _, result := range r {
			if result.Err {
				h.fail(c, fmt.Errorf("tmux on %s refused the mirror's client settings: %s", h.cfg.Name, result.Error()))
				return
			}
		}
		h.mu.Lock()
		h.ready = h.client == c
		h.mu.Unlock()
		h.poke()
		h.refreshStructure(c)
		go h.beat(c, h.sessionID())
	}, append(cmds, tmuxctl.Cmd{"display-message", "-p", "gmux"})...)
}

// mirrorSession is the session here that shows the mirror.
func (h *host) mirrorSession() *mux.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.mirror.session
}

func (h *host) sessionID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.session
}

// refreshStructure reads the windows and panes of the mirrored session, and gives the session what it read. A
// change that arrives while a read is out reads again after it.
func (h *host) refreshStructure(c *tmuxctl.Client) {
	h.mu.Lock()
	t := h.mirror
	if t.refreshing {
		t.again = true
		h.mu.Unlock()
		return
	}
	t.refreshing = true
	session, gmux := h.session, h.gmux
	h.mu.Unlock()
	format := mirrorWindowFormat
	if gmux {
		format = gmuxWindowFormat
	}
	err := c.Send(func(r []tmuxctl.Result) {
		st, numbers, err := structure(r, gmux, h.m.holder(h.cfg.Name))
		if err == nil {
			h.rebindMirror(c, numbers)
			err = t.mx.SetStructure(t.session, st)
		}
		if err != nil {
			h.logf("%s: cannot show %s: %v", h.cfg.Name, t.target, err)
		}
		h.mu.Lock()
		t.refreshing = false
		again := t.again
		t.again = false
		h.mu.Unlock()
		if again {
			h.refreshStructure(c)
		}
	},
		tmuxctl.Cmd{"list-windows", "-t", session, "-F", format},
		tmuxctl.Cmd{"list-panes", "-s", "-t", session, "-F", mirrorPaneFormat},
	)
	if err != nil {
		h.mu.Lock()
		t.refreshing = false
		h.mu.Unlock()
	}
}

// rebindMirror binds the panes a mirror already shows to a new connection, by their numbers in tmux. A number names
// the same pane for as long as the tmux server runs.
func (h *host) rebindMirror(c *tmuxctl.Client, numbers []int) {
	for _, n := range numbers {
		h.mu.Lock()
		var found *remote
		for _, r := range h.remotes {
			r.mu.Lock()
			match := !r.bound && r.paneNumber == n && r.pane != ""
			r.mu.Unlock()
			if match {
				found = r
				break
			}
		}
		h.mu.Unlock()
		if found != nil {
			h.bind(found, "", "%"+strconv.Itoa(n), nil)
			found.resyncOn(c)
		}
	}
}

// structure reads what tmux said of a session's windows and panes. A gmux host also says where its floating panes
// are. A window of a tmux that is gmux's own is left out, and so is one that held reports: a pane shows it already.
func structure(r []tmuxctl.Result, gmux bool, held func(tag string) bool) (mux.Structure, []int, error) {
	if len(r) != 2 || r[0].Err || r[1].Err {
		return mux.Structure{}, nil, fmt.Errorf("tmux did not list the session: %s %s", r[0].Error(), r[1].Error())
	}
	active := map[string]int{}
	var numbers []int
	for _, line := range r[1].Lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			continue
		}
		n, ok := tmuxctl.PaneID(fields[0])
		if !ok {
			continue
		}
		numbers = append(numbers, n)
		if fields[1] == "1" {
			active[fields[2]] = n
		}
	}
	n := 7
	if gmux {
		n = 10
	}
	var st mux.Structure
	for _, line := range r[0].Lines {
		fields := strings.SplitN(line, "\t", n)
		if len(fields) != n {
			continue
		}
		if !gmux && (fields[4] == "1" || fields[5] != "" && held != nil && held(fields[5])) {
			continue
		}
		cells, err := tmuxctl.ParseLayout(fields[3])
		if err != nil {
			return mux.Structure{}, nil, fmt.Errorf("window %s: %w", fields[0], err)
		}
		if fields[1] == "1" {
			st.Active = len(st.Windows)
		}
		w := mux.MirrorWindow{
			Key: fields[0], Name: fields[n-1], Layout: cells, Zoomed: fields[2] == "1", Active: active[fields[0]],
		}
		if gmux {
			floats, err := tmuxctl.ParseFloats(fields[4])
			if err != nil {
				return mux.Structure{}, nil, fmt.Errorf("window %s: %w", fields[0], err)
			}
			for _, f := range floats {
				w.Floats = append(w.Floats, mux.MirrorFloat{Pane: f.Pane, Rect: f.Rect})
			}
			// An older gmux says nothing here, and its mirror keeps no gutter. Anything else must be a number.
			if fields[5] != "" {
				if st.Gutter, err = strconv.Atoi(fields[5]); err != nil {
					return mux.Structure{}, nil, fmt.Errorf("window %s: the gutter is not a number: %q", fields[0], fields[5])
				}
			}
			// An older gmux has no tabs, and says nothing in these fields.
			places, err := tmuxctl.ParseTabs(fields[6])
			if err != nil {
				return mux.Structure{}, nil, fmt.Errorf("window %s: %w", fields[0], err)
			}
			for _, place := range places {
				stack := mux.SavedStack{Shown: layout.ID(place.Shown)}
				for _, pane := range place.Panes {
					stack.Tabs = append(stack.Tabs, layout.ID(pane))
				}
				w.Stacks = append(w.Stacks, stack)
			}
			if fields[7] != "" {
				if st.TabRows, err = strconv.Atoi(fields[7]); err != nil {
					return mux.Structure{}, nil, fmt.Errorf("window %s: the rows of the tabs are not a number: %q", fields[0], fields[7])
				}
			}
			// An older gmux says nothing here, and its mirror has the tabs of the field before only.
			if fields[8] != "" {
				var tree layout.Node
				if err := json.Unmarshal([]byte(fields[8]), &tree); err != nil {
					return mux.Structure{}, nil, fmt.Errorf("window %s: the layout is not read: %w", fields[0], err)
				}
				w.Tree = &tree
			}
		}
		st.Windows = append(st.Windows, w)
	}
	return st, numbers, nil
}

// mirrorNote takes a notification of a mirror. A change of structure reads the structure again.
func (h *host) mirrorNote(name, rest string) bool {
	switch name {
	case "session-renamed":
		h.renamed(rest)
		return true
	case "session-changed":
		// tmux moved this client to another session: the one it showed ended. A client that attaches hears of
		// its own session first, before it knows the id.
		if id, _, _ := strings.Cut(rest, " "); h.movedFrom(id) {
			h.mu.Lock()
			h.mirror.exited = true
			h.mu.Unlock()
			if c := h.current(); c != nil {
				h.fail(c, errMirrorDone)
			}
		}
		return true
	case "layout-change", "window-add", "window-close", "unlinked-window-close", "window-renamed",
		"session-window-changed", "window-pane-changed", "unlinked-window-add":
		if c := h.connection(); c != nil {
			h.refreshStructure(c)
		}
		return true
	case "sessions-changed":
		// An old tmux says no more than this when the mirrored session ends, and keeps the client.
		if c := h.connection(); c != nil {
			h.checkSession(c)
		}
		return true
	case "exit":
		h.mu.Lock()
		h.mirror.exited = true
		h.mu.Unlock()
		return true
	}
	return false
}

// movedFrom reports whether a session id is another than that of the session
// this connection attached to.
func (h *host) movedFrom(id string) bool {
	mine := h.sessionID()
	return mine != "" && id != "" && id != mine
}

// renamed takes the new name of a session of the host: its id and its name. The mirror of that session follows
// it, so the next connection attaches to the session by the name it has now.
func (h *host) renamed(rest string) {
	id, name, ok := strings.Cut(rest, " ")
	if _, isID := tmuxctl.SessionID(id); !ok || !isID {
		// A tmux that says only the name says it of the session of this client.
		id, name = h.sessionID(), rest
	}
	if id != h.sessionID() || name == "" {
		return
	}
	h.mu.Lock()
	t := h.mirror
	old := t.target
	t.target = name
	h.mu.Unlock()
	if old != name {
		h.logf("%s: its session %s is named %s now", h.cfg.Name, old, name)
		t.mx.RenameMirror(t.session, name)
	}
}

// goneMarks are the texts of a server that runs and no longer has the session a mirror shows.
var goneMarks = []string{"can't find session", "has no session named"}

// vanished ends a mirror whose host says that the session is gone. A session that comes back shows again.
func (h *host) vanished(message string) bool {
	found := false
	for _, mark := range goneMarks {
		found = found || strings.Contains(message, mark)
	}
	if !found {
		return false
	}
	h.mu.Lock()
	t := h.mirror
	done := t.exited
	t.exited = true
	h.mu.Unlock()
	if done {
		return true
	}
	h.logf("%s: its session %s is gone (%s): closing the view of it", h.cfg.Name, t.target, message)
	h.m.forgot(h.cfg.Name, t.target)
	go t.mx.KillSession(t.session)
	return true
}

// checkSession asks tmux whether the mirrored session is still there, and ends the mirror when it is not.
func (h *host) checkSession(c *tmuxctl.Client) {
	session := h.sessionID()
	if session == "" {
		return
	}
	_ = c.Send(func(r []tmuxctl.Result) {
		if !r[0].Err {
			return
		}
		h.mu.Lock()
		h.mirror.exited = true
		h.mu.Unlock()
		h.fail(c, errMirrorDone)
	}, tmuxctl.Cmd{"has-session", "-t", session})
}

// endMirror ends the session of a mirror whose tmux client is done. It runs on a goroutine of its own: closing the
// session closes the link that called it.
func (h *host) endMirror() {
	h.mu.Lock()
	t := h.mirror
	h.mu.Unlock()
	h.logf("%s: tmux ended the mirror of %s", h.cfg.Name, t.target)
	go t.mx.KillSession(t.session)
}

// authority passes the changes a user makes to a mirrored session on to tmux.
type authority struct{ h *host }

func (a authority) send(cmds ...tmuxctl.Cmd) {
	c := a.h.connection()
	if c == nil {
		a.h.logf("%s: out of reach, so tmux did not get: %v", a.h.cfg.Name, cmds)
		return
	}
	_ = c.Send(func(r []tmuxctl.Result) {
		for _, result := range r {
			if result.Err {
				a.h.logf("%s: tmux refused a change: %s", a.h.cfg.Name, result.Error())
			}
		}
	}, cmds...)
}

func (a authority) Split(pane string, dir layout.Dir) {
	flag := "-v"
	if dir == layout.Columns {
		flag = "-h"
	}
	a.send(tmuxctl.Cmd{"split-window", flag, "-t", pane, "-c", "#{pane_current_path}"})
}

func (a authority) NewWindow() {
	a.send(tmuxctl.Cmd{"new-window", "-t", a.h.sessionID() + ":", "-c", "#{pane_current_path}"})
}

func (a authority) SelectWindow(window string) { a.send(tmuxctl.Cmd{"select-window", "-t", window}) }

func (a authority) SelectPane(pane string) { a.send(tmuxctl.Cmd{"select-pane", "-t", pane}) }

func (a authority) Zoom(pane string) { a.send(tmuxctl.Cmd{"resize-pane", "-Z", "-t", pane}) }

func (a authority) Swap(x, y string) { a.send(tmuxctl.Cmd{"swap-pane", "-s", x, "-t", y}) }

func (a authority) Layout(window string, cells layout.Cell) {
	a.send(tmuxctl.Cmd{"select-layout", "-t", window, tmuxctl.FormatLayout(cells)})
}

func (a authority) SwapWindows(x, y string) {
	a.send(tmuxctl.Cmd{"swap-window", "-d", "-s", x, "-t", y})
}

func (a authority) RenameWindow(window, name string) {
	a.send(tmuxctl.Cmd{"rename-window", "-t", window, "--", name})
}

func (a authority) Size(cols, rows int) {
	a.send(tmuxctl.Cmd{"refresh-client", "-C", strconv.Itoa(cols) + "x" + strconv.Itoa(rows)})
}

func (a authority) Float(window string) { a.send(tmuxctl.NewFloat(window)) }

func (a authority) ToggleFloat(pane string) { a.send(tmuxctl.ToggleFloat(pane)) }

func (a authority) MoveFloat(pane string, rect layout.Rect) { a.send(tmuxctl.MoveFloat(pane, rect)) }

func (a authority) NewTab(pane string) { a.send(tmuxctl.NewTab(pane)) }

func (a authority) MoveTab(pane, target string, place mux.Place, index int) {
	if int(place) < len(tmuxctl.TabPlaces) {
		a.send(tmuxctl.MoveTab(pane, target, tmuxctl.TabPlaces[place], index))
	}
}

// Detach closes the mirror's link: its tmux client leaves, and the session keeps running.
func (a authority) Detach() {
	m := a.h.m
	m.mu.Lock()
	for i, h := range m.mirrors {
		if h == a.h {
			m.mirrors = append(m.mirrors[:i], m.mirrors[i+1:]...)
			break
		}
	}
	m.mu.Unlock()
	go a.h.close()
}

// MirrorAll shows each tmux session of a host that no session of the multiplexer shows yet. It asks the host for
// its list first, and waits for it.
func (m *Manager) MirrorAll(mx *mux.Mux, name string) ([]*mux.Session, error) {
	// The links there are to the host try again at once, those the user stopped too.
	m.connectLinks(name)
	names, err := m.Sessions(name)
	if err != nil {
		return nil, err
	}
	shown := set.New[string]()
	for _, info := range mx.List() {
		if info.Host == name {
			shown.Add(info.Target)
		}
	}
	var made []*mux.Session
	for _, target := range names {
		if shown.Contains(target) {
			continue
		}
		s, err := m.Mirror(mx, name, target)
		if err != nil {
			return made, err
		}
		made = append(made, s)
	}
	return made, nil
}
