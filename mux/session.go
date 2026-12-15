// session.go holds the session and its windows.

package mux

import (
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
)

// size is the window area of one client.
type size struct {
	cols, rows int
	input      time.Time
	ignored    bool
}

// Session is a set of windows a client attaches to.
type Session struct {
	ID      int
	Name    string
	Created time.Time

	windows []*Window
	// active and last index windows. last is the window shown before the active one, or negative.
	active, last int
	env          []string
	dir          string
	cols, rows   int
	sizes        map[int]size
	used         time.Time
	// gutter is the columns each pane keeps free at its right edge.
	gutter int
	// tabRows is the rows at the top of each tiled pane that hold the tabs of its place.
	tabRows int
	// mirror is set while tmux on a host owns the session's structure.
	mirror *mirror
	// kept is set on a session a gmux on another host keeps a program in.
	kept bool
	// watched is set while a client shows the session. Output and bells that no client sees mark their windows.
	watched atomic.Bool
}

// Window is one screenful of panes.
type Window struct {
	ID   int
	Name string
	// named is set once the user names the window, which stops it following the running program.
	named   bool
	session *Session

	tree   *layout.Tree
	panes  map[layout.ID]*Pane
	active layout.ID
	// previous is the pane that had the focus before the active one.
	previous layout.ID
	zoomed   bool
	frame    layout.Frame
	// key is tmux's id of a mirrored window, and size the size tmux gives it.
	key  string
	size layout.Rect
	// floats are the panes over the tiled ones, the front one last.
	floats []floating

	// activity is set by output in a window nobody looks at.
	activity atomic.Bool
	bell     atomic.Bool
}

// WindowInfo describes a window for a status bar or a listing.
type WindowInfo struct {
	ID       int
	Index    int
	Name     string
	Active   bool
	Activity bool
	Bell     bool
	// Status is the most urgent status of the window's programs.
	Status Status
	Zoomed bool
	Panes  int
	// Hosts are the other hosts the window's programs run on, in order.
	Hosts []string
	// Stale is set while a pane of the window has lost the connection to its host.
	Stale bool
}

// SessionInfo describes a session for a status bar or a listing.
type SessionInfo struct {
	ID       int
	Name     string
	Created  time.Time
	Windows  []WindowInfo
	Attached int
	Cols     int
	Rows     int
	// Host and Target are the host of a mirror and the session's name there. They are empty for this machine.
	Host, Target string
	// On is the host the session belongs to on the bars: the host of a mirror.
	On string
	// Held is set on a session that no pane moves in or out of: a mirror.
	Held bool
}

// info describes the session. The caller holds the lock.
func (s *Session) info() SessionInfo {
	info := SessionInfo{
		ID: s.ID, Name: s.Name, Created: s.Created, Attached: len(s.sizes), Cols: s.cols, Rows: s.rows,
	}
	info.Host, info.Target = s.mirrorOf()
	info.On = info.Host
	if info.On == "" {
		info.On = s.onlyHost()
	}
	info.Held = s.held() != nil
	for i, w := range s.windows {
		window := WindowInfo{
			ID: w.ID, Index: i, Name: w.Name, Active: i == s.active,
			Activity: w.activity.Load(), Bell: w.bell.Load(), Zoomed: w.zoomed, Panes: len(w.panes),
			Status: w.urgent(),
		}
		window.Hosts, window.Stale = w.hosts()
		info.Windows = append(info.Windows, window)
	}
	return info
}

// onlyHost is the one other host every program of the session runs on. It is
// empty when a program runs on this machine, or when the programs run on more
// than one host.
func (s *Session) onlyHost() string {
	only := ""
	for _, w := range s.windows {
		for _, p := range w.panes {
			host := p.backend.Host()
			if host == "" || only != "" && host != only {
				return ""
			}
			only = host
		}
	}
	return only
}

// hosts lists the other hosts the window's programs run on, and whether a link to one is down. The caller holds
// the multiplexer's lock.
func (w *Window) hosts() (hosts []string, stale bool) {
	seen := set.New[string]()
	for _, id := range w.order() {
		p := w.panes[id]
		if p == nil {
			continue
		}
		host := p.backend.Host()
		if host == "" {
			continue
		}
		if !seen.Contains(host) {
			seen.Add(host)
			hosts = append(hosts, host)
		}
		p.mu.Lock()
		state := p.link.State
		p.mu.Unlock()
		stale = stale || state == LinkStale || state == LinkWaiting
	}
	return hosts, stale
}

// window is the session's active window. The caller holds the lock.
func (s *Session) window() *Window {
	if s.active < 0 || s.active >= len(s.windows) {
		return nil
	}
	return s.windows[s.active]
}

// addWindow starts a pane in a new window at the end of the session. The caller holds the lock.
func (m *Mux) addWindow(s *Session, spawn Spawn) (*Window, error) {
	m.nextID.window++
	w := &Window{ID: m.nextID.window, session: s, panes: map[layout.ID]*Pane{}}
	spawn = m.place(s, spawn)
	p, err := m.startPane(w, spawn, s.cols, s.rows)
	if err != nil {
		return nil, err
	}
	id := layout.ID(p.ID)
	w.tree = layout.New(id)
	w.panes[id] = p
	w.active, w.previous = id, id
	w.Name = p.commandName()
	s.windows = append(s.windows, w)
	m.show(s, len(s.windows)-1)
	return w, nil
}

// place settles where a new pane of the session runs. An empty host is the active pane's. An empty directory is
// where the active pane's program is, when it runs on the same host, else where the session started, on this
// machine. The caller holds the lock.
func (m *Mux) place(s *Session, spawn Spawn) Spawn {
	var active *Pane
	if w := s.window(); w != nil {
		active = w.panes[w.active]
	}
	switch spawn.Host {
	case LocalHost:
		spawn.Host = ""
	case "":
		if active != nil {
			spawn.Host = active.backend.Host()
		}
	}
	if spawn.Dir != "" {
		return spawn
	}
	if active != nil && active.backend.Host() == spawn.Host {
		if dir := active.Dir(); dir != "" {
			spawn.Dir = dir
			return spawn
		}
	}
	if spawn.Host == "" {
		spawn.Dir = s.dir
	}
	return spawn
}

// show makes the window at index the session's active one. The caller holds the lock.
func (m *Mux) show(s *Session, index int) {
	if index < 0 || index >= len(s.windows) {
		return
	}
	if index != s.active && s.active >= 0 && s.active < len(s.windows) {
		s.last = s.active
	}
	s.active = index
	for i, w := range s.windows {
		w.setVisible(i == index)
	}
	// arrange takes the marks off the window when a client shows the session.
	w := s.windows[index]
	w.arrange()
	// A pane that other windows show too fits the places now on screen.
	for _, other := range s.windows {
		for _, p := range other.panes {
			if len(p.shownIn()) > 1 {
				p.refit()
			}
		}
	}
}

// NewWindow adds a window to a session and shows it.
func (m *Mux) NewWindow(s *Session, spawn Spawn) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.alive(s) {
		return fmt.Errorf("the session has ended")
	}
	if s.mirror != nil {
		s.mirror.Authority.NewWindow()
		return nil
	}
	if _, err := m.addWindow(s, spawn); err != nil {
		return err
	}
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}

// SelectWindow shows the window at index.
func (m *Mux) SelectWindow(s *Session, index int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if index < 0 || index >= len(s.windows) || index == s.active {
		return
	}
	m.show(s, index)
	m.shown(s)
	m.emit(Event{Kind: Changed, Session: s})
}

// shown tells tmux which window of a mirrored session is on screen. The caller holds the lock.
func (m *Mux) shown(s *Session) {
	if w := s.window(); s.mirror != nil && w != nil && w.key != "" {
		s.mirror.Authority.SelectWindow(w.key)
	}
}

// StepWindow shows the window step places after the active one, wrapping at both ends.
func (m *Mux) StepWindow(s *Session, step int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(s.windows)
	if n < 2 {
		return
	}
	m.show(s, ((s.active+step)%n+n)%n)
	m.shown(s)
	m.emit(Event{Kind: Changed, Session: s})
}

// LastWindow shows the window that was active before this.
func (m *Mux) LastWindow(s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.last < 0 || s.last >= len(s.windows) || s.last == s.active {
		return
	}
	m.show(s, s.last)
	m.shown(s)
	m.emit(Event{Kind: Changed, Session: s})
}

// MoveWindow moves the window at index from to index to, and the windows between shift to make room.
func (m *Mux) MoveWindow(s *Session, from, to int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(s.windows)
	if from < 0 || from >= n || to < 0 || to >= n || from == to {
		return
	}
	active, last := s.window(), (*Window)(nil)
	if s.last >= 0 && s.last < n {
		last = s.windows[s.last]
	}
	w := s.windows[from]
	if s.mirror != nil {
		// tmux moves a window by swapping it with each neighbour on the way.
		step := 1
		if to < from {
			step = -1
		}
		for i := from; i != to; i += step {
			s.mirror.Authority.SwapWindows(s.windows[i].key, s.windows[i+step].key)
		}
	}
	s.windows = append(s.windows[:from], s.windows[from+1:]...)
	s.windows = append(s.windows[:to], append([]*Window{w}, s.windows[to:]...)...)
	s.active, s.last = s.indexOf(active), s.indexOf(last)
	m.emit(Event{Kind: Changed, Session: s})
}

// indexOf is where a window sits in the session, or negative. The caller holds the lock.
func (s *Session) indexOf(w *Window) int {
	for i, other := range s.windows {
		if other == w {
			return i
		}
	}
	return -1
}

// RenameWindow names the window at index. An empty name lets it follow the running program again.
func (m *Mux) RenameWindow(s *Session, index int, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if index < 0 || index >= len(s.windows) {
		return
	}
	w := s.windows[index]
	if s.mirror != nil && name != "" {
		s.mirror.Authority.RenameWindow(w.key, name)
	}
	w.named = name != ""
	if w.named {
		w.Name = name
	} else if p := w.panes[w.active]; p != nil {
		w.Name = p.commandName()
	}
	m.emit(Event{Kind: Changed, Session: s})
}

// KillWindow ends every program of the window at index.
func (m *Mux) KillWindow(s *Session, index int) {
	m.mu.Lock()
	if index < 0 || index >= len(s.windows) {
		m.mu.Unlock()
		return
	}
	w := s.windows[index]
	var panes, shared []*Pane
	for _, p := range w.panes {
		if len(p.shownIn()) > 1 {
			shared = append(shared, p)
		} else {
			panes = append(panes, p)
		}
	}
	// A pane that other windows show too only leaves this, and keeps running there.
	ended := false
	for _, p := range shared {
		ended = m.takeOut(w, p) || ended
		p.setWindows(slices.DeleteFunc(slices.Clone(p.shownIn()), func(other *Window) bool { return other == w })...)
		p.visible.Store(p.seen())
		p.refit()
	}
	m.mu.Unlock()
	for _, p := range shared {
		p.tell(Event{Kind: Changed})
	}
	if ended {
		m.emit(Event{Kind: Ended, Session: s})
	} else if len(shared) > 0 {
		m.emit(Event{Kind: Changed, Session: s})
	}
	// Each pane leaves the window as its program ends, and the last one takes the window with it.
	for _, p := range panes {
		p.close()
	}
}

// removeWindow takes a window with no panes out of its session. It reports whether the session ended with it. The
// caller holds the lock.
func (m *Mux) removeWindow(w *Window) (ended bool) {
	s := w.session
	index := s.indexOf(w)
	if index < 0 {
		return false
	}
	active, last := s.window(), (*Window)(nil)
	if s.last >= 0 && s.last < len(s.windows) {
		last = s.windows[s.last]
	}
	s.windows = append(s.windows[:index], s.windows[index+1:]...)
	if len(s.windows) == 0 {
		m.dropSession(s)
		return true
	}
	s.last = s.indexOf(last)
	if active != w {
		s.active = s.indexOf(active)
		return false
	}
	// The window on screen went: the shown before it comes back, else its neighbour.
	next := s.last
	if next < 0 {
		next = min(index, len(s.windows)-1)
	}
	s.active, s.last = -1, -1
	m.show(s, next)
	return false
}

// setVisible tells the window's panes whether a client can see them.
func (w *Window) setVisible(visible bool) {
	for id, p := range w.panes {
		p.visible.Store((visible && !w.hidden(id)) || p.seen())
	}
}

// seen reports whether a window that shows the pane is the one its session shows. The caller holds the lock.
func (p *Pane) seen() bool {
	for _, w := range p.shownIn() {
		if w.session.window() == w && !w.hidden(layout.ID(p.ID)) {
			return true
		}
	}
	return false
}

// arrange lays the panes out in the session's area and sizes each pane's terminal to its place. The caller holds
// the lock.
func (w *Window) arrange() {
	area := w.session.area()
	if !w.size.Empty() {
		// tmux sizes a mirrored window, and its panes take the cells tmux gives them.
		area = w.size
	}
	if w.zoomed {
		w.frame = layout.Frame{Area: area, Panes: []layout.Placed{{ID: w.active, Rect: area}}}
	} else {
		w.tree.TabRows = w.session.tabRows
		w.frame = w.tree.Layout(area)
	}
	for _, placed := range w.frame.Panes {
		if p := w.panes[placed.ID]; p != nil && !placed.Rect.Empty() {
			cols, rows := w.session.inside(placed.Rect)
			w.fit(p, cols, rows)
		}
	}
	w.arrangeFloats(area)
	w.syncTabs()
}

// inside is the size of the terminal of a tiled pane that takes some cells:
// the cells less the gutter.
func (s *Session) inside(r layout.Rect) (cols, rows int) {
	return max(1, r.W-s.gutter), max(1, r.H)
}

// fit sizes a pane's terminal to its place in this window.
func (w *Window) fit(p *Pane, cols, rows int) {
	if len(p.shownIn()) < 2 {
		p.resize(cols, rows)
		return
	}
	p.refit()
}

// refit sizes a pane that several windows show to the smallest of its places on screen. With none on screen, its
// place in its own window decides. The caller holds the lock.
func (p *Pane) refit() {
	cols, rows, found := 0, 0, false
	for _, w := range p.shownIn() {
		if w.session.window() != w {
			continue
		}
		if c, r, ok := w.cells(p); ok {
			if !found {
				cols, rows = c, r
			}
			cols, rows, found = min(cols, c), min(rows, r), true
		}
	}
	if !found {
		if cols, rows, found = p.window.cells(p); !found {
			return
		}
	}
	p.resize(cols, rows)
}

// cells is the size of a pane's terminal at its place in the window, from the last layout. The caller holds the
// lock.
func (w *Window) cells(p *Pane) (cols, rows int, ok bool) {
	id := layout.ID(p.ID)
	if r, placed := w.frame.Pane(id); placed && !r.Empty() {
		cols, rows := w.session.inside(r)
		return cols, rows, true
	}
	if i := w.floatAt(id); i >= 0 && !w.zoomed {
		r := w.floats[i].rect
		return max(1, r.W-2*floatBorder-w.session.gutter), max(1, r.H-2*floatBorder), true
	}
	return 0, 0, false
}
