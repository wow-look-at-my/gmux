// float.go holds floating panes. Panes over a window's tiled panes, at a place of the user's, in front of each
// other in the order they last took the focus. A floating pane runs on any host, like a tiled one.

package mux

import (
	"errors"
	"slices"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// floatBorder is the cells a floating pane's frame takes on each side.
const floatBorder = 1

// errNoFloats is why a mirror of a tmux session refuses a floating pane.
var errNoFloats = errors.New("tmux owns the panes of a mirrored session, and tmux has no floating pane")

// floating is one floating pane and the cells it takes, its frame included.
type floating struct {
	id   layout.ID
	rect layout.Rect
}

// floatAt is where a floating pane stands among the window's floating panes, or negative.
func (w *Window) floatAt(id layout.ID) int {
	for i, f := range w.floats {
		if f.id == id {
			return i
		}
	}
	return -1
}

// floatRect is where a new floating pane goes: the middle of the window area, thirds of it each way.
func floatRect(area layout.Rect) layout.Rect {
	cols, rows := max(12, area.W*2/3), max(6, area.H*2/3)
	return layout.Rect{X: area.X + (area.W-cols)/2, Y: area.Y + (area.H-rows)/2, W: cols, H: rows}
}

// clampFloat keeps a floating pane inside the window area, and large enough to hold a frame and a cell.
func clampFloat(r, area layout.Rect) layout.Rect {
	r.W = min(max(r.W, 2*floatBorder+2), area.W)
	r.H = min(max(r.H, 2*floatBorder+1), area.H)
	r.X = min(max(r.X, area.X), area.X+area.W-r.W)
	r.Y = min(max(r.Y, area.Y), area.Y+area.H-r.H)
	return r
}

// FloatPane starts a program in a new pane that floats over the active window, and gives it the focus.
func (m *Mux) FloatPane(s *Session, spawn Spawn) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil {
		return errors.New("the session has ended")
	}
	if s.mirror != nil {
		if s.mirror.Floats == nil {
			return errNoFloats
		}
		s.mirror.Floats.Float(w.key)
		return nil
	}
	rect := clampFloat(floatRect(w.frame.Area), w.frame.Area)
	spawn = m.place(s, spawn)
	p, err := m.startPane(w, spawn, max(1, rect.W-2*floatBorder-s.gutter), max(1, rect.H-2*floatBorder))
	if err != nil {
		return err
	}
	id := layout.ID(p.ID)
	w.panes[id] = p
	w.floats = append(w.floats, floating{id: id, rect: rect})
	p.visible.Store(true)
	w.zoomed = false
	w.focus(id)
	w.arrange()
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}

// ToggleFloat floats the active pane over the window, or puts a floating pane back among the tiled ones. That
// ToggleFloat is beside the tiled pane that had the focus before it. The last tiled pane stays tiled.
func (m *Mux) ToggleFloat(s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := s.window()
	if w == nil {
		return errors.New("the session has ended")
	}
	id := w.active
	i := w.floatAt(id)
	if i < 0 && len(w.tree.All()) < 2 {
		return errors.New("a window keeps one tiled pane")
	}
	if s.mirror != nil {
		if s.mirror.Floats == nil {
			return errNoFloats
		}
		if n := s.number(w.panes[id]); n >= 0 {
			s.mirror.Floats.ToggleFloat(paneKey(n))
		}
		return nil
	}
	if i >= 0 {
		w.floats = append(w.floats[:i], w.floats[i+1:]...)
		w.tree.Split(w.tiled(), layout.Columns, id, false)
	} else {
		if !w.dropTab(id) {
			w.tree.Remove(id)
		}
		w.floats = append(w.floats, floating{id: id, rect: clampFloat(floatRect(w.frame.Area), w.frame.Area)})
		// The place the pane left shows another tab, and the focus stays with the pane.
		w.active = id
	}
	w.zoomed = false
	w.arrange()
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}

// MoveFloat puts a floating pane at a place of the window area, frame included, and in front of the others. A
// place partly outside the area moves inside it.
func (m *Mux) MoveFloat(s *Session, p *Pane, rect layout.Rect) {
	m.change(s, func(w *Window) bool {
		i := w.floatAt(layout.ID(p.ID))
		if i < 0 {
			return false
		}
		f := w.floats[i]
		next := clampFloat(rect, w.frame.Area)
		if next == f.rect && i == len(w.floats)-1 {
			return false
		}
		f.rect = next
		w.floats = append(append(w.floats[:i], w.floats[i+1:]...), f)
		w.arrange()
		m.tellFloat(w, f.id)
		return true
	})
}

// order is every pane of the window: the tiled ones in layout order, then the
// floating ones by id.
func (w *Window) order() []layout.ID {
	var ids []layout.ID
	for _, id := range w.tree.All() {
		ids = append(ids, id)
	}
	tiled := len(ids)
	for _, f := range w.floats {
		ids = append(ids, f.id)
	}
	slices.Sort(ids[tiled:])
	return ids
}

// tiled is the pane a change to the tiled layout acts on: the active pane,
// else the tiled pane. That pane had the focus before a floating one took it.
func (w *Window) tiled() layout.ID {
	if w.tree.Has(w.active) && !w.tree.Hidden(w.active) {
		return w.active
	}
	if w.tree.Has(w.previous) && !w.tree.Hidden(w.previous) {
		return w.previous
	}
	return w.tree.Panes()[0]
}

// sizeFloat moves the right or bottom edge of a floating pane by some cells. It reports false for a pane that does
// not float. The caller holds the lock.
func (w *Window) sizeFloat(id layout.ID, side layout.Side, cells int) bool {
	i := w.floatAt(id)
	if i < 0 {
		return false
	}
	r := w.floats[i].rect
	switch side {
	case layout.Left:
		r.W -= cells
	case layout.Right:
		r.W += cells
	case layout.Up:
		r.H -= cells
	case layout.Down:
		r.H += cells
	}
	r = clampFloat(r, w.frame.Area)
	if r == w.floats[i].rect {
		return false
	}
	w.floats[i].rect = r
	w.arrange()
	return true
}

// raise puts a floating pane in front of the others. The caller holds the lock.
func (w *Window) raise(id layout.ID) {
	if i := w.floatAt(id); i >= 0 && i != len(w.floats)-1 {
		f := w.floats[i]
		w.floats = append(append(w.floats[:i], w.floats[i+1:]...), f)
	}
}

// arrangeFloats sizes the terminal of each floating pane to the inside of its frame. A zoomed window shows only
// its active pane. The caller holds the lock.
func (w *Window) arrangeFloats(area layout.Rect) {
	for i := range w.floats {
		f := &w.floats[i]
		f.rect = clampFloat(f.rect, area)
		if w.zoomed {
			continue
		}
		if p := w.panes[f.id]; p != nil {
			w.fit(p, max(1, f.rect.W-2*floatBorder-w.session.gutter), max(1, f.rect.H-2*floatBorder))
		}
	}
}

// dropFloat takes a floating pane whose program ended out of the window. The caller holds the lock.
func (w *Window) dropFloat(id layout.ID) bool {
	i := w.floatAt(id)
	if i < 0 {
		return false
	}
	w.floats = append(w.floats[:i], w.floats[i+1:]...)
	return true
}
