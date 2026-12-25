// follow.go shows the sessions of a host as the host gets them, with nobody asking.

package hosts

import (
	"errors"
	"strings"
	"sync"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// follower is what the manager knows of the hosts it follows.
type follower struct {
	// mu guards the fields. It is a leaf lock.
	mu sync.Mutex
	// noted is the hosts an ssh command of the user's reached, by name. Nobody registered them.
	noted map[string]Host
	// had is the sessions each followed host had at the last look.
	had map[string]set.Set[string]
	// left counts the times the user disconnected each host.
	left map[string]int
	// servers is the process of the tmux server each host had at the last look.
	servers map[string]string
	// silent is why the tmux of each host gave no answer at the last look. Empty is a tmux that did.
	silent map[string]string
}

// serverLine is the line of a listing that names the process of the tmux server. No line of a window starts so.
const serverLine = "p #{pid}"

// serverOf reads that line out of a listing. mark is what starts each line of tmux in it.
func serverOf(out, mark string) string {
	for _, line := range strings.Split(out, "\n") {
		if pid, ok := strings.CutPrefix(line, mark+"p "); ok {
			return pid
		}
	}
	return ""
}

// serverSeen takes the process of the tmux server a host has now. Another
// process than at the last look is another server: each of its sessions is
// new, whatever its name. A view the user closed of the one counts no more.
func (m *Manager) serverSeen(name, pid string) {
	if pid == "" {
		return
	}
	m.follow.mu.Lock()
	defer m.follow.mu.Unlock()
	if m.follow.servers == nil {
		m.follow.servers = map[string]string{}
	}
	if last := m.follow.servers[name]; last != "" && last != pid {
		delete(m.follow.had, name)
	}
	m.follow.servers[name] = pid
}

// Note keeps a host that an ssh command of the user's reached. A registered host of that name stands over it. A
// host that cannot be reached as it is written is not kept, and Note reports false.
func (m *Manager) Note(h Host) bool {
	if h.Check() != nil {
		return false
	}
	m.follow.mu.Lock()
	defer m.follow.mu.Unlock()
	if m.follow.noted == nil {
		m.follow.noted = map[string]Host{}
	}
	m.follow.noted[h.Name] = h
	return true
}

// find is the host of a name: the one the user registered, else the one an ssh command reached, else an ssh
// destination.
func (m *Manager) find(name string) (Host, error) {
	reg, err := m.o.Registry()
	if err != nil {
		return Host{}, err
	}
	for _, h := range reg.Hosts {
		if h.Name == name {
			return h, nil
		}
	}
	m.follow.mu.Lock()
	defer m.follow.mu.Unlock()
	if h, ok := m.follow.noted[name]; ok {
		return h, nil
	}
	return Host{Name: name}, nil
}

// Follow shows each session of a host that the host did not have at the last look. At the first look that is every
// session no session of the multiplexer shows. A session the user closed stays closed while the host keeps it.
func (m *Manager) Follow(mx *mux.Mux, name string) ([]*mux.Session, error) {
	m.follow.mu.Lock()
	left := m.follow.left[name]
	m.follow.mu.Unlock()
	names, whole, err := m.sessions(name, true)
	if errors.Is(err, errSignIn) {
		// The link that signs in may wait for the user. A later look finds what the host has.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m.follow.mu.Lock()
	gone := m.follow.left[name] != left
	m.follow.mu.Unlock()
	if gone {
		// The user disconnected the host while it answered.
		return nil, nil
	}
	shown := set.New[string]()
	for _, info := range mx.List() {
		if info.Host == name {
			shown.Add(info.Target)
		}
	}
	m.follow.mu.Lock()
	had, known := m.follow.had[name]
	now := set.New[string]()
	if !whole {
		// A session of the tmux that gave no answer can still be there, and a view of it the user closed stays closed.
		now = now.Union(had)
	}
	for _, target := range names {
		now.Add(target)
	}
	if m.follow.had == nil {
		m.follow.had = map[string]set.Set[string]{}
	}
	m.follow.had[name] = now
	m.follow.mu.Unlock()
	var made []*mux.Session
	for _, target := range names {
		if shown.Contains(target) || known && had.Contains(target) {
			continue
		}
		s, err := m.Mirror(mx, name, target)
		if err != nil {
			return made, err
		}
		made = append(made, s)
	}
	return made, nil
}

// showed adds a session that is shown now to what its host had. A view the user closes before the next look then
// stays closed.
func (m *Manager) showed(name, target string) {
	m.follow.mu.Lock()
	defer m.follow.mu.Unlock()
	if m.follow.had == nil {
		m.follow.had = map[string]set.Set[string]{}
	}
	had, ok := m.follow.had[name]
	if !ok {
		had = set.New[string]()
	}
	had.Add(target)
	m.follow.had[name] = had
}

// forgot takes a session out of what a host had at the last look, so that the next look shows it when it is there.
func (m *Manager) forgot(name, target string) {
	m.follow.mu.Lock()
	defer m.follow.mu.Unlock()
	if had, ok := m.follow.had[name]; ok {
		had.Remove(target)
	}
}

// Followed tells the manager which hosts are followed now. It forgets what the others had, so a host that comes
// back shows all it has.
func (m *Manager) Followed(names []string) {
	keep := set.New[string]()
	for _, name := range names {
		keep.Add(name)
	}
	m.follow.mu.Lock()
	defer m.follow.mu.Unlock()
	for name := range m.follow.had {
		if !keep.Contains(name) {
			delete(m.follow.had, name)
		}
	}
}
