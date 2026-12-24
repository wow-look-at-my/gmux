// mirror.go holds a mirrored session: a tmux session on a host, shown with tmux's own windows and splits. tmux owns
// its structure. A change the user makes goes to tmux, and the session takes the structure tmux reports back.

package mux

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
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

// FloatAuthority floats the panes of a mirrored session whose host has
// floating panes. A gmux has them, and tmux has none.
type FloatAuthority interface {
	// Float starts a program in a new floating pane of a window.
	Float(window string)
	// ToggleFloat floats a pane, or tiles a floating one.
	ToggleFloat(pane string)
	// MoveFloat puts a floating pane at cells of its window, frame included.
	MoveFloat(pane string, rect layout.Rect)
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
	// Floats floats panes on a host that has floating panes. It is nil for tmux.
	Floats FloatAuthority
	// Tabs moves the tabs of a host that has them. It is nil for tmux.
	Tabs TabAuthority
}

// Structure is what tmux reports of a session: its windows in order, and the one on screen.
type Structure struct {
	Windows []MirrorWindow
	Active  int
	// Gutter is the columns at the right edge of each pane that its terminal there does not use. tmux has none.
	Gutter int
	// TabRows is the rows at the top of each tiled pane that hold its tabs there. tmux has none.
	TabRows int
}

// MirrorWindow is one window tmux reports. The ids of Layout's panes are their numbers in tmux.
type MirrorWindow struct {
	// Tree is the whole layout of the window, tabs inside tabs and all, by the panes' numbers.
	Tree *layout.Node
	// Stacks are the places that hold several panes, by the panes' numbers. Only a gmux host has them.
	Stacks []SavedStack
	Key    string
	Name   string
	Layout layout.Cell
	Zoomed bool
	Active int
	// Floats are the floating panes over the layout, the front one last. Only a gmux host has them.
	Floats []MirrorFloat
}

// MirrorFloat is a floating pane a host reports: its number there, and the cells it takes with its frame.
type MirrorFloat struct {
	Pane int
	Rect layout.Rect
}

// mirror is what a session keeps of the tmux session it shows.
type mirror struct {
	Mirror
	panes map[int]*Pane
	// waiting is the pane shown until tmux reports the structure.
	waiting *Pane
	// sized is set once a client here gave the mirror a size, which tmux then heard.
	sized bool
}

// paneKey is how tmux names a pane by its number.
func paneKey(number int) string { return fmt.Sprintf("%%%d", number) }

// mirrorOf is the host a session mirrors and the session's name there. Both are empty for a session of this machine.
func (s *Session) mirrorOf() (host, target string) {
	if s.mirror == nil {
		return "", ""
	}
	return s.mirror.Host, s.mirror.Target
}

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
	m.addSession(s)
	m.show(s, 0)
	m.emit(Event{Kind: Changed, Session: s})
	return s, nil
}

// RenameMirror takes the new name of the session a mirror shows on its host. The session here follows it, unless
// the user gave it a name of its own.
func (m *Mux) RenameMirror(s *Session, target string) {
	m.mu.Lock()
	if !m.alive(s) || s.mirror == nil || s.mirror.Target == target || target == "" {
		m.mu.Unlock()
		return
	}
	old := s.mirror.Target
	s.mirror.Target = target
	// The name is the host's when it is the one, with or without the number that keeps sessions apart.
	number, numbered := strings.CutPrefix(s.Name, old+"-")
	if _, err := strconv.Atoi(number); s.Name == old || numbered && err == nil {
		s.Name = ""
		s.Name = m.freeName(target)
	}
	m.mu.Unlock()
	m.emit(Event{Kind: Changed, Session: s})
}

// MirrorHas gives a mirror what only a gmux host has, once its link learned that the host is one.
func (m *Mux) MirrorHas(s *Session, floats FloatAuthority, tabs TabAuthority) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s != nil && s.mirror != nil {
		s.mirror.Floats, s.mirror.Tabs = floats, tabs
	}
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
	s.gutter, s.tabRows = max(0, st.Gutter), max(0, st.TabRows)
	used := map[int][]*Window{}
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
		// A window that failed shows no pane.
		shown := slices.DeleteFunc(slices.Clone(used[n]), func(w *Window) bool { return !slices.Contains(windows, w) })
		if len(used[n]) == 0 {
			gone = append(gone, p)
			delete(s.mirror.panes, n)
		} else if len(shown) > 0 {
			p.setWindows(shown...)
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
		// The host may still have the session, with no window that shows here. Its link goes with the session.
		go s.mirror.Authority.Detach()
		m.emit(Event{Kind: Ended, Session: s})
	} else {
		m.emit(Event{Kind: Changed, Session: s})
	}
	return errors.Join(problems...)
}

// mirrorWindow makes or updates one window of a mirrored session. The caller holds the lock.
func (m *Mux) mirrorWindow(s *Session, w *Window, mw MirrorWindow, used map[int][]*Window) (*Window, error) {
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
	var floats []floating
	for _, f := range mw.Floats {
		p, err := m.mirrorLeaf(s, w, f.Pane, f.Rect.W-2*floatBorder-s.gutter, f.Rect.H-2*floatBorder, panes, used)
		if err != nil {
			return nil, err
		}
		floats = append(floats, floating{id: layout.ID(p.ID), rect: f.Rect})
	}
	// A pane behind another tab is in no cell of the layout. It takes the size of the pane in front.
	behind := map[layout.ID]layout.ID{}
	for _, st := range mw.Stacks {
		for _, n := range st.Tabs {
			if n == st.Shown {
				continue
			}
			p, err := m.mirrorLeaf(s, w, int(n), s.cols, s.rows, panes, used)
			if err != nil {
				return nil, err
			}
			behind[n] = layout.ID(p.ID)
		}
	}
	whole, err := m.mirrorTree(s, w, mw, tree, panes, used)
	if err != nil {
		return nil, err
	}
	w.panes, w.floats = panes, floats
	if whole != nil {
		w.tree = whole
	} else {
		w.tree = tree
		w.setStacks(mw.Stacks, func(n layout.ID) (layout.ID, bool) {
			if id, ok := behind[n]; ok {
				return id, true
			}
			p := s.mirror.panes[int(n)]
			if p == nil {
				return 0, false
			}
			return layout.ID(p.ID), true
		})
	}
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

// mirrorTree is the whole layout a gmux host said of a window, with the panes that show its panes. The panes
// behind a tab, at any depth, are made here. It is nil for a host that said none, and for a layout that does not
// show the panes the cells show. The window then takes its tabs from the stacks. The caller holds the lock.
func (m *Mux) mirrorTree(s *Session, w *Window, mw MirrorWindow, cells *layout.Tree, panes map[layout.ID]*Pane, used map[int][]*Window) (*layout.Tree, error) {
	if mw.Tree == nil {
		return nil, nil
	}
	var failed error
	tree, err := layout.Import(*mw.Tree, func(n layout.ID) layout.ID {
		// The cells and the stacks made some of the panes already.
		if p := s.mirror.panes[int(n)]; p != nil && panes[layout.ID(p.ID)] == p {
			return layout.ID(p.ID)
		}
		p, err := m.mirrorLeaf(s, w, int(n), s.cols, s.rows, panes, used)
		if err != nil {
			failed = errors.Join(failed, err)
			return n
		}
		return layout.ID(p.ID)
	})
	if failed != nil {
		return nil, failed
	}
	if err != nil || !slices.Equal(tree.Panes(), cells.Panes()) {
		return nil, nil
	}
	return tree, nil
}

// mirrorCells relabels the cells of a tmux layout from pane numbers to the panes that show them, and makes the
// panes that are new. The caller holds the lock.
func (m *Mux) mirrorCells(s *Session, w *Window, c layout.Cell, panes map[layout.ID]*Pane, used map[int][]*Window) (layout.Cell, error) {
	if len(c.Kids) == 0 {
		// The tabs of the place are set after the cells, and the layout that follows sizes the pane for them.
		cols, rows := s.inside(c.Rect())
		p, err := m.mirrorLeaf(s, w, int(c.ID), cols, rows, panes, used)
		if err != nil {
			return c, err
		}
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

// mirrorLeaf is the pane that shows the pane numbered n in tmux, made when it is new, and counted in a window's
// panes. used holds the windows that show each pane so far. tmux has a pane in one window. A gmux host can show one
// pane in several, and then one pane here shows in each. The caller holds the lock.
func (m *Mux) mirrorLeaf(s *Session, w *Window, n, cols, rows int, panes map[layout.ID]*Pane, used map[int][]*Window) (*Pane, error) {
	if before := used[n]; len(before) > 0 {
		p := s.mirror.panes[n]
		if s.mirror.Floats == nil || slices.Contains(before, w) || p == nil {
			return nil, fmt.Errorf("tmux reported the pane %s twice", paneKey(n))
		}
		used[n] = append(before, w)
		panes[layout.ID(p.ID)] = p
		return p, nil
	}
	used[n] = []*Window{w}
	p := s.mirror.panes[n]
	if p == nil {
		var err error
		if p, err = m.mirrorPane(s, w, n, cols, rows); err != nil {
			return nil, err
		}
		s.mirror.panes[n] = p
	}
	// A pane tmux moved to another window moves with it.
	if p.window != w {
		if p.window != nil {
			delete(p.window.panes, layout.ID(p.ID))
		}
		p.setWindows(w)
	}
	panes[layout.ID(p.ID)] = p
	return p, nil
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

// CanFloat reports whether the session can have floating panes: a mirror only when its host has them.
func (m *Mux) CanFloat(s *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return s.mirror == nil || s.mirror.Floats != nil
}

// tellFloat passes the place of a floating pane of a mirrored session on to its host. The caller holds the lock.
func (m *Mux) tellFloat(w *Window, id layout.ID) {
	s := w.session
	if s.mirror == nil || s.mirror.Floats == nil {
		return
	}
	i, n := w.floatAt(id), s.number(w.panes[id])
	if i >= 0 && n >= 0 {
		s.mirror.Floats.MoveFloat(paneKey(n), w.floats[i].rect)
	}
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
