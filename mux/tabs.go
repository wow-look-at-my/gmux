// tabs.go holds the tabs of a place in a window. A place of the split tree holds one pane or several. One of them
// shows, and each has a tab on the row over the place.

package mux

import (
	"errors"
	"fmt"
	"slices"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// TabView is one tab of a row of tabs on screen.
type TabView struct {
	// ID names the tab: a pane's id, or the id of a group, which is below zero.
	ID layout.ID
	// Pane is the tab's pane. A group has the pane that stands for it.
	Pane *Pane
	// Panes is how many panes the tab holds.
	Panes int
	// Active is set on the tab that holds the pane in focus.
	Active bool
	// Shown is set on the tab that its row shows.
	Shown bool
	// Activity and Bell are set by output and by a bell in a pane behind another tab.
	Activity, Bell bool
	// Status is the most urgent status of the tab's programs.
	Status Status
}

// Group reports whether the tab holds more than a pane.
func (t TabView) Group() bool { return layout.Group(t.ID) }

// BarView is one row of tabs on screen. A row can lie inside a tab of another row.
type BarView struct {
	Rect layout.Rect
	Tabs []TabView
}

// Place says where a moved tab goes, counted from the pane it is let go on.
type Place uint8

const (
	// PlaceTab puts the pane among the tabs of the target's place.
	PlaceTab Place = iota
	PlaceLeft
	PlaceRight
	PlaceUp
	PlaceDown
)

// split is the direction and the side of a place that is no tab.
func (p Place) split() (dir layout.Dir, before bool) {
	dir, before = layout.Columns, p == PlaceLeft || p == PlaceUp
	if p == PlaceUp || p == PlaceDown {
		dir = layout.Rows
	}
	return dir, before
}

// hidden reports whether a pane is behind another tab, at any depth. The caller holds the lock.
func (w *Window) hidden(id layout.ID) bool { return w.tree.Hidden(id) }

// showTab brings a pane or a group to the front of every row of tabs over it. The focus follows when it goes
// behind a tab. The caller holds the lock.
func (w *Window) showTab(id layout.ID) {
	if !w.tree.Hidden(id) {
		return
	}
	w.tree.Show(id)
	face := w.tree.Face(id)
	if w.tree.Hidden(w.active) {
		w.active = face
	}
	if w.tree.Hidden(w.previous) {
		w.previous = face
	}
}

// dropTab takes a pane out of the tabs it is one of. It reports false for a pane that is no tab, which a split or
// the window holds. The row shows the tab beside a shown pane that leaves. The caller holds the lock.
func (w *Window) dropTab(id layout.ID) bool {
	tabs, shown := w.tree.Tabs(id)
	if len(tabs) < 2 {
		return false
	}
	at := slices.Index(tabs, id)
	next := tabs[max(0, at-1)]
	if at == 0 {
		next = tabs[1]
	}
	w.tree.Remove(id)
	if shown == id {
		face := w.tree.Face(next)
		if w.active == id {
			w.active = face
		}
		if w.previous == id {
			w.previous = face
		}
	}
	return true
}

// syncTabs sizes the panes behind the tabs to their places, and says which panes show. A pane that comes to the
// front of a session that a client shows loses its marks. The caller holds the lock.
func (w *Window) syncTabs() {
	for _, placed := range w.frame.Behind {
		if p := w.panes[placed.ID]; p != nil && !placed.Rect.Empty() {
			cols, rows := w.session.inside(placed.Rect)
			w.fit(p, cols, rows)
		}
	}
	// Every pane, not only the panes behind a tab: a pane that left its tabs is behind none.
	for _, p := range w.panes {
		p.visible.Store(p.seen())
	}
	if w.session.window() == w && w.session.watched.Load() {
		w.unmark()
	}
<<<<<<< HEAD
	w.clearMarks()
}

// clearMarks takes the marks off the window and off its panes that show. The caller holds the lock.
func (w *Window) clearMarks() {
=======
}

// unmark takes the marks off the window, and off each of its panes that shows. The caller holds the lock.
func (w *Window) unmark() {
>>>>>>> bc5755ff5add9222ab59c02ded5a0fbfc2f5b38d
	w.activity.Store(false)
	w.bell.Store(false)
	for id, p := range w.panes {
		if !w.hidden(id) {
			p.activity.Store(false)
			p.belled.Store(false)
		}
	}
}

// tabView describes one tab. The caller holds the lock.
func (w *Window) tabView(id, shown layout.ID) (TabView, bool) {
	p := w.panes[w.tree.Face(id)]
	if p == nil {
		return TabView{}, false
	}
	under := w.tree.Under(id)
	tab := TabView{ID: id, Pane: p, Panes: len(under), Shown: id == shown, Active: slices.Contains(under, w.active)}
	for _, member := range under {
		if q := w.panes[member]; q != nil {
			tab.Activity = tab.Activity || q.activity.Load()
			tab.Bell = tab.Bell || q.belled.Load()
			tab.Status = max(tab.Status, q.urgent())
		}
	}
	return tab, true
}

// tabs describes the tabs that a tiled pane is one of. A pane that is no tab is alone in the list. The caller
// holds the lock.
func (w *Window) tabs(id layout.ID) []TabView {
	ids, shown := w.tree.Tabs(id)
	out := make([]TabView, 0, len(ids))
	for _, member := range ids {
		if tab, ok := w.tabView(member, shown); ok {
			out = append(out, tab)
		}
	}
	return out
}

// bars describes the rows of tabs of the last layout. The caller holds the lock.
func (w *Window) bars() []BarView {
	out := make([]BarView, 0, len(w.frame.Bars))
	for _, b := range w.frame.Bars {
		bar := BarView{Rect: b.Rect}
		for _, member := range b.Tabs {
			if tab, ok := w.tabView(member, b.Shown); ok {
				bar.Tabs = append(bar.Tabs, tab)
			}
		}
		out = append(out, bar)
	}
	return out
}

// barRows is the rows of the row of tabs on screen that shows a pane as its tab. The caller holds the lock.
func (w *Window) barRows(id layout.ID) int {
	for _, b := range w.frame.Bars {
		if b.Shown == id {
			return b.Rect.H
		}
	}
	return 0
}

// tabOwner is the session's window on screen and the id of a pane in it. The caller holds the lock.
func (s *Session) tabOwner(p *Pane) (*Window, layout.ID, error) {
	w := s.window()
	if w == nil {
		return nil, 0, errors.New("the session has ended")
	}
	if p == nil {
		return w, w.tiled(), nil
	}
	id := layout.ID(p.ID)
	if w.panes[id] != p {
		return nil, 0, errors.New("the pane is not in the window on screen")
	}
	return w, id, nil
}

// NewTab starts a program behind a new tab beside a pane, and shows it. A nil
// pane is the pane in focus. A pane that is no tab yet becomes the first of
// its own tabs, wherever it is.
func (m *Mux) NewTab(s *Session, at *Pane, spawn Spawn) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, target, err := s.tabOwner(at)
	if err != nil {
		return err
	}
	return m.newTab(s, w, target, spawn)
}

// NewTabBeside starts a program behind a new tab beside a tab of the window on screen, by the tab's id: a pane's
// or a group's.
func (m *Mux) NewTabBeside(s *Session, target layout.ID, spawn Spawn) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil {
		return errors.New("the session has ended")
	}
	if !w.tree.Has(target) {
		return errors.New("the tab is not in the window on screen")
	}
	return m.newTab(s, w, target, spawn)
}

// newTab starts a program behind a new tab beside a pane or a group of a window. The caller holds the lock.
func (m *Mux) newTab(s *Session, w *Window, target layout.ID, spawn Spawn) error {
	if w.floatAt(target) >= 0 {
		target = w.tiled()
	}
	face := w.panes[w.tree.Face(target)]
	if s.mirror != nil {
		if s.mirror.Tabs == nil {
			s.mirror.Authority.NewWindow()
		} else if key := s.tabKey(w, target); key != "" {
			s.mirror.Tabs.NewTab(key)
		}
		return nil
	}
	cols, rows, ok := 0, 0, false
	if face != nil {
		cols, rows, ok = w.cells(face)
	}
	if !ok {
		cols, rows = s.inside(s.area())
	}
	spawn = m.place(s, spawn)
	p, err := m.startPane(w, spawn, cols, rows)
	if err != nil {
		return err
	}
	id := layout.ID(p.ID)
	w.panes[id] = p
	ids, shown := w.tree.Tabs(target)
	w.tree.AddTab(target, id, slices.Index(ids, shown)+1)
	w.showTab(id)
	w.focus(id)
	w.arrange()
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}

// SelectTab shows a pane of the window on screen and gives it the focus, whichever tab it is behind.
func (m *Mux) SelectTab(s *Session, p *Pane) {
	m.change(s, func(w *Window) bool {
		id := layout.ID(p.ID)
		if w.panes[id] != p {
			return false
		}
		return m.front(s, w, id)
	})
}

// ShowTab shows a tab of the window on screen by its id, a pane's or a group's, and gives it the focus.
func (m *Mux) ShowTab(s *Session, id layout.ID) {
	m.change(s, func(w *Window) bool {
		return w.tree.Has(id) && m.front(s, w, id)
	})
}

// front shows a pane or a group and gives it the focus. It reports whether anything changed. The caller holds the
// lock.
func (m *Mux) front(s *Session, w *Window, id layout.ID) bool {
	behind := w.hidden(id)
	face := w.tree.Face(id)
	if w.floatAt(id) >= 0 {
		face = id
	}
	if face == w.active && !behind {
		return false
	}
	if s.mirror != nil {
		// The host of a mirror shows the tab, and reports it.
		if n := s.number(w.panes[face]); n >= 0 {
			s.mirror.Authority.SelectPane(paneKey(n))
		}
		return false
	}
	w.showTab(id)
	w.focus(face)
	w.arrange()
	return true
}

// RaiseTab brings the window of a session that holds a tab on screen, by the tab's id: a pane's, or a group's. The
// window on screen is asked first, for one id can name a group in each window. It reports false for a tab that no
// window holds.
func (m *Mux) RaiseTab(s *Session, id layout.ID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	holds := func(w *Window) bool { return w != nil && (w.panes[id] != nil || w.tree.Has(id)) }
	if holds(s.window()) {
		return true
	}
	for i, w := range s.windows {
		if holds(w) {
			m.show(s, i)
			m.shown(s)
			m.emit(Event{Kind: Changed, Session: s})
			return true
		}
	}
	return false
}

// tabKey names a tab of a mirrored window for the host. A pane as the host numbers it, and a group by its id,
// which is the host's. It is empty for a tab the host does not know. The caller holds the lock.
func (s *Session) tabKey(w *Window, id layout.ID) string {
	if layout.Group(id) {
		if !w.tree.Has(id) {
			return ""
		}
		return fmt.Sprintf("g%d", -id)
	}
	if n := s.number(w.panes[id]); n >= 0 {
		return paneKey(n)
	}
	return ""
}

// Tabbed reports whether the session's tiled panes have tabs. A mirror of a tmux session has none.
func (m *Mux) Tabbed(s *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return s.tabRows > 0
}

// row is the tabs nearest over the pane in focus, and the one that shows. The caller holds the lock.
func (w *Window) row() (ids []layout.ID, shown layout.ID) {
	at := w.tiled()
	if tab := w.tree.Tab(at); w.tree.Tabbed(tab) {
		at = tab
	}
	return w.tree.Tabs(at)
}

// StepTab shows the tab step places after the shown one, in the tabs nearest over the pane in focus. It wraps at
// both ends.
func (m *Mux) StepTab(s *Session, step int) {
	m.mu.Lock()
	w := s.window()
	if w == nil {
		m.mu.Unlock()
		return
	}
	ids, shown := w.row()
	n := len(ids)
	if n < 2 {
		m.mu.Unlock()
		return
	}
	next := ids[((slices.Index(ids, shown)+step)%n+n)%n]
	m.mu.Unlock()
	m.ShowTab(s, next)
}

// Tab is the pane behind the tab at an index of the tabs nearest over the pane in focus, or nil. A group gives
// the pane that stands for it.
func (m *Mux) Tab(s *Session, index int) *Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil {
		return nil
	}
	ids, _ := w.row()
	if index < 0 || index >= len(ids) {
		return nil
	}
	return w.panes[w.tree.Face(ids[index])]
}

// MoveTab moves a pane of the window on screen to the tabs of another pane of
// it, or to a new place beside that pane. With PlaceTab the pane goes among
// the target's tabs at an index, or at the end for a negative one.
func (m *Mux) MoveTab(s *Session, p, target *Pane, place Place, index int) error {
	if p == nil || target == nil {
		return errors.New("the pane is not in the window on screen")
	}
	return m.MoveGroup(s, layout.ID(p.ID), layout.ID(target.ID), place, index)
}

// MoveGroup moves a tab of the window on screen as MoveTab moves a pane. The tab and the target go by id: a
// pane's or a group's. A group moves whole, with its splits and its own tabs.
func (m *Mux) MoveGroup(s *Session, id, to layout.ID, place Place, index int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil {
		return errors.New("the session has ended")
	}
	if w.floatAt(to) >= 0 {
		return errors.New("a floating pane has no tabs")
	}
	if !w.tree.Has(to) || (w.panes[id] == nil && !w.tree.Has(id)) {
		return errors.New("the pane is not in the window on screen")
	}
	if s.mirror != nil {
		if s.mirror.Tabs == nil {
			return errors.New("tmux owns the panes of a mirrored session, and tmux has no tabs")
		}
		if a, b := s.tabKey(w, id), s.tabKey(w, to); a != "" && b != "" {
			s.mirror.Tabs.MoveTab(a, b, place, index)
		}
		return nil
	}
	dir, before := place.split()
	moved := false
	switch {
	case w.floatAt(id) >= 0:
		// A floating pane takes a place among the tiled ones.
		if place == PlaceTab {
			moved = w.tree.AddTab(to, id, index)
		} else {
			moved = w.tree.Split(to, dir, id, before)
		}
		if moved {
			w.dropFloat(id)
		}
	case place == PlaceTab:
		if moved = w.tree.MoveTab(id, to, index); !moved && id == to {
			return nil
		}
	default:
		if moved = w.tree.MoveSplit(id, to, dir, before); !moved && id == to {
			return errors.New("the pane is alone in its place")
		}
	}
	if !moved {
		return fmt.Errorf("the pane %d has no place to take the tab", to)
	}
	w.zoomed = false
	w.tree.Show(id)
	w.focus(w.tree.Face(id))
	if w.tree.Hidden(w.previous) {
		w.previous = w.active
	}
	w.arrange()
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}

// SavedStack is the tabs of one place written out, in tab order.
type SavedStack struct {
	Shown layout.ID   `json:"shown"`
	Tabs  []layout.ID `json:"tabs"`
}

// savedStacks writes out the rows of tabs on screen whose tabs are all panes. The caller holds the lock.
func (w *Window) savedStacks() []SavedStack {
	var out []SavedStack
	for _, id := range w.tree.Panes() {
		ids, shown := w.tree.Tabs(id)
		if len(ids) < 2 || shown != id || slices.ContainsFunc(ids, layout.Group) {
			continue
		}
		out = append(out, SavedStack{Shown: shown, Tabs: slices.Clone(ids)})
	}
	return out
}

// setStacks puts panes behind the tabs of panes the tree holds. A pane the window does not have, one the tree holds
// already, and a floating one are left out. The caller holds the lock.
func (w *Window) setStacks(saved []SavedStack, relabel func(layout.ID) (layout.ID, bool)) {
	for _, s := range saved {
		shown, ok := relabel(s.Shown)
		if !ok || !w.tree.Has(shown) || w.tree.Tabbed(shown) {
			continue
		}
		var order []layout.ID
		for _, old := range s.Tabs {
			id, ok := relabel(old)
			behind := ok && w.panes[id] != nil && !w.tree.Has(id) && w.floatAt(id) < 0
			if (id == shown || behind) && !slices.Contains(order, id) {
				order = append(order, id)
			}
		}
		if !slices.Contains(order, shown) {
			order = append([]layout.ID{shown}, order...)
		}
		for at, id := range order {
			if id != shown {
				w.tree.AddTab(shown, id, at)
			}
		}
	}
}

// TabAuthority owns the tabs of a mirrored session whose host has them. A
// gmux has them, and tmux has none.
type TabAuthority interface {
	// NewTab starts a program behind a new tab beside a tab.
	NewTab(tab string)
	// MoveTab moves a tab to the tabs of another, or beside it.
	MoveTab(tab, target string, place Place, index int)
}
