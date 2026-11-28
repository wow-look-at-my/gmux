package mux

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

// tmuxSide is the authority of a mirror: it records what the mirror asked tmux to do.
type tmuxSide struct {
	mu   sync.Mutex
	said []string
}

func (a *tmuxSide) say(format string, args ...any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.said = append(a.said, fmt.Sprintf(format, args...))
}

func (a *tmuxSide) heard() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.said...)
}

func (a *tmuxSide) Split(pane string, dir layout.Dir) {
	side := "rows"
	if dir == layout.Columns {
		side = "columns"
	}
	a.say("split %s %s", pane, side)
}
func (a *tmuxSide) NewWindow()            { a.say("new-window") }
func (a *tmuxSide) SelectWindow(w string) { a.say("select-window %s", w) }
func (a *tmuxSide) SelectPane(p string)   { a.say("select-pane %s", p) }
func (a *tmuxSide) Zoom(p string)         { a.say("zoom %s", p) }
func (a *tmuxSide) Swap(x, y string)      { a.say("swap %s %s", x, y) }
func (a *tmuxSide) Layout(w string, c layout.Cell) {
	a.say("layout %s %dx%d %d", w, c.W, c.H, len(c.Kids))
}
func (a *tmuxSide) SwapWindows(x, y string)     { a.say("swap-window %s %s", x, y) }
func (a *tmuxSide) RenameWindow(w, name string) { a.say("rename %s %s", w, name) }
func (a *tmuxSide) Size(cols, rows int)         { a.say("size %dx%d", cols, rows) }
func (a *tmuxSide) Detach()                     { a.say("detach") }

// tmuxPane is a pane of tmux on the far side of a mirror.
type tmuxPane struct {
	keyed
	number int
}

func newMirror(t *testing.T) (*Mux, *Session, *tmuxSide, map[int]*tmuxPane) {
	m := New(Config{Shell: "/bin/sh"})
	t.Cleanup(m.Close)
	auth := &tmuxSide{}
	panes := map[int]*tmuxPane{}
	var mu sync.Mutex
	s, err := m.NewMirror(Mirror{
		Name: "work", Host: "web", Target: "work", Authority: auth,
		NewPane: func(n int, _ Sink) (Backend, error) {
			mu.Lock()
			defer mu.Unlock()
			p := &tmuxPane{keyed: keyed{host: "web", done: make(chan struct{})}, number: n}
			panes[n] = p
			return p, nil
		},
		Waiting: func(Sink) Backend { return &keyed{host: "web", done: make(chan struct{})} },
	})
	require.NoError(t, err)
	return m, s, auth, panes
}

func twoPanes(key string, cols, rows int) MirrorWindow {
	left := (cols - 1) / 2
	return MirrorWindow{
		Key: key, Name: "sh", Active: 7,
		Layout: layout.Cell{W: cols, H: rows, Dir: layout.Columns, Kids: []layout.Cell{
			{W: left, H: rows, ID: 4},
			{X: left + 1, W: cols - left - 1, H: rows, ID: 7},
		}},
	}
}

func TestAMirrorShowsTheWindowsAndSplitsTmuxReports(t *testing.T) {
	m, s, _, panes := newMirror(t)
	info, _ := m.Info(s)
	require.Len(t, info.Windows, 1, "the mirror shows the link until tmux reports")
	assert.Equal(t, "web", info.Windows[0].Name)

	one := MirrorWindow{Key: "@1", Name: "logs", Active: 9, Layout: layout.Cell{W: 101, H: 30, ID: 9}}
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{twoPanes("@0", 101, 30), one}, Active: 0}))
	info, _ = m.Info(s)
	require.Len(t, info.Windows, 2)
	assert.Equal(t, "sh", info.Windows[0].Name)
	assert.Equal(t, "logs", info.Windows[1].Name)
	assert.True(t, info.Windows[0].Active)
	assert.Len(t, panes, 3)

	view := m.View(s)
	require.Len(t, view.Panes, 2)
	assert.Equal(t, layout.Rect{W: 50, H: 30}, view.Panes[0].Rect, "a pane takes the cells tmux gives it")
	assert.Equal(t, layout.Rect{X: 51, W: 50, H: 30}, view.Panes[1].Rect)
	assert.True(t, view.Panes[1].Active)
	assert.Equal(t, 0, view.Gutter, "a mirror's panes are as wide as tmux makes them")

	// The same structure keeps the panes it had.
	first := view.Panes[0].Pane
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{twoPanes("@0", 101, 30), one}}))
	assert.Same(t, first, m.View(s).Panes[0].Pane)

	// A pane tmux no longer has leaves, and its backend lets go without killing anything.
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{one}}))
	info, _ = m.Info(s)
	require.Len(t, info.Windows, 1)
	assert.Eventually(t, func() bool { return panes[4].released && panes[7].released }, wait, 5*time.Millisecond)

	// A structure with no window ends the session.
	require.NoError(t, m.SetStructure(s, Structure{}))
	assert.Eventually(t, m.Empty, wait, 5*time.Millisecond)
}

func TestTheUsersChangesToAMirrorGoToTmux(t *testing.T) {
	m, s, auth, _ := newMirror(t)
	one := MirrorWindow{Key: "@1", Name: "logs", Active: 9, Layout: layout.Cell{W: 101, H: 30, ID: 9}}
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{twoPanes("@0", 101, 30), one}}))

	require.NoError(t, m.Split(s, layout.Rows, Spawn{}))
	assert.Len(t, m.View(s).Panes, 2, "a split waits for tmux to report the new pane")
	require.NoError(t, m.NewWindow(s, Spawn{}))
	info, _ := m.Info(s)
	assert.Len(t, info.Windows, 2, "a new window waits for tmux to report it")
	m.StepPane(s, 1)
	m.Equalize(s)
	m.ToggleZoom(s)
	m.ToggleZoom(s)
	m.SwapPane(s, 1)
	m.SelectWindow(s, 1)
	m.MoveWindow(s, 1, 0)
	m.RenameWindow(s, 0, "renamed")
	m.Attach(s, 1, 120, 40)
	assert.Equal(t, []string{
		"split %7 rows", "new-window", "select-pane %4", "layout @0 101x30 2", "zoom %4", "zoom %4", "swap %4 %7",
		"select-window @1", "swap-window @1 @0", "rename @1 renamed", "size 120x40",
	}, auth.heard())

	assert.Equal(t, []SavedMirror{{Name: "work", Host: "web", Target: "work"}}, m.Save().Mirrors,
		"a mirror is saved as the session it shows, for the next server to show again")

	m.KillSession(s)
	assert.Contains(t, auth.heard(), "detach", "closing a mirror detaches from the tmux session")
	assert.True(t, m.Empty())
}
