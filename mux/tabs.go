// tabs.go holds the tabs of a place in a window. A place of the split tree holds one pane or several. One of them
// shows, and each has a tab on the row over the place.

package mux

import (
	"errors"
	"fmt"
	"slices"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
)

// stack is the panes of one place, in the order of their tabs. A pane alone in its place has no stack.
type stack struct {
	ids []layout.ID
	// shown is the pane of the stack that is in the split tree.
	shown layout.ID
}

// TabView is one tab of a place on screen.
type TabView struct {
	Pane *Pane
	// Shown is set on the tab whose pane the place shows.
	Shown bool
	// Activity and Bell are set by output and by a bell in a pane behind another tab.
	Activity, Bell bool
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

// stackOf is the panes of the place that holds a tiled pane, in tab order. The caller holds the lock.
func (w *Window) stackOf(id layout.ID) []layout.ID {
	if st := w.stacks[id]; st != nil {
		return st.ids
	}
	return []layout.ID{id}
}

// shownOf is the pane the place of a tiled pane shows. The caller holds the lock.
func (w *Window) shownOf(id layout.ID) layout.ID {
	if st := w.stacks[id]; st != nil {
		return st.shown
	}
	return id
}

// tabbed reports whether the place of a tiled pane holds several panes, and so keeps a row for their tabs. The
// caller holds the lock.
func (w *Window) tabbed(id layout.ID) bool { return w.stacks[id] != nil }

// hidden reports whether a pane is behind another tab of its place. The caller holds the lock.
func (w *Window) hidden(id layout.ID) bool {
	st := w.stacks[id]
	return st != nil && st.shown != id
}

// showTab brings a pane to the front of its place. The focus follows when the place had it. The caller holds the
// lock.
func (w *Window) showTab(id layout.ID) {
	st := w.stacks[id]
	if st == nil || st.shown == id {
		return
	}
	old := st.shown
	w.tree.Rename(old, id)
	st.shown = id
	if w.active == old {
		w.active = id
	}
	if w.previous == old {
		w.previous = id
	}
}

// addTab puts a pane among the tabs of a tiled pane's place, at an index, or at the end for a negative one. The
// caller holds the lock.
func (w *Window) addTab(target, id layout.ID, index int) {
	st := w.stacks[target]
	if st == nil {
		st = &stack{ids: []layout.ID{target}, shown: target}
		if w.stacks == nil {
			w.stacks = map[layout.ID]*stack{}
		}
		w.stacks[target] = st
	}
	if index < 0 || index > len(st.ids) {
		index = len(st.ids)
	}
	st.ids = slices.Insert(st.ids, index, id)
	w.stacks[id] = st
}

// dropTab takes a pane out of the tabs of its place. It reports false for a pane alone in its place, which the
// split tree holds by itself. The place shows the tab beside a shown pane that leaves. The caller holds the lock.
func (w *Window) dropTab(id layout.ID) bool {
	st := w.stacks[id]
	if st == nil {
		return false
	}
	at := slices.Index(st.ids, id)
	if st.shown == id {
		next := st.ids[max(0, at-1)]
		if at == 0 {
			next = st.ids[1]
		}
		w.showTab(next)
	}
	st.ids = slices.Delete(st.ids, at, at+1)
	delete(w.stacks, id)
	if len(st.ids) == 1 {
		delete(w.stacks, st.ids[0])
	}
	return true
}

// syncTabs sizes the panes behind the tabs to their places, and says which panes show. A pane that comes to the
// front loses its marks. The caller holds the lock.
func (w *Window) syncTabs() {
	done := set.New[*stack]()
	for _, st := range w.stacks {
		if done.Contains(st) {
			continue
		}
		done.Add(st)
		for _, id := range st.ids {
			p := w.panes[id]
			if p == nil {
				continue
			}
			if id != st.shown {
				if cols, rows, ok := w.cells(p); ok {
					w.fit(p, cols, rows)
				}
			}
		}
	}
	// Every pane, not only the panes of a stack: a pane that left a stack is in none.
	for _, p := range w.panes {
		p.visible.Store(p.seen())
	}
	if w.session.window() != w {
		return
	}
	w.activity.Store(false)
	w.bell.Store(false)
	for id, p := range w.panes {
		if !w.hidden(id) {
			p.activity.Store(false)
			p.belled.Store(false)
		}
	}
}

// tabs describes the tabs of a tiled pane's place. The caller holds the lock.
func (w *Window) tabs(id layout.ID) []TabView {
	ids := w.stackOf(id)
	out := make([]TabView, 0, len(ids))
	for _, member := range ids {
		if p := w.panes[member]; p != nil {
			out = append(out, TabView{
				Pane: p, Shown: member == w.shownOf(id), Activity: p.activity.Load(), Bell: p.belled.Load(),
			})
		}
	}
	return out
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

// NewTab starts a program behind a new tab of a pane's place, and shows it. A nil pane is the pane in focus. A
// mirror of a tmux session gets a new window, the nearest thing tmux has.
func (m *Mux) NewTab(s *Session, at *Pane, spawn Spawn) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, target, err := s.tabOwner(at)
	if err != nil {
		return err
	}
	if w.floatAt(target) >= 0 {
		target = w.tiled()
	}
	if s.mirror != nil {
		if s.mirror.Tabs == nil {
			s.mirror.Authority.NewWindow()
		} else if n := s.number(w.panes[target]); n >= 0 {
			s.mirror.Tabs.NewTab(paneKey(n))
		}
		return nil
	}
	cols, rows, ok := w.cells(w.panes[target])
	if !ok {
		cols, rows = s.inside(s.area(), true)
	}
	spawn = m.place(s, spawn)
	p, err := m.startPane(w, spawn, cols, rows)
	if err != nil {
		return err
	}
	id := layout.ID(p.ID)
	w.panes[id] = p
	ids := w.stackOf(target)
	w.addTab(target, id, slices.Index(ids, w.shownOf(target))+1)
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
		if w.panes[id] != p || (id == w.active && !w.hidden(id)) {
			return false
		}
		if s.mirror != nil {
			// The host of a mirror shows the tab, and reports it.
			if n := s.number(p); n >= 0 {
				s.mirror.Authority.SelectPane(paneKey(n))
			}
			return false
		}
		w.showTab(id)
		w.focus(id)
		w.arrange()
		return true
	})
}

// Tabbed reports whether the session's tiled panes have tabs. A mirror of a tmux session has none.
func (m *Mux) Tabbed(s *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return s.tabRows > 0
}

// StepTab shows the tab step places after the shown one, in the place of the pane in focus. It wraps at both ends.
func (m *Mux) StepTab(s *Session, step int) {
	m.mu.Lock()
	w := s.window()
	if w == nil {
		m.mu.Unlock()
		return
	}
	ids := w.stackOf(w.tiled())
	n := len(ids)
	if n < 2 {
		m.mu.Unlock()
		return
	}
	at := slices.Index(ids, w.shownOf(w.tiled()))
	next := w.panes[ids[((at+step)%n+n)%n]]
	m.mu.Unlock()
	if next != nil {
		m.SelectTab(s, next)
	}
}

// Tab is the pane behind the tab at an index of the place in focus, or nil.
func (m *Mux) Tab(s *Session, index int) *Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil {
		return nil
	}
	ids := w.stackOf(w.tiled())
	if index < 0 || index >= len(ids) {
		return nil
	}
	return w.panes[ids[index]]
}

// MoveTab moves a pane of the window on screen to the place of another pane of it, or to a new place beside that
// pane. With PlaceTab the pane goes among the target's tabs at an index, or at the end for a negative one. The
// pane keeps its program, and takes the focus.
func (m *Mux) MoveTab(s *Session, p, target *Pane, place Place, index int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, id, err := s.tabOwner(p)
	if err != nil {
		return err
	}
	if p == nil || target == nil || w.panes[layout.ID(target.ID)] != target {
		return errors.New("the pane is not in the window on screen")
	}
	to := layout.ID(target.ID)
	if w.floatAt(to) >= 0 {
		return errors.New("a floating pane has no tabs")
	}
	if s.mirror != nil {
		if s.mirror.Tabs == nil {
			return errors.New("tmux owns the panes of a mirrored session, and tmux has no tabs")
		}
		a, b := s.number(p), s.number(target)
		if a >= 0 && b >= 0 {
			s.mirror.Tabs.MoveTab(paneKey(a), paneKey(b), place, index)
		}
		return nil
	}
	same := slices.Contains(w.stackOf(to), id)
	if place == PlaceTab {
		if same {
			// The tab moves along its own row.
			st := w.stacks[id]
			if st == nil {
				return nil
			}
			from := slices.Index(st.ids, id)
			if index < 0 || index >= len(st.ids) {
				index = len(st.ids) - 1
			}
			st.ids = slices.Insert(slices.Delete(st.ids, from, from+1), index, id)
			w.showTab(id)
			w.focus(id)
			w.arrange()
			m.emit(Event{Kind: Changed, Session: s})
			return nil
		}
	} else if same && len(w.stackOf(to)) == 1 {
		return errors.New("the pane is alone in its place")
	}
	// The target is the pane its place shows once the moved pane has left.
	if same && w.shownOf(to) == id || to == id {
		for _, other := range w.stackOf(id) {
			if other != id {
				to = other
				break
			}
		}
	}
	if err := w.lift(id); err != nil {
		return err
	}
	to = w.shownOf(to)
	switch place {
	case PlaceTab:
		w.addTab(to, id, index)
		w.showTab(id)
	default:
		dir, before := layout.Columns, place == PlaceLeft || place == PlaceUp
		if place == PlaceUp || place == PlaceDown {
			dir = layout.Rows
		}
		if !w.tree.Split(to, dir, id, before) {
			return fmt.Errorf("the pane %d has no place to split", to)
		}
	}
	w.zoomed = false
	w.focus(id)
	w.arrange()
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}

// lift takes a pane out of its place and keeps it in the window, for a move. The caller holds the lock.
func (w *Window) lift(id layout.ID) error {
	switch {
	case w.dropFloat(id):
	case w.dropTab(id):
	case w.tree.Len() < 2:
		return errors.New("a window keeps one tiled pane")
	default:
		if w.active == id {
			w.active = w.tree.Next(id, 1)
		}
		w.tree.Remove(id)
	}
	if w.previous == id {
		w.previous = w.active
	}
	return nil
}

// SavedStack is the panes of one place written out, in tab order. The first is the one the place shows.
type SavedStack struct {
	Shown layout.ID   `json:"shown"`
	Tabs  []layout.ID `json:"tabs"`
}

// savedStacks writes out the places of a window that hold several panes. The caller holds the lock.
func (w *Window) savedStacks() []SavedStack {
	var out []SavedStack
	for _, id := range w.tree.Panes() {
		if st := w.stacks[id]; st != nil {
			out = append(out, SavedStack{Shown: st.shown, Tabs: slices.Clone(st.ids)})
		}
	}
	return out
}

// setStacks gives a window the places that hold several panes. A pane the window does not have, one the tree holds
// by itself, and one a place already holds are left out. The caller holds the lock.
func (w *Window) setStacks(saved []SavedStack, relabel func(layout.ID) (layout.ID, bool)) {
	w.stacks = nil
	for _, s := range saved {
		shown, ok := relabel(s.Shown)
		if !ok || !w.tree.Has(shown) || w.stacks[shown] != nil {
			continue
		}
		st := &stack{shown: shown}
		for _, old := range s.Tabs {
			id, ok := relabel(old)
			behind := ok && w.panes[id] != nil && !w.tree.Has(id) && w.stacks[id] == nil && w.floatAt(id) < 0
			if (id == shown || behind) && !slices.Contains(st.ids, id) {
				st.ids = append(st.ids, id)
			}
		}
		if !slices.Contains(st.ids, shown) {
			st.ids = append([]layout.ID{shown}, st.ids...)
		}
		if len(st.ids) < 2 {
			continue
		}
		if w.stacks == nil {
			w.stacks = map[layout.ID]*stack{}
		}
		for _, id := range st.ids {
			w.stacks[id] = st
		}
	}
}

// TabAuthority owns the tabs of a mirrored session whose host has them. A
// gmux has them, and tmux has none.
type TabAuthority interface {
	// NewTab starts a program behind a new tab of a pane's place.
	NewTab(pane string)
	// MoveTab moves a pane to the place of another, or beside it.
	MoveTab(pane, target string, place Place, index int)
}
