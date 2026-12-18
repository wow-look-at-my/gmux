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
	// MasterWait is how long an ssh control master may take to open a channel before it counts as hung. Zero is a default.
	MasterWait time.Duration
	// ReachWait is how long a host may take to answer a connection of its own once its master gave no answer. Zero is a default.
	ReachWait time.Duration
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
	// retiring counts the keepers that are being taken away. Shutdown waits for them.
	retiring sync.WaitGroup

	// editMu makes one change of the user's hosts at a time.
	editMu sync.Mutex

	// gateMu guards gates: the gate of each ssh destination, by its ssh command and destination. It is a leaf lock.
	gateMu sync.Mutex
	gates  map[string]*link.Gate
	// owned says, for each ssh host by its master key, whether gmux owns its control master. gateMu guards it.
	owned map[string]bool

	// follow is the hosts whose sessions show with nobody asking.
	follow follower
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
	if o.MasterWait <= 0 {
		o.MasterWait = masterWait
	}
	if o.ReachWait <= 0 {
		o.ReachWait = reachWait
	}
	if o.PauseAfter <= 0 {
		o.PauseAfter = pauseAfter
	}
	return &Manager{o: o, hosts: map[string]*host{}, gates: map[string]*link.Gate{}, owned: map[string]bool{}}
}

// gate is the gate the links to one ssh destination share, so that one of them signs in at a time. A keeper and a
// mirror that start together then make one connection when ssh keeps a control master. Other transports have none.
func (m *Manager) gate(cfg Host) *link.Gate {
	t := cfg.Transport()
	if t.Kind != "ssh" {
		return nil
	}
	key := strings.Join(append(append([]string(nil), t.SSH...), t.Dest), "\x00")
	m.gateMu.Lock()
	defer m.gateMu.Unlock()
	if m.gates[key] == nil {
		m.gates[key] = link.NewGate()
	}
	return m.gates[key]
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
	var (
		r       *remote
		c       *tmuxctl.Client
		session string
		kind    string
	)
	h, err := m.keep(name, func(h *host) {
		r = newRemote(h, newKey(), spawn, sink)
		h.remotes = append(h.remotes, r)
		if h.ready {
			c, session = h.client, h.session
		}
		if h.bare != nil {
			kind = h.bare.kind
		}
	})
	if err != nil {
		return nil, err
	}
	h.poke()
	switch {
	case c != nil:
		r.start(c, session)
	case kind != "":
		r.carry(kind)
	}
	return r, nil
}

// keep finds the host of a name, or makes it and starts its keeper, and runs add under the host's lock. add gives
// the host something to keep. A retire cannot come between the find and add.
func (m *Manager) keep(name string, add func(h *host)) (*host, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("the server is closing")
	}
	h := m.hosts[name]
	fresh := h == nil
	if fresh {
		cfg, err := m.lookHost(name)
		if err != nil {
			return nil, err
		}
		h = newHost(m, cfg)
		m.hosts[name] = h
	}
	h.mu.Lock()
	add(h)
	h.mu.Unlock()
	if fresh {
		if m.holding {
			m.held = append(m.held, h)
		} else {
			h.link.Connect()
		}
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
	// Mirrors counts the links that show sessions of the user's on the host.
	Mirrors int
	// MirrorUp is set while one of those links is up.
	MirrorUp bool
}

// links is the keeper of a host, nil when it has none, and the mirrors of that host.
type links struct {
	keeper  *host
	mirrors []*host
}

// byName is the links of each host this server has a link to.
func (m *Manager) byName() map[string]*links {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := map[string]*links{}
	get := func(name string) *links {
		if all[name] == nil {
			all[name] = &links{}
		}
		return all[name]
	}
	for name, h := range m.hosts {
		get(name).keeper = h
	}
	for _, h := range m.mirrors {
		l := get(h.cfg.Name)
		l.mirrors = append(l.mirrors, h)
	}
	return all
}

// Status describes each host this server has a link to, by name: a keeper, or mirrors only.
func (m *Manager) Status() []Status {
	all := m.byName()
	out := make([]Status, 0, len(all))
	for name, l := range all {
		s := Status{Name: name, Mirrors: len(l.mirrors)}
		for _, h := range l.mirrors {
			h.mu.Lock()
			if h.state.Phase == link.Up {
				s.MirrorUp = true
			}
			if l.keeper == nil && (s.Since.IsZero() || h.state.Phase == link.Up && s.Phase != link.Up) {
				// A host with no keeper shows the state of a mirror, one that is up when there is one.
				s.Kind, s.Phase, s.Since, s.Message, s.Version = h.cfg.Kind, h.state.Phase, h.state.Since, h.state.Message, h.version
			}
			h.mu.Unlock()
		}
		if h := l.keeper; h != nil {
			h.mu.Lock()
			s.Kind, s.Phase, s.Since, s.Message, s.Version = h.cfg.Kind, h.state.Phase, h.state.Since, h.state.Message, h.version
			s.Programs = len(h.remotes)
			h.mu.Unlock()
		}
		if s.Kind == "" {
			s.Kind = "ssh"
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Up names the hosts whose keeper link is up or that have a mirror link that is up, sorted.
func (m *Manager) Up() []string {
	var up []string
	for _, s := range m.Status() {
		if s.Phase == link.Up || s.MirrorUp {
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
	l := m.byName()[name]
	if l == nil {
		// A host with no link is read from the registry. A pane's own host never is: a frame reads this.
		cfg := Host{Name: name}
		if reg, err := m.o.Registry(); err == nil {
			cfg = reg.Find(name)
		}
		return name + " · " + reachedBy(cfg) + " · not connected"
	}
	h := l.keeper
	if h == nil {
		// A host with mirrors only shows a mirror's link, one that is up when there is one.
		h = l.mirrors[0]
		for _, mirror := range l.mirrors {
			mirror.mu.Lock()
			up := mirror.state.Phase == link.Up && mirror.ready
			mirror.mu.Unlock()
			if up {
				h = mirror
				break
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	parts := []string{name, reachedBy(h.cfg)}
	if h.version != "" && !h.gmux {
		parts = append(parts, "tmux "+h.version)
	}
	if h.gmux && h.cfg.auto() {
		parts = append(parts, "gmux")
	}
	if h.packed {
		parts = append(parts, "zstd")
	}
	switch h.kind {
	case bareKept:
		parts = append(parts, "no gmux and no tmux: script keeps the programs")
	case bareRaw:
		parts = append(parts, "no gmux, no tmux and no script: a program ends with its connection")
	}
	message := h.state.Message
	if h.state.Phase == link.Up && !h.ready && h.mirror == nil {
		// A link that is up still finds its programs again before they take keys.
		message = "finding its programs"
	}
	if message != "" {
		parts = append(parts, message)
	}
	if l.keeper != nil {
		parts = append(parts, programs(len(h.remotes)))
	}
	if len(l.mirrors) > 0 {
		parts = append(parts, count(len(l.mirrors), "mirror"))
	}
	return strings.Join(parts, " · ")
}

// reachedBy says how a host is reached.
func reachedBy(cfg Host) string {
	switch t := cfg.Transport(); t.Kind {
	case "command":
		return strings.Join(t.Argv, " ")
	case "local":
		switch {
		case cfg.Gmux:
			return "gmux on this machine"
		case cfg.auto():
			return "this machine"
		}
		return "tmux on this machine"
	default:
		return "ssh " + t.Dest
	}
}

func programs(n int) string { return count(n, "program") }

// count is a number and a noun, plural unless the number is one.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// Connect reaches a host where this server keeps programs now, or tries again at once. On any other host it checks
// that the host answers. A keeper starts there only for a window of this server that no pane holds.
func (m *Manager) Connect(name string) error {
	m.mu.Lock()
	h := m.hosts[name]
	m.mu.Unlock()
	if h != nil {
		h.link.Connect()
		return nil
	}
	cfg, err := m.lookHost(name)
	if err != nil {
		return err
	}
	if err := probe(cfg); err != nil {
		return err
	}
	ours, err := m.holdsOurs(cfg)
	if err != nil || !ours {
		return err
	}
	_, err = m.keep(name, func(*host) {})
	return err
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
// then drops every link. A keeper session left with nothing but its anchor window goes too.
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
			if h.mirror != nil || h.connection() == nil {
				// A host out of reach keeps what it has. The ends of its programs wait in the state file.
				h.flush(deadline)
				h.close()
				return
			}
			h.retireKeeper(deadline)
		}(h)
	}
	wg.Wait()
	m.retiring.Wait()
}
