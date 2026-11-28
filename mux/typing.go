// typing.go holds the panes that take the keys typed into any of them. They can be in any window of any session, and
// their programs can run on any host.

package mux

import "slices"

// SetTyping puts a pane among the panes that take each other's keys, or takes it out.
func (m *Mux) SetTyping(p *Pane, on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if on == m.typing[p] {
		return
	}
	if on {
		if m.typing == nil {
			m.typing = map[*Pane]bool{}
		}
		m.typing[p] = true
	} else {
		delete(m.typing, p)
	}
	m.typingChanged()
}

// StopTyping takes every pane out of the set.
func (m *Mux) StopTyping() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.typing) == 0 {
		return
	}
	clear(m.typing)
	m.typingChanged()
}

// Typing lists the panes that take each other's keys, by id.
func (m *Mux) Typing() []*Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.typingPanes()
}

// TypedBy is the panes a key typed into a pane goes to: every pane of the set. This holds when the pane is in it, else the pane.
func (m *Mux) TypedBy(p *Pane) []*Pane {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.typing[p] {
		return []*Pane{p}
	}
	return m.typingPanes()
}

// typingPanes lists the set by id. The caller holds the lock.
func (m *Mux) typingPanes() []*Pane {
	panes := make([]*Pane, 0, len(m.typing))
	for p := range m.typing {
		panes = append(panes, p)
	}
	slices.SortFunc(panes, func(a, b *Pane) int { return a.ID - b.ID })
	return panes
}

// typingChanged tells every session, since a client of any of them shows how many panes take the keys. The caller
// holds the lock.
func (m *Mux) typingChanged() {
	for _, s := range m.sessions {
		m.emit(Event{Kind: Changed, Session: s})
	}
}
