// terminal.go holds what the multiplexer knows about the terminals that show it, and passes on to every pane.

package mux

import (
	"sync"

	"github.com/wow-look-at-my/go-tmux/keys"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// tristate is a fact about the terminal that nobody has reported yet, or that is one way or the other.
type tristate int8

const (
	unknown tristate = iota
	yes
	no
)

func tri(on bool) tristate {
	if on {
		return yes
	}
	return no
}

// outside is what the terminal of the client that reported last is like.
type outside struct {
	mu       sync.Mutex
	colors   map[int][3]uint8
	dark     tristate
	clusters tristate
	pictures tristate
	// identity is the name a pane gives for the terminal, and cell the pixels of one of its cells.
	identity string
	cell     [2]int
}

// SetPictures records whether the terminal shows pictures. A program in a pane that asks is then answered. One
// on a terminal that shows none gets no answer and draws what it draws there.
func (m *Mux) SetPictures(on bool) {
	m.out.mu.Lock()
	changed := m.out.pictures != tri(on)
	m.out.pictures = tri(on)
	m.out.mu.Unlock()
	if !changed {
		return
	}
	for _, p := range m.everyPane() {
		p.mu.Lock()
		p.screen.SetPictures(on)
		p.mu.Unlock()
	}
}

// SetColor records one colour of the terminal: a palette index, or one of the vt.Slot values. A program in a pane
// that asks for the colour gets this answer.
func (m *Mux) SetColor(slot int, r, g, b uint8) {
	m.out.mu.Lock()
	defer m.out.mu.Unlock()
	if m.out.colors == nil {
		m.out.colors = map[int][3]uint8{}
	}
	m.out.colors[slot] = [3]uint8{r, g, b}
}

// color is the terminal's colour for a slot. It runs under a pane's lock, so it takes no other lock of the
// multiplexer.
func (m *Mux) color(slot int) (r, g, b uint8, ok bool) {
	m.out.mu.Lock()
	defer m.out.mu.Unlock()
	c, ok := m.out.colors[slot]
	return c[0], c[1], c[2], ok
}

// everyPane is every pane of every session.
func (m *Mux) everyPane() []*Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	var panes []*Pane
	for _, s := range m.sessions {
		for _, w := range s.windows {
			for _, p := range w.panes {
				panes = append(panes, p)
			}
		}
	}
	return panes
}

// SetScheme records whether the terminal shows a dark colour scheme, and tells the programs that asked to hear.
func (m *Mux) SetScheme(dark bool) {
	m.out.mu.Lock()
	changed := m.out.dark != tri(dark)
	m.out.dark = tri(dark)
	m.out.mu.Unlock()
	if !changed {
		return
	}
	for _, p := range m.everyPane() {
		p.mu.Lock()
		p.screen.SetScheme(dark)
		p.mu.Unlock()
	}
}

// SetClusters records whether the terminal measures text by grapheme cluster. Every pane then measures the way
// the terminal that draws it does.
func (m *Mux) SetClusters(on bool) {
	m.out.mu.Lock()
	changed := m.out.clusters != tri(on)
	m.out.clusters = tri(on)
	m.out.mu.Unlock()
	if !changed {
		return
	}
	for _, p := range m.everyPane() {
		p.mu.Lock()
		p.screen.SetClusters(on)
		p.mu.Unlock()
	}
}

// describe gives a new pane's screen what is known of the terminal. The caller holds the multiplexer's lock.
func (m *Mux) describe(screen *vt.Screen) {
	m.out.mu.Lock()
	dark, pictures, identity, cell := m.out.dark, m.out.pictures, m.out.identity, m.out.cell
	m.out.mu.Unlock()
	if dark != unknown {
		screen.SetScheme(dark == yes)
	}
	screen.SetPictures(pictures == yes)
	screen.SetIdentity(identity)
	screen.SetCellSize(cell[0], cell[1])
	screen.OnColor(m.color)
}

// codepoints reports whether the terminal is known to measure each code point alone.
func (m *Mux) codepoints() bool {
	m.out.mu.Lock()
	defer m.out.mu.Unlock()
	return m.out.clusters == no
}

// Locate names the session and the window a pane is in. ok is false for a pane that is gone.
func (m *Mux) Locate(p *Pane) (session, window string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		for _, w := range s.windows {
			if w.panes[layout.ID(p.ID)] == p {
				return s.Name, w.Name, true
			}
		}
	}
	return "", "", false
}

// Progress is the progress a session shows on its terminal: the pane in focus when it reports any, and else the
// first pane that does.
func (m *Mux) Progress(s *Session) vt.Progress {
	m.mu.Lock()
	var panes []*Pane
	if w := s.window(); w != nil {
		if p := w.panes[w.active]; p != nil {
			panes = append(panes, p)
		}
	}
	for _, w := range s.windows {
		for _, placed := range w.tree.Panes() {
			if p := w.panes[placed]; p != nil {
				panes = append(panes, p)
			}
		}
	}
	m.mu.Unlock()
	for _, p := range panes {
		p.mu.Lock()
		progress := p.screen.Progress()
		p.mu.Unlock()
		if progress.State != vt.ProgressNone {
			return progress
		}
	}
	return vt.Progress{}
}

// Focus tells the pane's program that a client's terminal, with the pane in focus, gained or lost the focus. The
// program hears only of the first client to arrive and the last to leave, and only when it asked.
func (p *Pane) Focus(client int, gained bool) {
	p.mu.Lock()
	had := len(p.focused) > 0
	if gained {
		if p.focused == nil {
			p.focused = map[int]bool{}
		}
		p.focused[client] = true
	} else {
		delete(p.focused, client)
	}
	has := len(p.focused) > 0
	wants := p.screen.Modes().FocusEvents
	p.mu.Unlock()
	if had != has && wants {
		p.Input(keys.Focus(has))
	}
}
