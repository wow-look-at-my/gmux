// handoff.go holds the handoff: every session written out for a server that
// takes this's place in the same process. The process replaces its own
// program, so the programs of the panes stay its children and their terminals
// stay open.

package mux

import (
	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
	"golang.org/x/sys/unix"
)

// Handoff is the sessions of a multiplexer on their way to the next server.
type Handoff struct {
	// State is every session. A program on this machine has its terminal and its screen in it after Freeze.
	State State

	local  map[layout.ID]*Pane
	frozen []*localBackend
	fds    []int
}

// Handoff writes out every session. The programs run on, and the state has no terminal in it until Freeze.
func (m *Mux) Handoff() *Handoff {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := &Handoff{State: m.save(true), local: map[layout.ID]*Pane{}}
	env := map[string][]string{}
	for _, s := range m.sessions {
		env[s.Name] = s.env
		for _, w := range s.windows {
			for id, p := range w.panes {
				h.local[id] = p
			}
		}
	}
	for i := range h.State.Sessions {
		h.State.Sessions[i].Env = env[h.State.Sessions[i].Name]
	}
	return h
}

// each calls fn with every pane of the state that is written out whole.
func (h *Handoff) each(fn func(saved *SavedPane)) {
	for i := range h.State.Sessions {
		for j := range h.State.Sessions[i].Windows {
			panes := h.State.Sessions[i].Windows[j].Panes
			for k := range panes {
				if !panes[k].Shared {
					fn(&panes[k])
				}
			}
		}
	}
}

// Freeze stops the output of every program of this machine from reaching its screen. It writes the screen and a
// copy of the terminal into the state. The copy stays open across an exec. Output that comes later is kept for
// Late. Call it last: the panes show nothing new from here on.
func (h *Handoff) Freeze() {
	h.each(func(saved *SavedPane) {
		p := h.local[saved.ID]
		if p == nil || saved.Host != "" {
			return
		}
		b, ok := p.backend.(*localBackend)
		if !ok {
			return
		}
		select {
		case <-b.pty.Done():
			saved.Gone = true
			return
		default:
		}
		fd, err := b.freeze()
		if err != nil {
			// The terminal closed under the copy: the program is ending.
			saved.Gone = true
			return
		}
		h.frozen = append(h.frozen, b)
		h.fds = append(h.fds, fd)
		p.mu.Lock()
		saved.Screen = p.screen.Replay()
		saved.Cols, saved.Rows = p.screen.Size()
		p.mu.Unlock()
		saved.Fd, saved.Pid = fd, b.pty.Pid()
	})
}

// Late writes the output that came since Freeze into the state. Call it right before the exec.
func (h *Handoff) Late() {
	h.each(func(saved *SavedPane) {
		if saved.Pid == 0 {
			return
		}
		if b, ok := h.local[saved.ID].backend.(*localBackend); ok {
			saved.Late = b.kept()
		}
	})
}

// Thaw undoes Freeze when no exec happened: the programs' output reaches their screens again.
func (h *Handoff) Thaw() {
	for _, b := range h.frozen {
		b.thaw()
	}
	for _, fd := range h.fds {
		unix.Close(fd)
	}
	h.frozen, h.fds = nil, nil
}

// adoptPane makes the pane of a program that a handoff carried over: its terminal, its process, its screen and
// its id. The caller holds the lock.
func (m *Mux) adoptPane(w *Window, saved SavedPane) (*Pane, error) {
	// The program knows its pane by the id in its environment, so the pane keeps it.
	next := m.nextID.pane
	m.nextID.pane = int(saved.ID) - 1
	p := m.newPane(w, max(1, saved.Cols), max(1, saved.Rows), saved.Dir, "")
	m.nextID.pane = max(next, p.ID)
	_, _ = p.screen.Write(saved.Screen)
	_, _ = p.screen.Write(saved.Late)
	p.restoreStatus(saved, m.now())
	// The pane holds its lock while the reader starts, so no output reaches the screen before its callbacks are set.
	p.mu.Lock()
	backend, err := adoptLocal(uintptr(saved.Fd), saved.Pid, p)
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	backend.SetCellSize(m.cellSize())
	p.attach(backend)
	p.mu.Unlock()
	p.run()
	return p, nil
}

// ReleaseRemote lets go of every program on another host and leaves it running there. The programs of this
// machine stay as they are.
func (m *Mux) ReleaseRemote() {
	m.mu.Lock()
	var backends set.Set[Backend]
	for _, s := range m.sessions {
		for _, w := range s.windows {
			for _, p := range w.panes {
				if p.backend.Host() != "" && !backends.Contains(p.backend) {
					backends.Add(p.backend)
				}
			}
		}
	}
	m.mu.Unlock()
	for b := range backends.All() {
		b.Release()
	}
}
