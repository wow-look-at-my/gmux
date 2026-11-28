// adopt.go holds how a new server takes back the programs an earlier one started. By key, from its saved state,
// or as orphans no pane holds.

package hosts

import (
	"sort"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// Adopt takes back a program an earlier server started on a host. It binds at the next connection that finds its
// window, and ends if that connection finds none.
func (m *Manager) Adopt(name, key string, spawn mux.RemoteSpawn, sink mux.Sink) (mux.Backend, error) {
	h, err := m.host(name)
	if err != nil {
		return nil, err
	}
	r := newRemote(h, key, spawn, sink)
	r.started = true
	h.adopt(r)
	return r, nil
}

// Hold keeps new hosts from connecting until Resume.
func (m *Manager) Hold() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.holding = true
}

// Resume connects the hosts that Hold kept back.
func (m *Manager) Resume() {
	m.mu.Lock()
	held := m.held
	m.holding, m.held = false, nil
	m.mu.Unlock()
	for _, h := range held {
		h.link.Connect()
	}
}

// PendingKills are the programs to end at the next connect to each host, by host.
func (m *Manager) PendingKills() map[string][]string {
	m.mu.Lock()
	hosts := make([]*host, 0, len(m.hosts))
	for _, h := range m.hosts {
		hosts = append(hosts, h)
	}
	m.mu.Unlock()
	kills := map[string][]string{}
	for _, h := range hosts {
		h.mu.Lock()
		if len(h.kills) > 0 {
			kills[h.cfg.Name] = append([]string(nil), h.kills...)
		}
		h.mu.Unlock()
	}
	return kills
}

// KillLater ends a program of an earlier server at the next connect to its host.
func (m *Manager) KillLater(name, key string) error {
	h, err := m.host(name)
	if err != nil {
		return err
	}
	h.killLater(key)
	return nil
}

// adopt keeps a program taken back. A window the connection there is now already found for it binds at once.
func (h *host) adopt(r *remote) {
	h.mu.Lock()
	h.remotes = append(h.remotes, r)
	f, orphan := h.orphans[r.key]
	c := h.client
	bind := orphan && h.ready
	if bind {
		delete(h.orphans, r.key)
	}
	h.mu.Unlock()
	h.poke()
	if bind {
		r.rebind(c, f.window, f.pane, f.cols, f.rows)
	}
}

// settle ends a claim. A program taken back while the claim ran finds its window here. The windows nobody holds are
// orphans: the manager hears of them, and a program taken back later binds to its own.
func (h *host) settle(c *tmuxctl.Client, owned map[string]found) {
	type late struct {
		r *remote
		f found
	}
	var binds []late
	h.mu.Lock()
	h.ready = h.client == c
	for _, r := range h.remotes {
		if f, ok := owned[r.key]; ok {
			binds = append(binds, late{r, f})
			delete(owned, r.key)
		}
	}
	h.orphans = owned
	h.mu.Unlock()
	for _, b := range binds {
		b.r.rebind(c, b.f.window, b.f.pane, b.f.cols, b.f.rows)
	}
	if len(owned) == 0 {
		return
	}
	orphans := make([]mux.Orphan, 0, len(owned))
	for key, f := range owned {
		orphans = append(orphans, mux.Orphan{Key: key, Cols: f.cols, Rows: f.rows})
	}
	sort.Slice(orphans, func(i, j int) bool { return orphans[i].Key < orphans[j].Key })
	h.logf("%s: %d windows of this server have no pane here", h.cfg.Name, len(orphans))
	if h.m.o.Orphans != nil {
		go h.m.o.Orphans(h.cfg.Name, orphans)
	}
}
