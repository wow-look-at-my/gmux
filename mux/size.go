// size.go holds how the clients of a session decide its size.

package mux

import (
	"time"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// Attach records a client's window area and resizes the session to the smallest area of the clients that count. A
// new client, or a client with a new area, counts as input.
func (m *Mux) Attach(s *Session, client, cols, rows int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	old, ok := s.sizes[client]
	if !ok || old.cols != cols || old.rows != rows {
		old = size{cols: cols, rows: rows, input: now}
	}
	s.sizes[client] = old
	s.used = now
	if !s.watched.Swap(true) {
		// The window on screen was out of sight until now. The client sees what marked it.
		if w := s.window(); w != nil {
			w.unmark()
			m.emit(Event{Kind: Changed, Session: s})
		}
	}
	m.fit(s)
}

// Detach forgets a client's window area.
func (m *Mux) Detach(s *Session, client int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(s.sizes, client)
	s.watched.Store(len(s.sizes) > 0)
	if s.mirror != nil && len(s.sizes) == 0 {
		// The host may give the session another size, or the link another client, while nobody looks here.
		s.mirror.sized = false
	}
	m.fit(s)
}

// Input records that the user of a client typed or used the pointer. The client counts again, and the clients that
// had no input for Config.Idle before it stop counting.
func (m *Mux) Input(s *Session, client int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sz, ok := s.sizes[client]
	if !ok {
		return
	}
	sz.input, sz.ignored = m.now(), false
	s.sizes[client] = sz
	m.fit(s)
}

// Claim sizes a session to one client. The other clients stop counting until their next input.
func (m *Mux) Claim(s *Session, client int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := s.sizes[client]; !ok {
		return
	}
	now := m.now()
	for id, sz := range s.sizes {
		if id == client {
			sz.input, sz.ignored = now, false
		} else {
			sz.ignored = true
		}
		s.sizes[id] = sz
	}
	m.fit(s)
}

// counts reports whether a client sizes its session. A claimed-away client
// does not count.
func (m *Mux) counts(sz size, newest time.Time) bool {
	if sz.ignored {
		return false
	}
	return m.cfg.Idle <= 0 || newest.Sub(sz.input) <= m.cfg.Idle
}

// fit sizes the session to the smallest client that counts, or to the smallest client when none counts. A session
// with no client keeps its size. The caller holds the lock.
func (m *Mux) fit(s *Session) {
	cols, rows := m.smallest(s, true)
	if cols == 0 {
		cols, rows = m.smallest(s, false)
	}
	if cols <= 0 || rows <= 0 {
		return
	}
	// A mirror says no size to tmux until a client shows it here. The first client says its size, changed or not.
	first := s.mirror != nil && !s.mirror.sized
	if !first && cols == s.cols && rows == s.rows {
		return
	}
	if s.mirror != nil {
		s.mirror.sized = true
	}
	s.cols, s.rows = cols, rows
	if s.mirror != nil {
		// tmux sizes a mirrored session's windows, and reports the layouts that follow.
		s.mirror.Authority.Size(cols, rows)
		return
	}
	for _, w := range s.windows {
		w.arrange()
	}
	m.emit(Event{Kind: Changed, Session: s})
}

// smallest is the smallest area of a session's clients, of only those that count when counted is set. The caller
// holds the lock.
func (m *Mux) smallest(s *Session, counted bool) (cols, rows int) {
	var newest time.Time
	for _, sz := range s.sizes {
		if !sz.ignored && sz.input.After(newest) {
			newest = sz.input
		}
	}
	for _, sz := range s.sizes {
		if counted && !m.counts(sz, newest) {
			continue
		}
		if cols == 0 || sz.cols < cols {
			cols = sz.cols
		}
		if rows == 0 || sz.rows < rows {
			rows = sz.rows
		}
	}
	return cols, rows
}

// area is the cells a session's windows lay their panes out in.
func (s *Session) area() layout.Rect { return layout.Rect{W: s.cols, H: s.rows} }
