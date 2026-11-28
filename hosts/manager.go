// manager.go holds the manager: the hosts this server reaches, one link to each.

package hosts

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// Options configure a manager.
type Options struct {
	// Registry reads the hosts the user named.
	Registry func() (Registry, error)
	// Owner names this server on every host, so that servers never take each other's windows.
	Owner string
	// Scrollback is how many lines of history a host keeps for each program. Zero is a default.
	Scrollback int
	// Retry and Patience go to each link. Zero is the link's default.
	Retry, Patience time.Duration
	// Logf receives what the manager has to say. Nil discards it.
	Logf func(format string, args ...any)
}

// defaultScrollback is the history a host keeps for each program when Options.Scrollback is zero.
const defaultScrollback = 10000

// Manager starts programs on other hosts and keeps them reachable. It is the multiplexer's mux.Hosts.
type Manager struct {
	o Options

	mu     sync.Mutex
	hosts  map[string]*host
	closed bool
}

// New makes a manager. It reaches no host until a program asks for one.
func New(o Options) *Manager {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.Scrollback <= 0 {
		o.Scrollback = defaultScrollback
	}
	if o.Registry == nil {
		o.Registry = func() (Registry, error) { return Registry{}, nil }
	}
	return &Manager{o: o, hosts: map[string]*host{}}
}

// Owner names a server by the machine it runs on and its socket.
func Owner(socket string) string {
	machine, _ := os.Hostname()
	sum := sha256.Sum256([]byte(machine + "\x00" + socket))
	return hex.EncodeToString(sum[:6])
}

// newKey names a new program on its host.
func newKey() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Spawn starts a program on a host. It returns at once: the program starts once the host answers.
func (m *Manager) Spawn(name string, spawn mux.RemoteSpawn, sink mux.Sink) (mux.Backend, error) {
	h, err := m.host(name)
	if err != nil {
		return nil, err
	}
	r := newRemote(h, newKey(), spawn, sink)
	h.add(r)
	if c, session := h.readyConnection(); c != nil {
		r.start(c, session)
	}
	return r, nil
}

// host is the host of a name, reached on first use.
func (m *Manager) host(name string) (*host, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("the server is closing")
	}
	if h := m.hosts[name]; h != nil {
		return h, nil
	}
	reg, err := m.o.Registry()
	if err != nil {
		return nil, err
	}
	cfg := reg.Find(name)
	if err := cfg.Check(); err != nil {
		return nil, err
	}
	h := newHost(m, cfg)
	m.hosts[name] = h
	h.link.Connect()
	return h, nil
}

// Status is what a listing says about a host.
type Status struct {
	Name    string
	Kind    string
	Phase   link.Phase
	Since   time.Time
	Message string
	// Version is tmux's on the host, once a connection learned it.
	Version  string
	Programs int
}

// Status describes each host this server reached, by name.
func (m *Manager) Status() []Status {
	m.mu.Lock()
	hosts := make([]*host, 0, len(m.hosts))
	for _, h := range m.hosts {
		hosts = append(hosts, h)
	}
	m.mu.Unlock()
	out := make([]Status, 0, len(hosts))
	for _, h := range hosts {
		h.mu.Lock()
		kind := h.cfg.Kind
		if kind == "" {
			kind = "ssh"
		}
		out = append(out, Status{
			Name: h.cfg.Name, Kind: kind, Phase: h.state.Phase, Since: h.state.Since, Message: h.state.Message,
			Version: h.version, Programs: len(h.remotes),
		})
		h.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Connect reaches a host now, or tries again at once.
func (m *Manager) Connect(name string) error {
	h, err := m.host(name)
	if err != nil {
		return err
	}
	h.link.Connect()
	return nil
}

// Disconnect drops the link to a host. Its programs keep running there.
func (m *Manager) Disconnect(name string) error {
	m.mu.Lock()
	h := m.hosts[name]
	m.mu.Unlock()
	if h == nil {
		return errors.New("this server has not reached " + name)
	}
	h.link.Disconnect()
	return nil
}

// Shutdown waits up to a deadline for each host to take the commands already sent, such as the ends of programs,
// then drops every link.
func (m *Manager) Shutdown(deadline time.Duration) {
	m.mu.Lock()
	m.closed = true
	hosts := make([]*host, 0, len(m.hosts))
	for _, h := range m.hosts {
		hosts = append(hosts, h)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Add(1)
		go func(h *host) {
			defer wg.Done()
			if c := h.connection(); c != nil {
				// tmux answers in order, so an answer to this means it took everything before it.
				flushed := make(chan struct{})
				_ = c.Send(func([]tmuxctl.Result) { close(flushed) }, tmuxctl.Cmd{"display-message", "-p", "gmux"})
				select {
				case <-flushed:
				case <-time.After(deadline):
				}
			}
			h.close()
		}(h)
	}
	wg.Wait()
}
