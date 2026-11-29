// move.go moves a pane to another window or another session. The pane's program keeps running wherever it runs, so a
// program on another host joins a session here like any other pane.

package mux

import (
	"errors"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// MovePane takes a pane out of its window and puts it in a window of a session. It goes beside the window's tiled
// pane in focus. Otherwise, it goes into a new window at the end when index is negative, and takes the focus
// there.
func (m *Mux) MovePane(p *Pane, to *Session, index int) error {
	m.mu.Lock()
	from := p.window
	id := layout.ID(p.ID)
	if from == nil || from.panes[id] != p || !m.alive(from.session) || !m.alive(to) {
		m.mu.Unlock()
		return errors.New("the pane or the session has ended")
	}
	src := from.session
	if src.mirror != nil || to.mirror != nil {
		m.mu.Unlock()
		return errors.New("tmux owns the panes of a mirrored session")
	}
	if src.kept || to.kept {
		m.mu.Unlock()
		return errors.New("a gmux on another host keeps that session's program, and no pane moves in or out of it")
	}
	if len(p.shownIn()) > 1 {
		m.mu.Unlock()
		return errors.New("the pane shows in more than one window: take it out of the others first")
	}
	var target *Window
	switch {
	case index >= len(to.windows):
		m.mu.Unlock()
		return errors.New("the session has no such window")
	case index >= 0:
		target = to.windows[index]
		if target == from {
			m.mu.Unlock()
			return errors.New("the pane is in that window already")
		}
		rect, _ := target.tree.Layout(target.frame.Area).Pane(target.tiled())
		if rect.W < minSplit {
			m.mu.Unlock()
			return errors.New("the window has no room for another pane")
		}
	case src == to && len(from.panes) == 1:
		m.mu.Unlock()
		return errors.New("the pane is alone in its window already")
	}
	ended := m.takeOut(from, p)
	if target == nil {
		m.nextID.window++
		w := &Window{ID: m.nextID.window, session: to, panes: map[layout.ID]*Pane{id: p}}
		w.tree = layout.New(id)
		w.active, w.previous = id, id
		w.Name = p.commandName()
		p.setWindows(w)
		to.windows = append(to.windows, w)
		m.show(to, len(to.windows)-1)
	} else {
		target.zoomed = false
		target.tree.Split(target.tiled(), layout.Columns, id, false)
		target.panes[id] = p
		p.setWindows(target)
		target.focus(id)
		p.visible.Store(to.window() == target)
		target.arrange()
	}
	m.mu.Unlock()
	m.emit(Event{Kind: Changed, Session: to})
	switch {
	case ended:
		m.emit(Event{Kind: Ended, Session: src})
	case src != to:
		m.emit(Event{Kind: Changed, Session: src})
	}
	return nil
}
