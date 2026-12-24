package mux

import (
	"fmt"
	"slices"
	"strings"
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

// gmuxSide is the authority of a mirror of a gmux host, which has floating panes.
type gmuxSide struct{ tmuxSide }

func (a *gmuxSide) Float(w string)       { a.say("float %s", w) }
func (a *gmuxSide) ToggleFloat(p string) { a.say("toggle-float %s", p) }
func (a *gmuxSide) MoveFloat(p string, r layout.Rect) {
	a.say("move-float %s %d,%d,%d,%d", p, r.X, r.Y, r.W, r.H)
}

func newMirror(t *testing.T) (*Mux, *Session, *tmuxSide, map[int]*tmuxPane) {
	auth := &tmuxSide{}
	m, s, panes := newMirrorWith(t, auth, nil)
	return m, s, auth, panes
}

// newMirrorWith is a mirror whose host takes the changes through an authority, and floats panes when floats is set.
func newMirrorWith(t *testing.T, auth Authority, floats FloatAuthority) (*Mux, *Session, map[int]*tmuxPane) {
	m := New(Config{Shell: "/bin/sh"})
	t.Cleanup(m.Close)
	panes := map[int]*tmuxPane{}
	var mu sync.Mutex
	s, err := m.NewMirror(Mirror{
		Name: "work", Host: "web", Target: "work", Authority: auth, Floats: floats,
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
	return m, s, panes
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

// sizesSaid counts the sizes a mirror said to its host.
func sizesSaid(a *tmuxSide) int {
	n := 0
	for _, said := range a.heard() {
		if strings.HasPrefix(said, "size ") {
			n++
		}
	}
	return n
}

func TestAMirrorSaysItsSizeAgainToAClientThatComesBack(t *testing.T) {
	m, s, auth, _ := newMirror(t)
	m.Attach(s, 1, 80, 24)
	require.Equal(t, 1, sizesSaid(auth))
	m.Attach(s, 1, 80, 24)
	assert.Equal(t, 1, sizesSaid(auth), "a client that stays says a size one time")
	// The host can size the session, and the link can take a new client, while nobody looks here.
	m.Detach(s, 1)
	m.Attach(s, 1, 80, 24)
	assert.Equal(t, 2, sizesSaid(auth), "a client that comes back says its size, changed or not")
}

func TestAMirrorWithNoWindowLeftLetsItsLinkGo(t *testing.T) {
	m, s, auth, _ := newMirror(t)
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{twoPanes("@0", 101, 30)}}))
	// The host still has the session, with no window that shows here.
	require.NoError(t, m.SetStructure(s, Structure{}))
	_, alive := m.Info(s)
	assert.False(t, alive)
	require.Eventually(t, func() bool { return slices.Contains(auth.heard(), "detach") }, time.Second, 10*time.Millisecond,
		"the session went and its link stayed: %q", auth.heard())
}

func TestAMirrorKeepsTheNameItsUserGaveThroughARenameOnTheHost(t *testing.T) {
	m, s, _, _ := newMirror(t)
	m.RenameMirror(s, "jobs")
	info, _ := m.Info(s)
	assert.Equal(t, "jobs", info.Name, "a name that is the host's follows the host")
	assert.Equal(t, "jobs", info.Target)

	require.NoError(t, m.RenameSession(s, "jobs-of-mine"))
	m.RenameMirror(s, "later")
	info, _ = m.Info(s)
	assert.Equal(t, "jobs-of-mine", info.Name, "a name of the user's that starts like the host's is still the user's")
	assert.Equal(t, "later", info.Target)
}

func TestAMirrorsInfoNamesItsHostAndItsSessionThere(t *testing.T) {
	m, s, _, _ := newMirror(t)
	info, _ := m.Info(s)
	assert.Equal(t, "web", info.Host)
	assert.Equal(t, "work", info.Target)
	local, err := m.NewSession(SessionOptions{Name: "here"})
	require.NoError(t, err)
	info, _ = m.Info(local)
	assert.Empty(t, info.Host, "a session of this machine has no host")
	assert.Empty(t, info.Target)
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
	assert.False(t, m.CanFloat(s))
	require.ErrorContains(t, m.FloatPane(s, Spawn{}), "tmux has no floating pane")
	require.ErrorContains(t, m.MovePane(m.ActivePane(s), s, -1), "tmux owns the panes")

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

func TestAMirrorOfAGmuxHostKeepsItsGutterAndShowsASharedPaneInEachWindow(t *testing.T) {
	auth := &gmuxSide{}
	m, s, panes := newMirrorWith(t, auth, auth)
	two := twoPanes("@0", 101, 30)
	// The host shows its a later pane in a second window too.
	one := MirrorWindow{Key: "@1", Name: "logs", Active: 7, Layout: layout.Cell{W: 101, H: 30, ID: 7}}
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{two, one}, Gutter: 1}))

	view := m.View(s)
	require.Len(t, view.Panes, 2)
	assert.Equal(t, 1, view.Gutter)
	assert.Equal(t, 49, view.Panes[0].Pane.Info().Cols, "a terminal here is as wide as the host's, which keeps a gutter")
	assert.Len(t, panes, 2, "one pane here shows the host's shared pane in both windows")
	shared := view.Panes[1]
	assert.True(t, shared.Shared)
	m.SelectWindow(s, 1)
	assert.Same(t, shared.Pane, m.View(s).Panes[0].Pane)

	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{two}, Gutter: 1}))
	assert.False(t, m.View(s).Panes[1].Shared, "the host shows the pane in one window again")
	assert.False(t, panes[7].released)
}

func TestAMirrorOfTmuxRefusesAPaneInSeveralWindows(t *testing.T) {
	m, s, _, _ := newMirror(t)
	one := MirrorWindow{Key: "@1", Name: "logs", Active: 7, Layout: layout.Cell{W: 101, H: 30, ID: 7}}
	err := m.SetStructure(s, Structure{Windows: []MirrorWindow{twoPanes("@0", 101, 30), one}})
	require.ErrorContains(t, err, "reported the pane %7 twice")
	info, _ := m.Info(s)
	assert.Len(t, info.Windows, 1, "the window that repeats a pane is left out")
	assert.Equal(t, 0, m.View(s).Gutter, "tmux keeps no gutter")
}

func TestAMirrorOfAGmuxHostShowsAndMovesItsFloatingPanes(t *testing.T) {
	auth := &gmuxSide{}
	m, s, panes := newMirrorWith(t, auth, auth)
	assert.True(t, m.CanFloat(s))
	w := twoPanes("@0", 101, 30)
	place := layout.Rect{X: 20, Y: 5, W: 40, H: 12}
	w.Floats, w.Active = []MirrorFloat{{Pane: 9, Rect: place}}, 9
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{w}}))

	view := m.View(s)
	require.Len(t, view.Panes, 2)
	require.Len(t, view.Floats, 1)
	assert.Equal(t, place, view.Floats[0].Rect)
	assert.True(t, view.Floats[0].Active, "the floating pane the host has in focus has it here")
	assert.Len(t, panes, 3)
	float := view.Floats[0].Pane
	assert.Equal(t, 38, float.Info().Cols, "the frame takes a cell on each side")

	// A change here goes to the host. The place shows here at once, and the host reports it back.
	m.MoveFloat(s, float, layout.Rect{X: 2, Y: 1, W: 40, H: 12})
	assert.Equal(t, layout.Rect{X: 2, Y: 1, W: 40, H: 12}, m.View(s).Floats[0].Rect)
	m.ResizePane(s, layout.Right, 2)
	require.NoError(t, m.ToggleFloat(s))
	require.NoError(t, m.FloatPane(s, Spawn{}))
	assert.Equal(t, []string{"move-float %9 2,1,40,12", "move-float %9 2,1,42,12", "toggle-float %9", "float @0"}, auth.heard())

	// A structure with no floating pane takes it away, and its backend lets go.
	w.Floats, w.Active = nil, 7
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{w}}))
	assert.Empty(t, m.View(s).Floats)
	assert.Eventually(t, func() bool { return panes[9].released }, wait, 5*time.Millisecond)
}
