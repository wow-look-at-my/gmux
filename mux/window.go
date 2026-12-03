// window.go holds what a session does to the panes of its active window.

package mux

import (
	"fmt"
	"slices"
	"strings"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// PaneView is one pane of the window on screen and the cells it owns.
type PaneView struct {
	Pane   *Pane
	Rect   layout.Rect
	Active bool
	// Typing is set while the pane takes the keys typed into the others of its set.
	Typing bool
	// Shared is set while other windows show the pane too.
	Shared bool
	// TabRows is the rows of the row of tabs that shows this pane as its tab: none for a pane that is no tab.
	TabRows int
	// Tabs are the tabs the pane is one of, in order. A pane that is no tab is alone in it, and a floating pane has none.
	Tabs []TabView
}

// WindowView is the active window of a session as a client draws it.
type WindowView struct {
	Area     layout.Rect
	Panes    []PaneView
	Dividers []layout.Divider
	Zoomed   bool
	// Gutter is the columns at the right edge of each pane that its terminal does not use.
	Gutter int
	// TabRows is the rows a row of tabs takes.
	TabRows int
	// Bars are the rows of tabs on screen, an outer one before the ones inside it. A pane's rect has none in it.
	Bars []BarView
	// Floats are the panes over the tiled ones, the front one last. Each rect takes in the pane's frame.
	Floats []PaneView
}

// FloatBorder is the cells a floating pane's frame takes on each side of its terminal.
const FloatBorder = floatBorder

// View is the session's active window. A session that has ended gives an empty view.
func (m *Mux) View(s *Session) WindowView {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil {
		return WindowView{}
	}
	view := WindowView{
		Area: w.frame.Area, Dividers: w.frame.Dividers, Zoomed: w.zoomed, Gutter: s.gutter, TabRows: s.tabRows,
		Bars: w.bars(),
	}
	for _, placed := range w.frame.Panes {
		if p := w.panes[placed.ID]; p != nil && !placed.Rect.Empty() {
			view.Panes = append(view.Panes, PaneView{
				Pane: p, Rect: placed.Rect, Active: placed.ID == w.active, Typing: m.typing[p], Shared: len(p.shownIn()) > 1,
				Tabs: w.tabs(placed.ID), TabRows: w.barRows(placed.ID),
			})
		}
	}
	if !w.zoomed {
		for _, f := range w.floats {
			if p := w.panes[f.id]; p != nil {
				view.Floats = append(view.Floats, PaneView{
					Pane: p, Rect: f.rect, Active: f.id == w.active, Typing: m.typing[p], Shared: len(p.shownIn()) > 1,
				})
			}
		}
	}
	return view
}

// ActivePane is the pane of the session that has the focus, or nil once the session has ended.
func (m *Mux) ActivePane(s *Session) *Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w := s.window(); w != nil {
		return w.panes[w.active]
	}
	return nil
}

// Split divides the active pane and starts a program in the new half, which takes the focus.
func (m *Mux) Split(s *Session, dir layout.Dir, spawn Spawn) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil {
		return fmt.Errorf("the session has ended")
	}
	if s.mirror != nil {
		if n := s.number(w.panes[w.active]); n >= 0 {
			s.mirror.Authority.Split(paneKey(n), dir)
		}
		return nil
	}
	// A floating pane in focus splits the tiled pane that had the focus before it.
	target := w.tiled()
	rect, _ := w.tree.Layout(w.frame.Area).Pane(target)
	if (dir == layout.Columns && rect.W < minSplit) || (dir == layout.Rows && rect.H < minSplit) {
		return fmt.Errorf("the pane is too small to split")
	}
	spawn = m.place(s, spawn)
	p, err := m.startPane(w, spawn, max(1, rect.W/2), max(1, rect.H/2))
	if err != nil {
		return err
	}
	id := layout.ID(p.ID)
	w.zoomed = false
	w.tree.Split(target, dir, id, false)
	w.panes[id] = p
	p.visible.Store(true)
	w.focus(id)
	w.arrange()
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}

// minSplit is the smallest extent that holds a pair of panes and the line between them.
const minSplit = 3

// focus moves the window's focus to a pane.
func (w *Window) focus(id layout.ID) {
	if id == w.active || w.panes[id] == nil {
		return
	}
	w.previous, w.active = w.active, id
	w.raise(id)
}

// change runs fn on the session's active window and tells the watchers. fn reports whether anything changed.
func (m *Mux) change(s *Session, fn func(w *Window) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil || !fn(w) {
		return
	}
	m.emit(Event{Kind: Changed, Session: s})
}

// SelectPane gives a pane of the active window the focus.
func (m *Mux) SelectPane(s *Session, p *Pane) {
	m.change(s, func(w *Window) bool {
		id := layout.ID(p.ID)
		if w.panes[id] != p || id == w.active {
			return false
		}
		behind := w.hidden(id)
		w.showTab(id)
		w.focus(id)
		if w.zoomed || behind {
			w.arrange()
		}
		m.tell(w.session, w, focusChanged)
		return true
	})
}

// FocusSide moves the focus to the pane beside the active one.
func (m *Mux) FocusSide(s *Session, side layout.Side) {
	m.change(s, func(w *Window) bool {
		if w.zoomed {
			return false
		}
		id, ok := w.tree.Neighbor(w.active, side, w.frame.Area)
		if w.floatAt(w.active) >= 0 {
			// A floating pane has no neighbour. The focus goes back to the tiled panes.
			id, ok = w.tiled(), true
		}
		if !ok {
			return false
		}
		w.focus(id)
		m.tell(w.session, w, focusChanged)
		return true
	})
}

// StepPane moves the focus step panes on, in layout order.
func (m *Mux) StepPane(s *Session, step int) {
	m.change(s, func(w *Window) bool {
		// A pane behind another tab is not a step: the tabs have their own keys.
		order := slices.DeleteFunc(w.order(), w.hidden)
		n := len(order)
		if n < 2 {
			return false
		}
		at := slices.Index(order, w.active)
		w.focus(order[((at+step%n)%n+n)%n])
		if w.zoomed {
			w.arrange()
		}
		m.tell(w.session, w, focusChanged)
		return true
	})
}

// LastPane moves the focus back to the pane that had it before.
func (m *Mux) LastPane(s *Session) {
	m.change(s, func(w *Window) bool {
		if w.previous == w.active || w.panes[w.previous] == nil {
			return false
		}
		w.focus(w.previous)
		if w.zoomed {
			w.arrange()
		}
		m.tell(w.session, w, focusChanged)
		return true
	})
}

// ToggleZoom gives the active pane the whole window, or gives the window back to all of its panes.
func (m *Mux) ToggleZoom(s *Session) {
	m.change(s, func(w *Window) bool {
		if !w.zoomed && w.tree.Len() < 2 {
			return false
		}
		w.zoomed = !w.zoomed
		w.arrange()
		m.tell(w.session, w, zoomChanged)
		return true
	})
}

// ResizePane moves the edge of the active pane on the given side by a number of cells.
func (m *Mux) ResizePane(s *Session, side layout.Side, cells int) {
	m.change(s, func(w *Window) bool {
		if w.sizeFloat(w.active, side, cells) {
			m.tellFloat(w, w.active)
			return true
		}
		if w.zoomed || !w.tree.Resize(w.active, side, cells, w.frame.Area) {
			return false
		}
		w.arrange()
		m.tell(w.session, w, shapeChanged)
		return true
	})
}

// DragDivider moves the line between a pair of panes under the pointer.
func (m *Mux) DragDivider(s *Session, ref layout.Ref, x, y int) {
	m.change(s, func(w *Window) bool {
		if w.zoomed || !w.tree.Drag(ref, x, y, w.frame.Area) {
			return false
		}
		w.arrange()
		m.tell(w.session, w, shapeChanged)
		return true
	})
}

// Equalize gives every pane of the window the same share.
func (m *Mux) Equalize(s *Session) {
	m.change(s, func(w *Window) bool {
		if w.zoomed {
			return false
		}
		w.tree.Equalize()
		w.arrange()
		m.tell(w.session, w, shapeChanged)
		return true
	})
}

// SwapPane exchanges the active pane with the step places on. The focus stays
// with the program.
func (m *Mux) SwapPane(s *Session, step int) {
	m.change(s, func(w *Window) bool {
		other := w.tree.Next(w.active, step)
		a, b := w.session.number(w.panes[w.active]), w.session.number(w.panes[other])
		if w.zoomed || other == w.active || !w.tree.Swap(w.active, other) {
			return false
		}
		w.arrange()
		if s := w.session; s.mirror != nil && a >= 0 && b >= 0 {
			s.mirror.Authority.Swap(paneKey(a), paneKey(b))
		}
		return true
	})
}

// Running names what a close would end: the programs that run in the panes of a window of the session, each
// name one time. A negative window asks about the pane in focus alone. A pane at its shell's prompt names nothing.
func (m *Mux) Running(s *Session, window int) []string {
	m.mu.Lock()
	var panes []*Pane
	switch w := s.window(); {
	case window < 0 && w != nil:
		if p := w.panes[w.active]; p != nil {
			panes = append(panes, p)
		}
	case window >= 0 && window < len(s.windows):
		for _, p := range s.windows[window].panes {
			panes = append(panes, p)
		}
	}
	m.mu.Unlock()
	return running(panes)
}

// TabRunning names what a close of a tab of the window on screen would end, as Running does. The tab goes by its
// id: a pane's, or the id of a group, which names the programs of all of its panes.
func (m *Mux) TabRunning(s *Session, id layout.ID) []string {
	return running(m.under(s, id))
}

// KillTab ends the program of every pane of a tab of the window on screen. Each pane leaves once its program is
// gone.
func (m *Mux) KillTab(s *Session, id layout.ID) {
	for _, p := range m.under(s, id) {
		p.close()
	}
}

// under is the panes of a tab of the window on screen.
func (m *Mux) under(s *Session, id layout.ID) []*Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil {
		return nil
	}
	var panes []*Pane
	for _, member := range w.tree.Under(id) {
		if p := w.panes[member]; p != nil {
			panes = append(panes, p)
		}
	}
	return panes
}

// running names the programs that run in some panes, each name one time. A pane at its shell's prompt names
// nothing.
func running(panes []*Pane) []string {
	slices.SortFunc(panes, func(a, b *Pane) int { return a.ID - b.ID })
	var names []string
	for _, p := range panes {
		// The process is read now: a job that started a moment ago counts.
		p.Refresh()
		p.mu.Lock()
		process, shell := p.process, shells.Contains(strings.TrimPrefix(p.command, "-"))
		p.mu.Unlock()
		if process.Job && shell && !p.typed.Load() {
			// Nobody typed into this shell, so its job is its own start: the files it reads first.
			continue
		}
		if process.Busy() && !slices.Contains(names, process.Name) {
			names = append(names, process.Name)
		}
	}
	return names
}

// KillPane ends the program of the active pane. The pane leaves once the program is gone.
func (m *Mux) KillPane(s *Session) {
	if p := m.ActivePane(s); p != nil {
		p.close()
	}
}

// paneExited takes a pane whose program ended out of every window that shows it. A window left empty goes too, and
// so does a session left with no window.
func (m *Mux) paneExited(p *Pane) {
	m.mu.Lock()
	ws := p.shownIn()
	if len(ws) == 0 || ws[0].panes[layout.ID(p.ID)] != p {
		m.mu.Unlock()
		return
	}
	var events []Event
	for _, w := range ws {
		kind := Changed
		if m.takeOut(w, p) {
			kind = Ended
		}
		events = append(events, Event{Kind: kind, Session: w.session})
	}
	if m.typing[p] {
		delete(m.typing, p)
		m.typingChanged()
	}
	m.mu.Unlock()
	for _, e := range events {
		m.emit(e)
	}
}

// takeOut takes a pane out of one window that shows it. A window left empty goes too, and so does a session left
// with no window: takeOut reports whether the session ended. The caller holds the lock.
func (m *Mux) takeOut(w *Window, p *Pane) (ended bool) {
	id := layout.ID(p.ID)
	delete(w.panes, id)
	if n := w.session.number(p); n >= 0 {
		delete(w.session.mirror.panes, n)
	}
	if len(w.panes) == 0 {
		ended = m.removeWindow(w)
	} else if w.dropFloat(id) {
		if w.active == id {
			w.active = w.previous
			if w.panes[w.active] == nil {
				w.active = w.tree.Panes()[0]
			}
		}
		if w.panes[w.previous] == nil {
			w.previous = w.active
		}
		w.arrange()
	} else if w.dropTab(id) {
		// The place keeps its other tabs, and the one beside the pane shows.
		if w.panes[w.previous] == nil {
			w.previous = w.active
		}
		w.arrange()
	} else if len(w.tree.All()) == 1 {
		// The last tiled pane went, and floating ones are left: the front one takes the window.
		front := w.floats[len(w.floats)-1].id
		w.floats = w.floats[:len(w.floats)-1]
		w.tree = layout.New(front)
		w.active, w.previous, w.zoomed = front, front, false
		w.arrange()
	} else {
		next := w.previous
		if next == id || w.panes[next] == nil {
			next = w.tree.Next(id, 1)
		}
		w.tree.Remove(id)
		if w.active == id {
			w.active, w.previous = next, next
		}
		if w.previous == id {
			w.previous = w.active
		}
		if w.tree.Len() < 2 {
			w.zoomed = false
		}
		w.arrange()
	}
	return ended
}
