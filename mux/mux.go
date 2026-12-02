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
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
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
	// Bell is a program in a pane ringing the bell.
	Bell
	// Notify is a program in a pane asking for a notification. Title and Text carry it, and Pane is the pane.
	Notify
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
	out      outside
	nextID   struct{ session, window, pane int }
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
	Spawn
}

// NewSession creates a session with one window and one pane.
func (m *Mux) NewSession(opts SessionOptions) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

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
		sizes: map[int]size{}, last: -1, gutter: m.cfg.Gutter, kept: opts.Kept,
	}
	if opts.Kept {
		s.gutter = 0
	}
	if _, err := m.addWindow(s, opts.Spawn); err != nil {
		return nil, err
	}
	m.sessions = append(m.sessions, s)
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

// List describes every session, oldest first.
func (m *Mux) List() []SessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	infos := make([]SessionInfo, 0, len(m.sessions))
	for _, s := range m.sessions {
		infos = append(infos, s.info())
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].ID < infos[j].ID })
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
	s.Name = name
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
	m.fit(s)
}

// Detach forgets a client's window area.
func (m *Mux) Detach(s *Session, client int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(s.sizes, client)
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

// counts reports whether a client sizes its session. A client stops counting
// on a Claim by another client.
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
	if cols <= 0 || rows <= 0 || (cols == s.cols && rows == s.rows) {
		return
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
