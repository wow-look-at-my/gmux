// nest.go moves a whole window: into a pane of the window on screen. This happens where it becomes a tab or a
// split, and to another session. A window is a tab of the window row, and this is what a drag of that tab
// does. A window goes whole, with its splits and its own tabs, so tabs nest to any depth.

package mux

import (
	"errors"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// held reports why the panes of a session cannot move, or nil. The caller holds the lock.
func (s *Session) held() error {
	if s.mirror != nil {
		return errors.New("tmux owns the panes of a mirrored session")
	}
	if s.kept {
		return errors.New("a gmux on another host keeps that session's program, and no pane moves in or out of it")
	}
	return nil
}

// single reports a pane among some of a window that another window shows too. The caller holds the lock.
func (w *Window) single(ids []layout.ID) error {
	for _, id := range ids {
		if p := w.panes[id]; p != nil && len(p.shownIn()) > 1 {
			return errors.New("a pane shows in more than one window: take it out of the others first")
		}
	}
	return nil
}

// NestWindow puts another window of the session into the window on screen: among the tabs of a pane there, or
// beside it. The window goes whole, as one tab or one side of a split, and is no window after.
func (m *Mux) NestWindow(s *Session, from int, to layout.ID, place Place, index int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.alive(s) {
		return errors.New("the session has ended")
	}
	if from == s.active {
		return errors.New("the window is the one on screen: drop the tab of another window here")
	}
	if from < 0 || from >= len(s.windows) {
		return errors.New("the session has no such window")
	}
	if err := s.held(); err != nil {
		return err
	}
	w, moved := s.window(), s.windows[from]
	if w.floatAt(to) >= 0 {
		return errors.New("a floating pane has no tabs")
	}
	if !w.tree.Has(to) {
		return errors.New("the pane is not in the window on screen")
	}
	if err := moved.single(moved.order()); err != nil {
		return err
	}
	face := moved.tiled()
	grafted := false
	if place == PlaceTab {
		_, grafted = w.tree.GraftTab(to, moved.tree, index)
	} else {
		dir, before := place.split()
		grafted = w.tree.GraftSplit(to, dir, moved.tree, before)
	}
	if !grafted {
		return errors.New("the pane has no place to take the window")
	}
	for id, p := range moved.panes {
		w.panes[id] = p
		p.setWindows(w)
	}
	w.floats = append(w.floats, moved.floats...)
	moved.panes, moved.floats = map[layout.ID]*Pane{}, nil
	m.removeWindow(moved)
	w.zoomed = false
	w.tree.Show(face)
	w.focus(face)
	w.arrange()
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}

// SendWindow moves a window of a session to another session, where it is the last window and the one on screen.
func (m *Mux) SendWindow(s *Session, from int, to *Session) error {
	m.mu.Lock()
	if !m.alive(s) || !m.alive(to) {
		m.mu.Unlock()
		return errors.New("the session has ended")
	}
	if s == to {
		m.mu.Unlock()
		return nil
	}
	if from < 0 || from >= len(s.windows) {
		m.mu.Unlock()
		return errors.New("the session has no such window")
	}
	moved := s.windows[from]
	err := errors.Join(s.held(), to.held())
	if err == nil {
		err = moved.single(moved.order())
	}
	if err != nil {
		m.mu.Unlock()
		return err
	}
	ended := m.removeWindow(moved)
	moved.session = to
	to.windows = append(to.windows, moved)
	m.show(to, len(to.windows)-1)
	m.mu.Unlock()
	m.emit(Event{Kind: Changed, Session: to})
	if ended {
		m.emit(Event{Kind: Ended, Session: s})
	} else {
		m.emit(Event{Kind: Changed, Session: s})
	}
	return nil
}

// Unnest takes a tab of the window on screen out of it, by the tab's id, and makes it the last window of a
// session. A group goes whole.
func (m *Mux) Unnest(s *Session, id layout.ID, to *Session) error {
	m.mu.Lock()
	if !m.alive(s) || !m.alive(to) || s.window() == nil {
		m.mu.Unlock()
		return errors.New("the session has ended")
	}
	w := s.window()
	if !layout.Group(id) {
		p := w.panes[id]
		m.mu.Unlock()
		if p == nil {
			return errors.New("the pane is not in the window on screen")
		}
		return m.MovePane(p, to, -1)
	}
	if !w.tree.Has(id) {
		m.mu.Unlock()
		return errors.New("the tab is not in the window on screen")
	}
	under := w.tree.Under(id)
	err := errors.Join(s.held(), to.held())
	if err == nil {
		err = w.single(under)
	}
	if err != nil {
		m.mu.Unlock()
		return err
	}
	tree, ok := w.tree.Prune(id)
	if !ok {
		m.mu.Unlock()
		return errors.New("a window keeps one tiled pane")
	}
	m.nextID.window++
	made := &Window{ID: m.nextID.window, session: to, panes: map[layout.ID]*Pane{}, tree: tree}
	for _, member := range under {
		p := w.panes[member]
		delete(w.panes, member)
		made.panes[member] = p
		p.setWindows(made)
	}
	face := tree.Panes()[0]
	made.active, made.previous = face, face
	made.Name = made.panes[face].commandName()
	if w.panes[w.active] == nil {
		w.active = w.tree.Panes()[0]
	}
	if w.panes[w.previous] == nil {
		w.previous = w.active
	}
	w.zoomed = false
	w.arrange()
	to.windows = append(to.windows, made)
	m.show(to, len(to.windows)-1)
	m.mu.Unlock()
	m.emit(Event{Kind: Changed, Session: to})
	if s != to {
		m.emit(Event{Kind: Changed, Session: s})
	}
	return nil
}
