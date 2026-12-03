// nest.go moves a whole window: into a pane of the window on screen. This happens where it becomes a tab or a
// split, and to another session. A window is a tab of the window row, and this is what a drag of that tab
// does.

package mux

import "errors"

// only is the pane of a window of the session, by the window's index. A
// window of several panes has no one pane to move. The caller holds the lock.
func (s *Session) only(index int) (*Pane, error) {
	if index < 0 || index >= len(s.windows) {
		return nil, errors.New("the session has no such window")
	}
	w := s.windows[index]
	if len(w.panes) != 1 {
		return nil, errors.New("the window has several panes, and only a window of one pane moves as a tab")
	}
	for _, p := range w.panes {
		return p, nil
	}
	return nil, errors.New("the window has no pane")
}

// NestWindow puts the pane of another window of the session into the window on screen: among the tabs of a pane
// there, or beside it. The window it came from ends. The window must hold one pane.
func (m *Mux) NestWindow(s *Session, from int, target *Pane, place Place, index int) error {
	m.mu.Lock()
	if !m.alive(s) {
		m.mu.Unlock()
		return errors.New("the session has ended")
	}
	if from == s.active {
		m.mu.Unlock()
		return errors.New("the window is the one on screen: drop the tab of another window here")
	}
	p, err := s.only(from)
	onScreen := s.active
	m.mu.Unlock()
	if err != nil {
		return err
	}
	// The pane joins the window first, and then takes its place there.
	if err := m.MovePane(p, s, onScreen); err != nil {
		return err
	}
	return m.MoveTab(s, p, target, place, index)
}

// SendWindow moves a window of a session to another session, where it is the last window. The window must hold
// one pane.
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
	p, err := s.only(from)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	return m.MovePane(p, to, -1)
}
