// Package mux is the multiplexer's model: the sessions, the windows in them, and the panes that run programs.
//
// Mux.mu guards the structure. Each Pane guards its own screen. A goroutine takes Mux.mu before a pane's lock and
// never the other way round.
package mux

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
)

// Config is what every pane the multiplexer starts shares.
type Config struct {
	// Shell is the program a pane runs when no command is given.
	Shell string
	// Scrollback is how many lines of history a pane keeps.
	Scrollback int
	// Term is the TERM a pane's program sees, here and on every other host.
	Term string
	// Terminfo is a directory a program on this machine reads Term's entry from. Empty leaves the host's own entry.
	Terminfo string
	// Socket is the server's address, exported to a pane's program as GMUX.
	Socket string
	// Gutter is the columns at the right edge of every pane that its terminal does not use.
	Gutter int
	// TabRows is the rows at the top of every tiled pane that hold the tabs of its place.
	TabRows int
	// Hosts starts programs on other hosts. Nil keeps every pane on this machine.
	Hosts Hosts
	// Idle is how long a client can go with no input.
	Idle time.Duration
}

// DefaultIdle is the Idle of a server.
const DefaultIdle = 2 * time.Minute

// DefaultTerm is the terminal type a pane's program is told it runs on.
const DefaultTerm = "xterm-256color"

// Default sizes of a session nobody is attached to.
const (
	DefaultCols = 80
	DefaultRows = 24
)

// EventKind says what changed.
type EventKind int

const (
	// Dirty is a visible pane drawing something new.
	Dirty EventKind = iota
	// Changed is the structure moving: a window, a pane, a name, the focus.
	Changed
	// Ended is a session losing its last window.
	Ended
	// Clipboard is a program in a pane setting the clipboard. Text carries what it set.
	Clipboard
	// ClipboardAsk is a program in a pane asking what the clipboard holds.
	ClipboardAsk
	// Bell is a program in a pane ringing the bell. Pane is the pane.
	Bell
	// Notify is a program in a pane asking for a notification. Title and Text carry it, and Pane is the pane.
	Notify
	// Waits is a program in a pane that came to wait for its user, or to ask.
	Waits
)

// Event is one change, sent to every watcher.
type Event struct {
	Kind    EventKind
	Session *Session
	Text    string
	Title   string
	Pane    *Pane
}

// Mux holds every session of one server.
type Mux struct {
	cfg Config

	mu       sync.Mutex
	sessions []*Session
	// order is the names of the sessions in the order of the group row, as a state said it and as a move left it.
	order  []string
	out    outside
	nextID struct{ session, window, pane int }
	// typing is the panes that take the keys typed into any of them.
	typing map[*Pane]bool

	watchMu  sync.RWMutex
	watchers map[int]func(Event)
	watchID  int

	// now is the clock, replaced in a test.
	now func() time.Time
}

// New returns an empty multiplexer.
func New(cfg Config) *Mux {
	if cfg.Shell == "" {
		cfg.Shell = defaultShell()
	}
	if cfg.Term == "" {
		cfg.Term = DefaultTerm
	}
	return &Mux{cfg: cfg, watchers: map[int]func(Event){}, now: time.Now}
}

// defaultShell is the user's shell, or the one every host has.
func defaultShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	return "/bin/sh"
}

// Watch calls fn for every event, from whatever goroutine caused it. fn must not block and must not call back into
// the multiplexer. The function Watch returns stops the calls.
func (m *Mux) Watch(fn func(Event)) (stop func()) {
	m.watchMu.Lock()
	defer m.watchMu.Unlock()
	m.watchID++
	id := m.watchID
	m.watchers[id] = fn
	return func() {
		m.watchMu.Lock()
		defer m.watchMu.Unlock()
		delete(m.watchers, id)
	}
}

func (m *Mux) emit(event Event) {
	m.watchMu.RLock()
	defer m.watchMu.RUnlock()
	for _, fn := range m.watchers {
		fn(event)
	}
}

// Spawn says what a new pane runs and where.
type Spawn struct {
	// Command is the program and its arguments. Empty runs the shell.
	Command []string
	// Dir is the working directory. Empty takes the active pane's when it runs on the same host, or the session's.
	Dir string
	// Host is where the program runs: LocalHost, or the name of another host. Empty is the active pane's host.
	Host string
}

// SessionOptions describe a session to create.
type SessionOptions struct {
	// Name is the session's name. Empty picks the next free number.
	Name string
	// Env is the environment its panes start with.
	Env []string
	// Cols and Rows are the size of the window area before a client attaches.
	Cols, Rows int
	// Kept marks a session that a gmux on another host keeps one program in.
	Kept bool
	// Like is the session a user made this from, on the screen.
	Like *Session
	Spawn
}

// like fills in what a session made from another takes from it. The caller holds the lock.
func (m *Mux) like(opts SessionOptions) SessionOptions {
	from := opts.Like
	if from == nil {
		return opts
	}
	if opts.Env == nil {
		opts.Env = from.env
		// A mirror has no environment of its own. Any session's is nearer the user's than none.
		for _, other := range m.sessions {
			if opts.Env != nil {
				break
			}
			opts.Env = other.env
		}
		if opts.Env == nil {
			opts.Env = os.Environ()
		}
	}
	if opts.Dir == "" && (opts.Host == "" || opts.Host == LocalHost) {
		opts.Dir = from.dir
		// A directory of another host means nothing here.
		if w := from.window(); w != nil {
			if p := w.panes[w.active]; p != nil && p.backend.Host() == "" {
				opts.Dir = p.Dir()
			}
		}
	}
	return opts
}

// NewSession creates a session with one window and one pane.
func (m *Mux) NewSession(opts SessionOptions) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	opts = m.like(opts)
	dir := opts.Dir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	name := opts.Name
	if name == "" {
		// A session on another host takes the host's name, and one here its directory's.
		base := dir
		if host := opts.Host; host != "" && host != LocalHost {
			base = host
		}
		name = m.freeName(base)
	} else if m.find(name) != nil {
		return nil, fmt.Errorf("a session named %q already exists", name)
	}
	cols, rows := opts.Cols, opts.Rows
	if cols <= 0 || rows <= 0 {
		cols, rows = DefaultCols, DefaultRows
	}
	m.nextID.session++
	s := &Session{
		ID: m.nextID.session, Name: name, Created: time.Now(),
		env: opts.Env, dir: dir, cols: cols, rows: rows,
		sizes: map[int]size{}, last: -1, gutter: m.cfg.Gutter, tabRows: m.cfg.TabRows, kept: opts.Kept,
	}
	if opts.Kept {
		s.gutter, s.tabRows = 0, 0
	}
	if _, err := m.addWindow(s, opts.Spawn); err != nil {
		return nil, err
	}
	m.addSession(s)
	m.emit(Event{Kind: Changed, Session: s})
	return s, nil
}

// fallbackName names a session whose directory has no name of its own, such as the root.
const fallbackName = "main"

// freeName names a session that was given no name, after the directory it starts in. A name in use gets a number
// after it. The caller holds the lock.
func (m *Mux) freeName(dir string) string {
	base := filepath.Base(dir)
	if base == "." || base == string(filepath.Separator) {
		base = fallbackName
	}
	name := base
	for n := 2; m.find(name) != nil; n++ {
		name = base + "-" + strconv.Itoa(n)
	}
	return name
}

// find is the session with the given name. The caller holds the lock.
func (m *Mux) find(name string) *Session {
	for _, s := range m.sessions {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// Find is the session a target names: an exact name first, then a unique prefix. An empty target is the session
// used most recently.
func (m *Mux) Find(target string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resolve(target)
}

// resolve is the session a target names. The caller holds the lock.
func (m *Mux) resolve(target string) (*Session, error) {
	if len(m.sessions) == 0 {
		return nil, fmt.Errorf("no sessions")
	}
	if target == "" {
		recent := m.sessions[0]
		for _, s := range m.sessions[1:] {
			if s.used.After(recent.used) {
				recent = s
			}
		}
		return recent, nil
	}
	if s := m.find(target); s != nil {
		return s, nil
	}
	var matches []*Session
	for _, s := range m.sessions {
		if len(s.Name) >= len(target) && s.Name[:len(target)] == target {
			matches = append(matches, s)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("no session named %q", target)
	case 1:
		return matches[0], nil
	}
	return nil, fmt.Errorf("%q names more than one session", target)
}

// Empty reports whether no session is left.
func (m *Mux) Empty() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions) == 0
}

// List describes every session, in the order of the group row.
func (m *Mux) List() []SessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	infos := make([]SessionInfo, 0, len(m.sessions))
	for _, s := range m.sessions {
		infos = append(infos, s.info())
	}

	return infos
}

// Info describes one session. ok is false once the session has ended.
func (m *Mux) Info(s *Session) (info SessionInfo, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.alive(s) {
		return SessionInfo{}, false
	}
	return s.info(), true
}

// alive reports whether the session is still one of the multiplexer's. The caller holds the lock.
func (m *Mux) alive(s *Session) bool {
	for _, other := range m.sessions {
		if other == s {
			return true
		}
	}
	return false
}

// RenameSession gives a session a new name.
func (m *Mux) RenameSession(s *Session, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name == "" {
		return fmt.Errorf("a session name cannot be empty")
	}
	if other := m.find(name); other != nil && other != s {
		return fmt.Errorf("a session named %q already exists", name)
	}
	// A session that came back under a name the order did not know, and takes the name it had, goes back to its place.
	known := slices.Contains(m.order, s.Name)
	s.Name = name
	if at := slices.Index(m.sessions, s); !known && at >= 0 && slices.Contains(m.order, name) {
		m.sessions = slices.Delete(m.sessions, at, at+1)
		m.addSession(s)
	}
	m.emit(Event{Kind: Changed, Session: s})
	return nil
}

// KillSession ends every program of a session and removes it.
func (m *Mux) KillSession(s *Session) {
	m.mu.Lock()
	var panes, kept []*Pane
	seen := set.New[*Pane]()
	for _, w := range s.windows {
		for _, p := range w.panes {
			if seen.Contains(p) {
				continue
			}
			seen.Add(p)
			// A pane that a window of another session shows too keeps running there.
			rest := slices.DeleteFunc(slices.Clone(p.shownIn()), func(other *Window) bool { return other.session == s })
			if len(rest) > 0 {
				p.setWindows(rest...)
				kept = append(kept, p)
				continue
			}
			panes = append(panes, p)
		}
	}
	m.dropSession(s)
	for _, p := range kept {
		p.visible.Store(p.seen())
		p.refit()
	}
	mirror := s.mirror
	m.mu.Unlock()
	for _, p := range kept {
		p.tell(Event{Kind: Changed})
	}
	if mirror != nil {
		// Closing a mirror lets go of the tmux session, which keeps running on its host.
		if mirror.waiting != nil {
			panes = append(panes, mirror.waiting)
		}
		mirror.Authority.Detach()
		for _, p := range panes {
			p.backend.Release()
		}
		m.emit(Event{Kind: Ended, Session: s})
		return
	}
	for _, p := range panes {
		p.close()
	}
	m.emit(Event{Kind: Ended, Session: s})
}

// addSession adds a session to the list. A session the order names goes before the first one that comes after it in the
// order, or that the order does not name. Any other session goes at the end. The caller holds the lock.
func (m *Mux) addSession(s *Session) {
	at := len(m.sessions)
	if rank := slices.Index(m.order, s.Name); rank >= 0 {
		for i, other := range m.sessions {
			if r := slices.Index(m.order, other.Name); r < 0 || r > rank {
				at = i
				break
			}
		}
	}
	m.sessions = slices.Insert(m.sessions, at, s)
}

// MoveSession moves a session to a place of the group row, and the sessions between shift to make room. The order
// it leaves is saved. A session the order named that is not here yet keeps its name at the end, so that it comes
// back after the rest.
func (m *Mux) MoveSession(s *Session, to int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	from := slices.Index(m.sessions, s)
	if from < 0 || to < 0 || to >= len(m.sessions) || from == to {
		return
	}
	m.sessions = slices.Insert(slices.Delete(m.sessions, from, from+1), to, s)
	order := make([]string, 0, len(m.sessions)+len(m.order))
	here := set.New[string]()
	for _, other := range m.sessions {
		order = append(order, other.Name)
		here.Add(other.Name)
	}
	for _, name := range m.order {
		if here.Contains(name) {
			continue
		}
		here.Add(name)
		order = append(order, name)
	}
	m.order = order
	m.order = order
	m.emit(Event{Kind: Changed, Session: s})
}

// dropSession removes a session from the list. The caller holds the lock.
func (m *Mux) dropSession(s *Session) {
	for i, other := range m.sessions {
		if other == s {
			m.sessions = append(m.sessions[:i], m.sessions[i+1:]...)
			return
		}
	}
}

// Close ends every session.
func (m *Mux) Close() {
	m.mu.Lock()
	sessions := append([]*Session(nil), m.sessions...)
	m.mu.Unlock()
	for _, s := range sessions {
		m.KillSession(s)
	}
}

// Touch marks a session as the one used now, which is what an attach with no target picks.
func (m *Mux) Touch(s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.used = time.Now()
}
