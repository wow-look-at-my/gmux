// share.go shows one pane in several windows at once, in one session or in several. The program is one: keys typed
// in any of its windows reach it, and each window shows what it draws.

package mux

import (
	"errors"
	"slices"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// SharePane shows a pane in a window of a session as well as where it shows already. It goes beside that window's
// tiled pane in focus. Otherwise, it goes into a new window at the end when index is negative, and takes the
// focus there.
func (m *Mux) SharePane(p *Pane, to *Session, index int) error {
	m.mu.Lock()
	id := layout.ID(p.ID)
	ws := p.shownIn()
	if len(ws) == 0 || ws[0].panes[id] != p || !m.alive(to) {
		m.mu.Unlock()
		return errors.New("the pane or the session has ended")
	}
	if to.mirror != nil || to.kept || slices.ContainsFunc(ws, func(w *Window) bool { return w.session.mirror != nil || w.session.kept }) {
		m.mu.Unlock()
		return errors.New("a mirror's panes and a program another host keeps show in one window only")
	}
	var target *Window
	switch {
	case index >= len(to.windows):
		m.mu.Unlock()
		return errors.New("the session has no such window")
	case index >= 0:
		target = to.windows[index]
		if slices.Contains(ws, target) {
			m.mu.Unlock()
			return errors.New("that window shows the pane already")
		}
		rect, _ := target.tree.Layout(target.frame.Area).Pane(target.tiled())
		if rect.W < minSplit {
			m.mu.Unlock()
			return errors.New("the window has no room for another pane")
		}
	}
	if target == nil {
		m.nextID.window++
		w := &Window{ID: m.nextID.window, session: to, panes: map[layout.ID]*Pane{id: p}}
		w.tree = layout.New(id)
		w.active, w.previous = id, id
		w.Name = p.commandName()
		p.setWindows(append(slices.Clone(ws), w)...)
		to.windows = append(to.windows, w)
		m.show(to, len(to.windows)-1)
	} else {
		target.zoomed = false
		target.tree.Split(target.tiled(), layout.Columns, id, false)
		target.panes[id] = p
		p.setWindows(append(slices.Clone(ws), target)...)
		target.focus(id)
		target.arrange()
	}
	p.visible.Store(p.seen())
	p.refit()
	m.mu.Unlock()
	p.tell(Event{Kind: Changed})
	return nil
}

// UnsharePane takes the pane in focus out of the window a session shows, and leaves it in the other windows that show
// it. A pane that one window shows stays.
func (m *Mux) UnsharePane(s *Session) error {
	m.mu.Lock()
	w := s.window()
	if w == nil {
		m.mu.Unlock()
		return errors.New("the session has ended")
	}
	p := w.panes[w.active]
	ws := p.shownIn()
	if len(ws) < 2 {
		m.mu.Unlock()
		return errors.New("only this window shows the pane")
	}
	ended := m.takeOut(w, p)
	p.setWindows(slices.DeleteFunc(slices.Clone(ws), func(other *Window) bool { return other == w })...)
	p.visible.Store(p.seen())
	p.refit()
	m.mu.Unlock()
	if ended {
		m.emit(Event{Kind: Ended, Session: s})
	} else {
		m.emit(Event{Kind: Changed, Session: s})
	}
	p.tell(Event{Kind: Changed})
	return nil
}
