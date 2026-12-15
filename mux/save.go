// save.go holds what a server writes down about its sessions, so that the next server takes back their programs
// on other hosts.

package mux

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
)

// State is the sessions that hold a program on another host, written out. And the sessions that show a tmux
// session of another host as it is.
type State struct {
	Sessions []SavedSession `json:"sessions"`
	Mirrors  []SavedMirror  `json:"mirrors,omitempty"`
	// Order is the names of the sessions in the order of the group row, those that are not written out too.
	Order []string `json:"order,omitempty"`
}

// SavedMirror is a mirrored session written out: its name here, its host and the session it shows there.
type SavedMirror struct {
	Name   string `json:"name"`
	Host   string `json:"host"`
	Target string `json:"target"`
}

// SavedSession is one session written out.
type SavedSession struct {
	Name    string        `json:"name"`
	Dir     string        `json:"dir,omitempty"`
	Cols    int           `json:"cols"`
	Rows    int           `json:"rows"`
	Active  int           `json:"active"`
	Windows []SavedWindow `json:"windows"`
	// Env is the environment new programs of the session start with. Only a handoff writes it.
	Env []string `json:"env,omitempty"`
}

// SavedWindow is one window written out: its name, its split tree and its panes.
type SavedWindow struct {
	Name   string      `json:"name"`
	Named  bool        `json:"named,omitempty"`
	Layout layout.Node `json:"layout"`
	Active layout.ID   `json:"active"`
	Panes  []SavedPane `json:"panes"`
	// Floats are the panes over the tiled ones, the front one last, at the cells each takes.
	Floats []SavedFloat `json:"floats,omitempty"`
	// Stacks are the places that hold several panes, each with its tabs in order.
	Stacks []SavedStack `json:"stacks,omitempty"`
}

// SavedFloat is where a floating pane stood.
type SavedFloat struct {
	ID   layout.ID   `json:"id"`
	Rect layout.Rect `json:"rect"`
}

// SavedPane is one pane written out. A pane on another host has its host and its key. A pane on this machine
// comes back as a new shell in its directory.
type SavedPane struct {
	ID   layout.ID `json:"id"`
	Host string    `json:"host,omitempty"`
	Key  string    `json:"key,omitempty"`
	Dir  string    `json:"dir,omitempty"`
	// Shared marks the pane written out with this id in an earlier window, which this window shows too.
	Shared bool `json:"shared,omitempty"`
	// The fields below are set only in a handoff, for a program of this machine that the next server takes over.
	Fd     int    `json:"fd,omitempty"`
	Pid    int    `json:"pid,omitempty"`
	Cols   int    `json:"cols,omitempty"`
	Rows   int    `json:"rows,omitempty"`
	Screen []byte `json:"screen,omitempty"`
	Late   []byte `json:"late,omitempty"`
	// Status is what the program said it does, where it said anything: a program that waits says so one time.
	Status string `json:"status,omitempty"`
	Hold   bool   `json:"hold,omitempty"`
	Note   string `json:"note,omitempty"`
	// Gone marks a program that ended before the handoff. Its pane does not come back.
	Gone bool `json:"gone,omitempty"`
}

// Save writes out every session that holds a program on another host.
func (m *Mux) Save() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.save(false)
}

// save writes out the sessions: those that hold a program on another host, or all of them. The caller holds the
// lock.
func (m *Mux) save(all bool) State {
	state := State{Sessions: []SavedSession{}}
	for _, s := range m.sessions {
		state.Order = append(state.Order, s.Name)
	}
	written := map[*Pane]bool{}
	for _, s := range m.sessions {
		if s.mirror != nil {
			state.Mirrors = append(state.Mirrors, SavedMirror{Name: s.Name, Host: s.mirror.Host, Target: s.mirror.Target})
			continue
		}
		saved, ok, panes := s.save(written)
		if !ok && !all {
			continue
		}
		state.Sessions = append(state.Sessions, saved)
		for _, p := range panes {
			written[p] = true
		}
	}
	return state
}

// save writes out a session, and reports whether it holds a program on another host, and which panes it wrote out
// whole. A pane in written, or one this session wrote out already, is written as shared. The caller holds the
// multiplexer's lock.
func (s *Session) save(written map[*Pane]bool) (SavedSession, bool, []*Pane) {
	if s.mirror != nil {
		// tmux keeps a mirrored session, and the user attaches to it again by name.
		return SavedSession{}, false, nil
	}
	saved := SavedSession{Name: s.Name, Dir: s.dir, Cols: s.cols, Rows: s.rows, Active: s.active}
	remote := false
	var whole []*Pane
	for _, w := range s.windows {
		window := SavedWindow{Name: w.Name, Named: w.named, Layout: w.tree.Export(), Active: w.active}
		add := func(id layout.ID) bool {
			p := w.panes[id]
			if p == nil {
				return false
			}
			remote = remote || p.backend.Host() != ""
			if written[p] || slices.Contains(whole, p) {
				window.Panes = append(window.Panes, SavedPane{ID: id, Shared: true})
				return true
			}
			whole = append(whole, p)
			pane := SavedPane{ID: id, Dir: p.Dir()}
			p.saveStatus(&pane)
			if host := p.backend.Host(); host != "" {
				pane.Host, pane.Key = host, p.backend.Key()
				// The host knows where its program is. A directory read on this machine means nothing there.
				pane.Dir = p.backend.Process().Dir
			}
			window.Panes = append(window.Panes, pane)
			return true
		}
		for _, id := range w.tree.All() {
			add(id)
		}
		for _, f := range w.floats {
			if add(f.id) {
				window.Floats = append(window.Floats, SavedFloat{ID: f.id, Rect: f.rect})
			}
		}
		saved.Windows = append(saved.Windows, window)
	}
	return saved, remote, whole
}

// Restore makes the sessions of a state again. A pane on another host takes back its program. A pane on this
// machine starts a new shell. It reports how many sessions came back, and why any pane did not.
func (m *Mux) Restore(state State, env []string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var problems []error
	var restored []*Session
	if len(state.Order) > 0 {
		m.order = state.Order
	}
	panes := map[layout.ID]*Pane{}
	for _, saved := range state.Sessions {
		s, err := m.restoreSession(saved, env, panes)
		if err != nil {
			problems = append(problems, fmt.Errorf("session %s: %w", saved.Name, err))
		}
		if s != nil {
			restored = append(restored, s)
		}
	}
	for _, s := range restored {
		m.emit(Event{Kind: Changed, Session: s})
	}
	return len(restored), errors.Join(problems...)
}

// restoreSession makes one saved session. A session none of whose panes came back is not made. panes holds the
// panes made so far by their saved ids, for a window that shares one. The caller holds the lock.
func (m *Mux) restoreSession(saved SavedSession, env []string, panes map[layout.ID]*Pane) (*Session, error) {
	name := saved.Name
	if name == "" || m.find(name) != nil {
		name = m.freeName(name)
	}
	cols, rows := saved.Cols, saved.Rows
	if cols <= 0 || rows <= 0 {
		cols, rows = DefaultCols, DefaultRows
	}
	if saved.Env != nil {
		env = saved.Env
	}
	m.nextID.session++
	s := &Session{
		ID: m.nextID.session, Name: name, Created: time.Now(),
		env: env, dir: saved.Dir, cols: cols, rows: rows,
		sizes: map[int]size{}, active: -1, last: -1, gutter: m.cfg.Gutter, tabRows: m.cfg.TabRows,
	}
	var problems []error
	for _, saved := range saved.Windows {
		w, err := m.restoreWindow(s, saved, panes)
		if err != nil {
			problems = append(problems, err)
		}
		if w != nil {
			s.windows = append(s.windows, w)
		}
	}
	if len(s.windows) == 0 {
		problems = append(problems, errors.New("no pane came back"))
		return nil, errors.Join(problems...)
	}
	m.addSession(s)
	m.show(s, max(0, min(saved.Active, len(s.windows)-1)))
	return s, errors.Join(problems...)
}

// restoreWindow makes one saved window with the panes that come back. A shared pane is the one an earlier window
// made. The caller holds the lock.
func (m *Mux) restoreWindow(s *Session, saved SavedWindow, made map[layout.ID]*Pane) (*Window, error) {
	m.nextID.window++
	w := &Window{ID: m.nextID.window, Name: saved.Name, named: saved.Named, session: s, panes: map[layout.ID]*Pane{}}
	ids := map[layout.ID]layout.ID{}
	var problems []error
	var shared []*Pane
	for _, pane := range saved.Panes {
		p := made[pane.ID]
		if pane.Shared {
			if p == nil {
				problems = append(problems, fmt.Errorf("the pane %d this window shares did not come back", pane.ID))
				continue
			}
			shared = append(shared, p)
		} else {
			var err error
			if p, err = m.restorePane(w, pane, s.cols, s.rows); err != nil {
				problems = append(problems, err)
				continue
			}
			made[pane.ID] = p
		}
		ids[pane.ID] = layout.ID(p.ID)
		w.panes[layout.ID(p.ID)] = p
	}
	defer func() {
		if w.tree != nil {
			for _, p := range shared {
				p.setWindows(append(slices.Clone(p.shownIn()), w)...)
			}
		}
	}()
	if len(w.panes) == 0 {
		return nil, errors.Join(problems...)
	}
	// A pane that did not come back has no place in the tree. It takes an id no pane and no group has, and leaves.
	gone := layout.ID(-1 << 30)
	tree, err := layout.Import(saved.Layout, func(id layout.ID) layout.ID {
		if next, ok := ids[id]; ok {
			return next
		}
		gone--
		return gone
	})
	if err != nil {
		problems = append(problems, err)
		tree = nil
	}
	if tree != nil {
		for _, id := range tree.All() {
			if w.panes[id] == nil {
				tree.Remove(id)
			}
		}
	}
	floated := set.New[layout.ID]()
	for _, sf := range saved.Floats {
		if id, ok := ids[sf.ID]; ok && (tree == nil || !tree.Has(id)) {
			w.floats = append(w.floats, floating{id: id, rect: sf.Rect})
			floated.Add(id)
		}
	}
	// A state file of an older gmux has a pane behind another tab in no tree. Its place has to come back with it.
	behind := set.New[layout.ID]()
	if tree != nil {
		for _, st := range saved.Stacks {
			shown, ok := ids[st.Shown]
			if !ok || !tree.Has(shown) {
				continue
			}
			for _, old := range st.Tabs {
				if id, ok := ids[old]; ok && id != shown && !tree.Has(id) && !floated.Contains(id) {
					behind.Add(id)
				}
			}
		}
	}
	if tree == nil || len(tree.All()) != len(w.panes)-len(w.floats)-behind.Len() {
		// A layout that does not hold the tiled panes lines them up instead.
		tree = nil
		order := make([]layout.ID, 0, len(w.panes))
		for id := range w.panes {
			if !floated.Contains(id) {
				order = append(order, id)
			}
		}
		if len(order) == 0 {
			// Only floating panes came back: the front one takes the window.
			front := w.floats[len(w.floats)-1].id
			w.floats = w.floats[:len(w.floats)-1]
			order = append(order, front)
		}
		slices.Sort(order)
		for _, id := range order {
			if tree == nil {
				tree = layout.New(id)
				continue
			}
			tree.Split(tree.Panes()[tree.Len()-1], layout.Columns, id, false)
		}
		tree.Equalize()
	}
	w.tree = tree
	w.setStacks(saved.Stacks, func(id layout.ID) (layout.ID, bool) {
		next, ok := ids[id]
		return next, ok
	})
	w.active = ids[saved.Active]
	if w.panes[w.active] == nil || w.hidden(w.active) {
		w.active = tree.Panes()[0]
	}
	w.previous = w.active
	if !w.named {
		if p := w.panes[w.active]; p != nil {
			w.Name = p.commandName()
		}
	}
	return w, errors.Join(problems...)
}

// restorePane makes one saved pane. The caller holds the lock.
func (m *Mux) restorePane(w *Window, saved SavedPane, cols, rows int) (*Pane, error) {
	if saved.Gone {
		return nil, fmt.Errorf("the program of pane %d ended before the handoff", saved.ID)
	}
	if saved.Pid != 0 {
		return m.adoptPane(w, saved)
	}
	if saved.Host == "" {
		return m.startPane(w, Spawn{Dir: saved.Dir}, cols, rows)
	}
	if m.cfg.Hosts == nil {
		return nil, errors.New("this server starts programs on no other host")
	}
	if saved.Key == "" {
		return nil, fmt.Errorf("a pane on %s has no key", saved.Host)
	}
	p := m.newPane(w, cols, rows, saved.Dir, saved.Host)
	p.mu.Lock()
	backend, err := m.cfg.Hosts.Adopt(saved.Host, saved.Key, RemoteSpawn{Dir: saved.Dir, Cols: cols, Rows: rows}, p)
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	p.attach(backend)
	p.link = LinkInfo{Host: saved.Host, State: LinkStarting, Since: time.Now()}
	p.mu.Unlock()
	p.run()
	return p, nil
}

// Orphan is a program this server started on a host that no pane holds: a server that ended before it saved.
type Orphan struct {
	Key        string
	Cols, Rows int
}

// AdoptOrphans makes a session named after a host, with a window for each orphan there.
func (m *Mux) AdoptOrphans(host string, orphans []Orphan, env []string) (*Session, error) {
	if len(orphans) == 0 {
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	saved := SavedSession{Name: host, Cols: orphans[0].Cols, Rows: orphans[0].Rows}
	for _, o := range orphans {
		saved.Windows = append(saved.Windows, SavedWindow{
			Layout: layout.Node{ID: 1}, Active: 1, Panes: []SavedPane{{ID: 1, Host: host, Key: o.Key}},
		})
	}
	s, err := m.restoreSession(saved, env, map[layout.ID]*Pane{})
	if s != nil {
		m.emit(Event{Kind: Changed, Session: s})
	}
	return s, err
}

// Release lets go of every program and leaves the programs on other hosts running there. The sessions end as their
// panes leave. A program on this machine ends: nothing keeps it.
func (m *Mux) Release() {
	m.mu.Lock()
	var backends set.Set[Backend]
	for _, s := range m.sessions {
		for _, w := range s.windows {
			for _, p := range w.panes {
				// A pane that several windows show has one program.
				if !backends.Contains(p.backend) {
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
