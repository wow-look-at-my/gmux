// manager.go holds the manager: the hosts this server reaches, one link to each.

package hosts

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// Options configure a manager.
type Options struct {
	// Registry reads the hosts the user named.
	Registry func() (Registry, error)
	// Save writes the hosts the user named. Nil is a server whose hosts cannot change.
	Save func(Registry) error
	// Owner names this server on every host, so that servers never take each other's windows.
	Owner string
	// Scrollback is how many lines of history a host keeps for each program. Zero is a default.
	Scrollback int
	// Retry and Patience go to each link. Zero is the link's default.
	Retry, Patience time.Duration
	// Logf receives what the manager has to say. Nil discards it.
	Logf func(format string, args ...any)
	// SSHConfig is the ssh config file whose hosts a user can pick from. Empty reads none.
	SSHConfig string
	// Orphans hears of the programs of this server on a host that no pane holds. It runs on a goroutine of its own.
	Orphans func(host string, orphans []mux.Orphan)
	// ControlDir is where gmux keeps the sockets of the ssh masters it owns. Empty is DefaultControlDir.
	ControlDir string
	// BeatLimit is how long a host may stay silent before its connection counts as dead. Zero is a default.
	BeatLimit time.Duration
	// PauseAfter is how old the output tmux holds for this server may get before tmux pauses the pane. tmux counts whole seconds.
	PauseAfter time.Duration
}

// pauseAfter is the default of Options.PauseAfter.
const pauseAfter = 5 * time.Second

// pauseFlag is the client flag that sets how soon tmux pauses a pane this server falls behind on.
func (o Options) pauseFlag() string {
	return "pause-after=" + strconv.Itoa(max(1, int(o.PauseAfter/time.Second)))
}

// defaultScrollback is the history a host keeps for each program when Options.Scrollback is zero.
const defaultScrollback = 10000

// Manager starts programs on other hosts and keeps them reachable. It is the multiplexer's mux.Hosts.
type Manager struct {
	o Options

	mu     sync.Mutex
	hosts  map[string]*host
	closed bool
	// holding keeps new hosts from connecting, and held is the hosts it kept back.
	holding bool
	held    []*host
	// mirrors are the links that show sessions of the user's.
	mirrors []*host

	// editMu makes one change of the user's hosts at a time.
	editMu sync.Mutex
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
	if o.ControlDir == "" {
		o.ControlDir = DefaultControlDir()
	}
	if o.BeatLimit <= 0 {
		o.BeatLimit = beatLimit
	}
	if o.PauseAfter <= 0 {
		o.PauseAfter = pauseAfter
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
	cfg.controlDir = m.o.ControlDir
	if cfg.OwnMaster {
		if err := checkMasterSocket(m.o.ControlDir, cfg.Name); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(m.o.ControlDir, 0o700); err != nil {
			return nil, err
		}
	}
	h := newHost(m, cfg)
	m.hosts[name] = h
	if m.holding {
		m.held = append(m.held, h)
	} else {
		h.link.Connect()
	}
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

// Up names the hosts whose link is up, sorted.
func (m *Manager) Up() []string {
	var up []string
	for _, s := range m.Status() {
		if s.Phase == link.Up {
			up = append(up, s.Name)
		}
	}
	return up
}

// Names are the hosts a user can pick from: those this server reached. This also covers the registered hosts, and
// the hosts of the ssh config, each name once, in that order.
func (m *Manager) Names() []string {
	var names []string
	seen := set.New[string]()
	add := func(name string) {
		if name != "" && name != mux.LocalHost && !seen.Contains(name) {
			seen.Add(name)
			names = append(names, name)
		}
	}
	for _, s := range m.Status() {
		add(s.Name)
	}
	if reg, err := m.o.Registry(); err == nil {
		for _, h := range reg.Hosts {
			add(h.Name)
		}
	}
	if m.o.SSHConfig != "" {
		for _, name := range SSHConfigHosts(m.o.SSHConfig) {
			add(name)
		}
	}
	return names
}

// List describes the registered hosts, in the registry's order, then the other hosts this server reached.
func (m *Manager) List() []string {
	var names []string
	seen := set.New[string]()
	add := func(name string) {
		if !seen.Contains(name) {
			seen.Add(name)
			names = append(names, name)
		}
	}
	if reg, err := m.o.Registry(); err == nil {
		for _, h := range reg.Hosts {
			add(h.Name)
		}
	}
	for _, s := range m.Status() {
		add(s.Name)
	}
	lines := make([]string, 0, len(names))
	for _, name := range names {
		lines = append(lines, m.Describe(name))
	}
	return lines
}

// Describe is one line about a host: how it is reached, its tmux, and the state of its link.
func (m *Manager) Describe(name string) string {
	m.mu.Lock()
	h := m.hosts[name]
	m.mu.Unlock()
	if h == nil {
		// A host nobody reached is read from the registry. A pane's own host never is: a frame reads this.
		cfg := Host{Name: name}
		if reg, err := m.o.Registry(); err == nil {
			cfg = reg.Find(name)
		}
		return name + " · " + reachedBy(cfg) + " · not reached yet"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	parts := []string{name, reachedBy(h.cfg)}
	if h.version != "" && !h.gmux {
		parts = append(parts, "tmux "+h.version)
	}
	if h.packed {
		parts = append(parts, "zstd")
	}
	message := h.state.Message
	if h.state.Phase == link.Up && !h.ready {
		// A link that is up still finds its programs again before they take keys.
		message = "finding its programs"
	}
	if message != "" {
		parts = append(parts, message)
	}
	return strings.Join(append(parts, programs(len(h.remotes))), " · ")
}

// reachedBy says how a host is reached.
func reachedBy(cfg Host) string {
	switch t := cfg.Transport(); t.Kind {
	case "command":
		return strings.Join(t.Argv, " ")
	case "local":
		if cfg.Gmux {
			return "gmux on this machine"
		}
		return "tmux on this machine"
	default:
		return "ssh " + t.Dest
	}
}

func programs(n int) string {
	if n == 1 {
		return "1 program"
	}
	return strconv.Itoa(n) + " programs"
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
	hosts := make([]*host, 0, len(m.hosts)+len(m.mirrors))
	for _, h := range m.hosts {
		hosts = append(hosts, h)
	}
	hosts = append(hosts, m.mirrors...)
	m.mirrors = nil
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
