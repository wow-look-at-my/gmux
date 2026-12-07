// structure.go holds a session's structure as tmux would report it, and the
// changes a control client aims at one window or pane. A gmux on another host
// mirrors a session of this through them.

package mux

import (
	"errors"
	"strconv"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// Structure reports a session's windows the way tmux reports a session: each window's id and name. This also
// covers zoom, the cells of its panes and its floating panes, whose ids are the panes' ids. ok is false once the
// session has ended.
func (m *Mux) Structure(s *Session) (st Structure, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.alive(s) {
		return Structure{}, false
	}
	st.Active, st.Gutter, st.TabRows = s.active, s.gutter, s.tabRows
	for _, w := range s.windows {
		area := w.frame.Area
		if area.Empty() {
			area = s.area()
		}
		mw := MirrorWindow{
			Key: "@" + strconv.Itoa(w.ID), Name: w.Name, Layout: w.tree.Cells(area), Zoomed: w.zoomed,
			Active: int(w.active), Stacks: w.savedStacks(),
		}
		if w.tree.Nested() {
			// A window whose tabs hold more than panes says its whole layout, for a gmux that shows it.
			tree := w.tree.Export()
			mw.Tree = &tree
		}
		for _, f := range w.floats {
			mw.Floats = append(mw.Floats, MirrorFloat{Pane: int(f.id), Rect: f.rect})
		}
		st.Windows = append(st.Windows, mw)
	}
	return st, true
}

// Panes lists every pane of a session, window by window.
func (m *Mux) Panes(s *Session) []*Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Pane
	for _, w := range s.windows {
		for _, id := range w.order() {
			if p := w.panes[id]; p != nil {
				out = append(out, p)
			}
		}
	}
	return out
}

// PaneByID is the pane of a session with an id, or nil.
func (m *Mux) PaneByID(s *Session, id int) *Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range s.windows {
		if p := w.panes[layout.ID(id)]; p != nil {
			return p
		}
	}
	return nil
}

// WindowIndex is where the window with an id stands in its session, or negative.
func (m *Mux) WindowIndex(s *Session, id int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, w := range s.windows {
		if w.ID == id {
			return i
		}
	}
	return -1
}

// FocusPane shows a pane's window and gives the pane the focus. The window on screen stays when it shows the pane:
// a pane can show in several windows.
func (m *Mux) FocusPane(s *Session, p *Pane) {
	m.mu.Lock()
	defer m.mu.Unlock()
	on := s.window()
	here := on != nil && on.panes[layout.ID(p.ID)] == p
	for i, w := range s.windows {
		if w.panes[layout.ID(p.ID)] != p || (here && w != on) {
			continue
		}
		if i != s.active {
			m.show(s, i)
			m.shown(s)
		}
		behind := w.hidden(layout.ID(p.ID))
		w.showTab(layout.ID(p.ID))
		w.focus(layout.ID(p.ID))
		if w.zoomed || behind {
			w.arrange()
		}
		m.tell(s, w, focusChanged)
		m.emit(Event{Kind: Changed, Session: s})
		return
	}
}

// ClosePane ends a pane's program. The pane leaves once the program is gone.
func (m *Mux) ClosePane(p *Pane) { p.close() }

// SwapPanes exchanges the places of panes of one window.
func (m *Mux) SwapPanes(s *Session, a, b *Pane) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range s.windows {
		ia, ib := layout.ID(a.ID), layout.ID(b.ID)
		if w.panes[ia] != a || w.panes[ib] != b {
			continue
		}
		if !w.tree.Swap(ia, ib) {
			return errors.New("the panes cannot swap")
		}
		w.arrange()
		m.emit(Event{Kind: Changed, Session: s})
		return nil
	}
	return errors.New("the panes are not in one window")
}

// SetLayout gives a window the shape of some cells, whose ids are the ids of the window's panes.
func (m *Mux) SetLayout(s *Session, index int, cells layout.Cell) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if index < 0 || index >= len(s.windows) {
		return errors.New("no such window")
	}
	w := s.windows[index]
	tree, err := layout.Build(cells)
	if err != nil {
		return err
	}
	if w.tree.Nested() {
		return errors.New("the window has tabs that hold more than a pane, and a layout in cells holds no such tab")
	}
	// The layout holds the pane each place shows. A floating pane and a pane behind a tab are in none.
	if tree.Len() != w.tree.Len() {
		return errors.New("the layout does not hold the window's panes")
	}
	for _, id := range tree.Panes() {
		if !w.tree.Has(id) || w.tree.Hidden(id) {
			return errors.New("the layout names a pane the window does not have")
		}
	}
	// The panes behind the tabs keep their places.
	stacks := w.savedStacks()
	w.tree = tree
	w.setStacks(stacks, func(id layout.ID) (layout.ID, bool) { return id, true })
	w.arrange()
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}
