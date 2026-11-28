// mirror.go holds a mirrored session: a tmux session on a host, shown with tmux's own windows and splits. tmux owns
// its structure. A change the user makes goes to tmux, and the session takes the structure tmux reports back.

package mux

import (
	"errors"
	"fmt"
	"time"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// Authority owns the structure of a mirrored session. Its methods queue a command for tmux and never block: they
// run under the multiplexer's lock.
type Authority interface {
	Split(pane string, dir layout.Dir)
	NewWindow()
	SelectWindow(window string)
	SelectPane(pane string)
	Zoom(pane string)
	Swap(a, b string)
	// Layout gives a window the shape of cells whose ids are pane numbers in tmux.
	Layout(window string, cells layout.Cell)
	SwapWindows(a, b string)
	RenameWindow(window, name string)
	// Size tells tmux how big the session's area is on this side.
	Size(cols, rows int)
	// Detach stops the mirror. The tmux session keeps running.
	Detach()
}

// Mirror describes a mirrored session.
type Mirror struct {
	Name string
	Host string
	// Target is the session the mirror shows on its host.
	Target    string
	Authority Authority
	// NewPane makes the backend of a pane tmux has, by its number there. It runs under the lock and never blocks.
	NewPane func(number int, sink Sink) (Backend, error)
	// Waiting makes the backend of the pane a mirror shows before tmux reports its structure: the link's state.
	Waiting func(sink Sink) Backend
}

// Structure is what tmux reports of a session: its windows in order, and the one on screen.
type Structure struct {
	Windows []MirrorWindow
	Active  int
}

// MirrorWindow is one window tmux reports. The ids of Layout's panes are their numbers in tmux.
type MirrorWindow struct {
	Key    string
	Name   string
	Layout layout.Cell
	Zoomed bool
	Active int
}

// mirror is what a session keeps of the tmux session it shows.
type mirror struct {
	Mirror
	panes map[int]*Pane
	// waiting is the pane shown until tmux reports the structure.
	waiting *Pane
}

// paneKey is how tmux names a pane by its number.
func paneKey(number int) string { return fmt.Sprintf("%%%d", number) }

// number is the pane's number in the tmux session the pane's session mirrors, or negative.
func (s *Session) number(p *Pane) int {
	if s.mirror == nil || p == nil {
		return -1
	}
	for n, other := range s.mirror.panes {
		if other == p {
			return n
		}
	}
	return -1
}

// NewMirror makes a mirrored session. It shows the link's state in one pane until tmux reports the structure.
func (m *Mux) NewMirror(opts Mirror) (*Session, error) {
	if opts.Authority == nil || opts.NewPane == nil || opts.Waiting == nil {
		return nil, errors.New("a mirror needs its authority and its panes")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID.session++
	s := &Session{
		ID: m.nextID.session, Name: m.freeName(opts.Name), Created: time.Now(),
		cols: DefaultCols, rows: DefaultRows, sizes: map[int]size{}, active: -1, last: -1,
		mirror: &mirror{Mirror: opts, panes: map[int]*Pane{}},
	}
	m.nextID.window++
	w := &Window{ID: m.nextID.window, Name: opts.Host, named: true, session: s, panes: map[layout.ID]*Pane{}}
	p := m.newPane(w, s.cols, s.rows, "", opts.Host)
	p.mu.Lock()
	p.attach(opts.Waiting(p))
	p.link = LinkInfo{Host: opts.Host, State: LinkStarting, Since: time.Now()}
	p.mu.Unlock()
	p.run()
	id := layout.ID(p.ID)
	w.tree = layout.New(id)
	w.panes[id] = p
	w.active, w.previous = id, id
	s.windows = []*Window{w}
	s.mirror.waiting = p
	m.sessions = append(m.sessions, s)
	m.show(s, 0)
	m.emit(Event{Kind: Changed, Session: s})
	return s, nil
}

// SetStructure gives a mirrored session the structure tmux reports. A pane tmux still has keeps its screen. A
// pane tmux no longer has leaves. A session tmux reports no window for ends.
func (m *Mux) SetStructure(s *Session, st Structure) error {
	m.mu.Lock()
	if !m.alive(s) || s.mirror == nil {
		m.mu.Unlock()
		return errors.New("the session has ended")
	}
	var problems []error
	old := map[string]*Window{}
	for _, w := range s.windows {
		old[w.key] = w
	}
	used := map[int]bool{}
	var windows []*Window
	for _, mw := range st.Windows {
		w, err := m.mirrorWindow(s, old[mw.Key], mw, used)
		if err != nil {
			problems = append(problems, fmt.Errorf("window %s: %w", mw.Key, err))
			continue
		}
		windows = append(windows, w)
	}
	var gone []*Pane
	for n, p := range s.mirror.panes {
		if !used[n] {
			gone = append(gone, p)
			delete(s.mirror.panes, n)
		}
	}
	if w := s.mirror.waiting; w != nil && len(windows) > 0 {
		gone = append(gone, w)
		s.mirror.waiting = nil
	}
	ended := false
	if len(windows) > 0 {
		active := s.window()
		s.windows = windows
		s.active, s.last = -1, s.indexOf(active)
		m.show(s, max(0, min(st.Active, len(windows)-1)))
	} else if s.mirror.waiting == nil {
		m.dropSession(s)
		ended = true
	}
	m.mu.Unlock()
	for _, p := range gone {
		p.backend.Release()
	}
	if ended {
		m.emit(Event{Kind: Ended, Session: s})
	} else {
		m.emit(Event{Kind: Changed, Session: s})
	}
	return errors.Join(problems...)
}

// mirrorWindow makes or updates one window of a mirrored session. The caller holds the lock.
func (m *Mux) mirrorWindow(s *Session, w *Window, mw MirrorWindow, used map[int]bool) (*Window, error) {
	if w == nil {
		m.nextID.window++
		w = &Window{ID: m.nextID.window, key: mw.Key, session: s, panes: map[layout.ID]*Pane{}}
	}
	w.Name, w.named, w.zoomed = mw.Name, true, mw.Zoomed
	w.size = layout.Rect{W: mw.Layout.W, H: mw.Layout.H}
	panes := map[layout.ID]*Pane{}
	cells, err := m.mirrorCells(s, w, mw.Layout, panes, used)
	if err != nil {
		return nil, err
	}
	tree, err := layout.Build(cells)
	if err != nil {
		return nil, err
	}
	w.tree, w.panes = tree, panes
	for _, p := range panes {
		p.visible.Store(false)
	}
	w.active = layout.ID(-1)
	if p := s.mirror.panes[mw.Active]; p != nil && panes[layout.ID(p.ID)] == p {
		w.active = layout.ID(p.ID)
	}
	if w.active < 0 || w.panes[w.active] == nil {
		w.active = tree.Panes()[0]
	}
	if w.panes[w.previous] == nil {
		w.previous = w.active
	}
	return w, nil
}

// mirrorCells relabels the cells of a tmux layout from pane numbers to the panes that show them, and makes the
// panes that are new. The caller holds the lock.
func (m *Mux) mirrorCells(s *Session, w *Window, c layout.Cell, panes map[layout.ID]*Pane, used map[int]bool) (layout.Cell, error) {
	if len(c.Kids) == 0 {
		n := int(c.ID)
		if used[n] {
			return c, fmt.Errorf("tmux reported the pane %s twice", paneKey(n))
		}
		used[n] = true
		p := s.mirror.panes[n]
		if p == nil {
			var err error
			if p, err = m.mirrorPane(s, w, n, c.W, c.H); err != nil {
				return c, err
			}
			s.mirror.panes[n] = p
		}
		// A pane tmux moved to another window moves with it.
		if p.window != w {
			if p.window != nil {
				delete(p.window.panes, layout.ID(p.ID))
			}
			p.window = w
		}
		panes[layout.ID(p.ID)] = p
		c.ID = layout.ID(p.ID)
		return c, nil
	}
	kids := make([]layout.Cell, len(c.Kids))
	for i, kid := range c.Kids {
		var err error
		if kids[i], err = m.mirrorCells(s, w, kid, panes, used); err != nil {
			return c, err
		}
	}
	c.Kids = kids
	return c, nil
}

// mirrorPane makes the pane that shows a pane of tmux. The caller holds the lock.
func (m *Mux) mirrorPane(s *Session, w *Window, number, cols, rows int) (*Pane, error) {
	p := m.newPane(w, max(1, cols), max(1, rows), "", s.mirror.Host)
	p.mu.Lock()
	backend, err := s.mirror.NewPane(number, p)
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	p.attach(backend)
	p.link = LinkInfo{Host: s.mirror.Host, State: LinkUp, Since: time.Now()}
	p.mu.Unlock()
	p.run()
	return p, nil
}

// Mirrored reports whether tmux owns the session's structure.
func (m *Mux) Mirrored(s *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return s.mirror != nil
}

// tell passes a change the user made to the active window of a mirrored session on to tmux. The caller holds the
// lock.
func (m *Mux) tell(s *Session, w *Window, change mirrorChange) {
	if s.mirror == nil || w == nil || w.key == "" {
		return
	}
	auth := s.mirror.Authority
	active := paneKey(s.number(w.panes[w.active]))
	switch change {
	case focusChanged:
		auth.SelectPane(active)
	case zoomChanged:
		auth.Zoom(active)
	case shapeChanged:
		auth.Layout(w.key, s.tmuxCells(w.tree.Cells(w.frame.Area)))
	}
}

// tmuxCells relabels cells from the panes that show them to their numbers in tmux. The caller holds the lock.
func (s *Session) tmuxCells(c Cell) Cell {
	if len(c.Kids) == 0 {
		for n, p := range s.mirror.panes {
			if layout.ID(p.ID) == c.ID {
				c.ID = layout.ID(n)
			}
		}
		return c
	}
	kids := make([]Cell, len(c.Kids))
	for i, kid := range c.Kids {
		kids[i] = s.tmuxCells(kid)
	}
	c.Kids = kids
	return c
}

// Cell is a pane or a split of a window, at the cells it takes.
type Cell = layout.Cell

// mirrorChange is a kind of change tell passes on.
type mirrorChange int

const (
	focusChanged mirrorChange = iota
	zoomChanged
	shapeChanged
)
