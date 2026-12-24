// retire.go holds the end of a keeper. A host that keeps no program of this server loses its link, and tmux there
// loses gmux's session.

package hosts

import (
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// idle reports a keeper with no program, no end to deliver, no orphan and no mirror on its connection. The caller
// holds the host's lock.
func (h *host) idle() bool {
	return h.mirror == nil && len(h.remotes) == 0 && len(h.kills) == 0 && len(h.orphans) == 0 && len(h.riders) == 0
}

// retireIfIdle takes the keeper of a host away once it keeps nothing.
func (h *host) retireIfIdle() {
	h.mu.Lock()
	idle := h.idle() && !h.retired
	h.mu.Unlock()
	if idle {
		go h.m.retire(h)
	}
}

// retire takes a keeper that still keeps nothing away from the manager, then ends it. A program that comes later
// starts a keeper of its own.
func (m *Manager) retire(h *host) {
	m.mu.Lock()
	h.mu.Lock()
	ok := !m.closed && !h.retired && h.idle()
	if ok {
		h.retired = true
		if m.hosts[h.cfg.Name] == h {
			delete(m.hosts, h.cfg.Name)
		}
		for i, held := range m.held {
			if held == h {
				m.held = append(m.held[:i], m.held[i+1:]...)
				break
			}
		}
		m.retiring.Add(1)
	}
	h.mu.Unlock()
	m.mu.Unlock()
	if !ok {
		return
	}
	defer m.retiring.Done()
	h.logf("%s: no program of this server is left there: closing its link", h.cfg.Name)
	h.retireKeeper(sessionsWait)
}

// retireKeeper drops a keeper's link. This covers then, on a tmux host the link reached. It takes the session
// this server marked as its own away when that holds nothing but its anchor window. Any other session stays
// as it is.
func (h *host) retireKeeper(wait time.Duration) {
	// The commands sent before, such as the end of a program, reach tmux before the link goes.
	h.flush(wait)
	h.mu.Lock()
	reached := h.state.EverUp || h.state.Phase == link.Connecting || h.state.Phase == link.Up
	id, released, gmux, bare, own := h.anchor, h.released, h.gmux || h.cfg.Gmux, h.kind != "", h.own
	h.mu.Unlock()
	h.close()
	// Only tmux has a session of gmux's to take away, and only one this server marked as its own goes.
	if gmux || bare || !reached || released || !own || id == "" {
		return
	}
	if err := unanchor(h.cfg, h.m.o.Owner, id, wait); err != nil {
		h.logf("%s: cannot take gmux's session away: %v", h.cfg.Name, err)
	}
}

// flush waits up to a deadline for tmux to take every command sent on the connection there is now, and reports
// whether it took them. tmux answers in order, so an answer to a last command means it took everything before it.
func (h *host) flush(deadline time.Duration) bool {
	if b := h.conn(); b != nil {
		return b.flush(deadline)
	}
	c := h.connection()
	if c == nil {
		return false
	}
	flushed := make(chan struct{})
	_ = c.Send(func([]tmuxctl.Result) { close(flushed) }, tmuxctl.Cmd{"display-message", "-p", "gmux"})
	select {
	case <-flushed:
		return true
	case <-time.After(deadline):
		h.logf("%s: tmux did not take the last commands within %v", h.cfg.Name, deadline)
		return false
	}
}
