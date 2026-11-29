package mux

import (
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

// keyed is a program on a host, known by its key.
type keyed struct {
	host, key, dir string
	done           chan struct{}
	once           sync.Once
	released       bool
}

func (k *keyed) Write([]byte) error    { return nil }
func (k *keyed) Resize(int, int)       {}
func (k *keyed) Close()                { k.once.Do(func() { close(k.done) }) }
func (k *keyed) Release()              { k.released = true; k.Close() }
func (k *keyed) Done() <-chan struct{} { return k.done }
func (k *keyed) Exit() (int, string)   { return 0, "" }
func (k *keyed) Process() Process      { return Process{Name: "sh", Dir: k.dir} }
func (k *keyed) Host() string          { return k.host }
func (k *keyed) Key() string           { return k.key }
func (k *keyed) Answers() bool         { return false }

// keyedHosts starts keyed programs, and records which keys a restore takes back.
type keyedHosts struct {
	mu      sync.Mutex
	next    int
	adopted []string
	started []*keyed
	refuse  string
}

func (h *keyedHosts) Spawn(host string, spawn RemoteSpawn, _ Sink) (Backend, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	k := &keyed{host: host, key: fmt.Sprintf("k%d", h.next), dir: "/srv/" + host, done: make(chan struct{})}
	h.started = append(h.started, k)
	return k, nil
}

func (h *keyedHosts) Adopt(host, key string, spawn RemoteSpawn, _ Sink) (Backend, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if key == h.refuse {
		return nil, fmt.Errorf("%s refuses %s", host, key)
	}
	h.adopted = append(h.adopted, host+"/"+key+" in "+spawn.Dir)
	return &keyed{host: host, key: key, dir: spawn.Dir, done: make(chan struct{})}, nil
}

func newKeyedMux(t *testing.T, hosts *keyedHosts) *Mux {
	m := New(Config{Shell: "/bin/sh", Scrollback: 100, Hosts: hosts})
	t.Cleanup(m.Close)
	return m
}

func TestAStateNamesTheProgramsOnOtherHostsAndTheirLayout(t *testing.T) {
	hosts := &keyedHosts{}
	m := newKeyedMux(t, hosts)
	dir := t.TempDir()
	newSession(t, m, SessionOptions{Name: "here", Spawn: Spawn{Dir: dir}})
	s, err := m.NewSession(SessionOptions{Name: "web", Cols: 80, Rows: 24, Spawn: Spawn{Host: "web"}})
	require.NoError(t, err)
	require.NoError(t, m.Split(s, layout.Columns, Spawn{Host: LocalHost, Dir: dir}))
	require.NoError(t, m.NewWindow(s, Spawn{Host: "db"}))
	m.RenameWindow(s, 1, "database")

	state := m.Save()
	require.Len(t, state.Sessions, 1, "a session with no program on another host is not saved")
	saved := state.Sessions[0]
	assert.Equal(t, "web", saved.Name)
	assert.Equal(t, 1, saved.Active)
	require.Len(t, saved.Windows, 2)
	first := saved.Windows[0]
	require.Len(t, first.Panes, 2)
	assert.Equal(t, "web", first.Panes[0].Host)
	assert.Equal(t, "k1", first.Panes[0].Key)
	assert.Equal(t, "/srv/web", first.Panes[0].Dir, "a remote pane's directory is the one its host reports")
	assert.Empty(t, first.Panes[1].Host)
	assert.Equal(t, layout.Columns, first.Layout.Dir)
	assert.Equal(t, first.Panes[1].ID, first.Active, "the split took the focus")
	assert.Equal(t, "database", saved.Windows[1].Name)
	assert.True(t, saved.Windows[1].Named)
}

func TestARestoreTakesBackTheProgramsAndStartsShellsHere(t *testing.T) {
	dir := t.TempDir()
	state := State{Sessions: []SavedSession{{
		Name: "web", Dir: dir, Cols: 100, Rows: 30, Active: 1,
		Windows: []SavedWindow{
			{
				Name: "sh", Active: 8,
				Layout: layout.Node{Dir: layout.Columns, Ratio: 0.25, A: &layout.Node{ID: 7}, B: &layout.Node{ID: 8}},
				Panes:  []SavedPane{{ID: 7, Host: "web", Key: "a", Dir: "/srv"}, {ID: 8, Dir: dir}},
			},
			{Name: "database", Named: true, Active: 3, Layout: layout.Node{ID: 3}, Panes: []SavedPane{{ID: 3, Host: "db", Key: "b"}}},
		},
	}}}
	hosts := &keyedHosts{}
	m := newKeyedMux(t, hosts)
	n, err := m.Restore(state, append(os.Environ(), "PS1=$ ", "ENV="))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, []string{"web/a in /srv", "db/b in "}, hosts.adopted)

	s, err := m.Find("web")
	require.NoError(t, err)
	info, _ := m.Info(s)
	require.Len(t, info.Windows, 2)
	assert.Equal(t, "database", info.Windows[1].Name)
	assert.True(t, info.Windows[1].Active, "the window that was on screen is again")
	assert.Equal(t, 100, info.Cols)

	m.SelectWindow(s, 0)
	view := m.View(s)
	require.Len(t, view.Panes, 2)
	assert.Less(t, view.Panes[0].Rect.W, view.Panes[1].Rect.W/2, "the split keeps its share")
	assert.Equal(t, "web", view.Panes[0].Pane.Info().Host)
	assert.Empty(t, view.Panes[1].Pane.Info().Host)
	assert.True(t, view.Panes[1].Active)
	typeLine(m, s, "pwd")
	shows(t, m, s, dir)
}

func TestARestoreLeavesOutWhatDoesNotComeBack(t *testing.T) {
	hosts := &keyedHosts{refuse: "gone"}
	m := newKeyedMux(t, hosts)
	state := State{Sessions: []SavedSession{
		{Name: "lost", Windows: []SavedWindow{{Layout: layout.Node{ID: 1}, Panes: []SavedPane{{ID: 1, Host: "web", Key: "gone"}}}}},
		{Name: "kept", Windows: []SavedWindow{{
			Active: 1,
			Layout: layout.Node{Dir: layout.Rows, Ratio: 0.5, A: &layout.Node{ID: 1}, B: &layout.Node{ID: 2}},
			Panes:  []SavedPane{{ID: 1, Host: "web", Key: "gone"}, {ID: 2, Host: "web", Key: "here"}},
		}}},
	}}
	n, err := m.Restore(state, nil)
	assert.Equal(t, 1, n)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "web refuses gone")
	s, err := m.Find("kept")
	require.NoError(t, err)
	view := m.View(s)
	require.Len(t, view.Panes, 1, "the pane that did not come back leaves the layout")
	assert.Equal(t, "here", view.Panes[0].Pane.backend.Key())
	_, err = m.Find("lost")
	assert.Error(t, err)
}

func TestFloatingPanesAreSavedAndComeBack(t *testing.T) {
	m := newKeyedMux(t, &keyedHosts{})
	s, err := m.NewSession(SessionOptions{Name: "web", Cols: 80, Rows: 24, Spawn: Spawn{Host: "web"}})
	require.NoError(t, err)
	require.NoError(t, m.FloatPane(s, Spawn{Host: "db"}))
	place := layout.Rect{X: 2, Y: 3, W: 30, H: 10}
	m.MoveFloat(s, m.ActivePane(s), place)

	state := m.Save()
	require.Len(t, state.Sessions, 1)
	window := state.Sessions[0].Windows[0]
	require.Len(t, window.Panes, 2)
	require.Len(t, window.Floats, 1)
	assert.Equal(t, place, window.Floats[0].Rect)
	assert.Equal(t, window.Floats[0].ID, window.Active)

	other := newKeyedMux(t, &keyedHosts{})
	n, err := other.Restore(state, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	restored, err := other.Find("web")
	require.NoError(t, err)
	view := other.View(restored)
	require.Len(t, view.Panes, 1)
	require.Len(t, view.Floats, 1)
	assert.Equal(t, place, view.Floats[0].Rect)
	assert.Equal(t, "db", view.Floats[0].Pane.Info().Host)
	assert.True(t, view.Floats[0].Active, "the floating pane that had the focus has it again")
}

func TestAFloatingPaneTakesTheWindowWhenNoTiledPaneComesBack(t *testing.T) {
	m := newKeyedMux(t, &keyedHosts{refuse: "gone"})
	state := State{Sessions: []SavedSession{{Name: "web", Cols: 80, Rows: 24, Windows: []SavedWindow{{
		Active: 1, Layout: layout.Node{ID: 1},
		Panes:  []SavedPane{{ID: 1, Host: "web", Key: "gone"}, {ID: 2, Host: "web", Key: "here"}},
		Floats: []SavedFloat{{ID: 2, Rect: layout.Rect{X: 1, Y: 1, W: 20, H: 8}}},
	}}}}}
	n, err := m.Restore(state, nil)
	require.ErrorContains(t, err, "web refuses gone")
	assert.Equal(t, 1, n)
	s, err := m.Find("web")
	require.NoError(t, err)
	view := m.View(s)
	require.Len(t, view.Panes, 1)
	assert.Equal(t, "here", view.Panes[0].Pane.backend.Key())
	assert.Empty(t, view.Floats)
}

func TestOrphansComeBackInASessionNamedAfterTheirHost(t *testing.T) {
	hosts := &keyedHosts{}
	m := newKeyedMux(t, hosts)
	s, err := m.AdoptOrphans("web", []Orphan{{Key: "x", Cols: 90, Rows: 20}, {Key: "y"}}, nil)
	require.NoError(t, err)
	require.NotNil(t, s)
	info, _ := m.Info(s)
	assert.Equal(t, "web", info.Name)
	assert.Len(t, info.Windows, 2)
	assert.Equal(t, 90, info.Cols)
	assert.Equal(t, []string{"web/x in ", "web/y in "}, hosts.adopted)
}

func TestReleaseLetsGoOfEveryProgram(t *testing.T) {
	hosts := &keyedHosts{}
	m := newKeyedMux(t, hosts)
	_, err := m.NewSession(SessionOptions{Spawn: Spawn{Host: "web"}})
	require.NoError(t, err)
	m.Release()
	require.Eventually(t, m.Empty, wait, 5*time.Millisecond, "the sessions end as their panes leave")
	assert.True(t, hosts.started[0].released)
}
