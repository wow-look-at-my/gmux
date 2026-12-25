package mux

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

// newTabbedMux is a multiplexer whose tiled panes keep a row for their tabs.
func newTabbedMux(t *testing.T) *Mux {
	t.Helper()
	m := New(Config{Shell: "/bin/sh", Scrollback: 500, Socket: "/tmp/test.sock", TabRows: 1})
	t.Cleanup(m.Close)
	return m
}

// tabsOf is the panes behind the tabs of each place on screen, the shown pane of each in shown.
func tabsOf(m *Mux, s *Session) (places [][]*Pane, shown []*Pane) {
	for _, pane := range m.View(s).Panes {
		var tabs []*Pane
		for _, tab := range pane.Tabs {
			tabs = append(tabs, tab.Pane)
			if tab.Shown {
				shown = append(shown, tab.Pane)
			}
		}
		places = append(places, tabs)
	}
	return places, shown
}

func TestAPaneKeepsARowForItsTabsOnlyWhileItHasSeveral(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	first := m.ActivePane(s)
	view := m.View(s)
	assert.Equal(t, 1, view.TabRows, "the window still says how many rows a row of tabs takes")
	assert.Equal(t, 24, view.Panes[0].Rect.H, "the place takes the whole window")
	assert.Equal(t, 0, view.Panes[0].TabRows, "a pane alone in its place has no row of tabs")
	assert.Equal(t, 24, first.Info().Rows, "and its terminal has every row of the place")
	require.Len(t, view.Panes[0].Tabs, 1)
	assert.Same(t, first, view.Panes[0].Tabs[0].Pane)
	assert.True(t, view.Panes[0].Tabs[0].Shown)

	// A second tab takes a row from both panes of the place.
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	second := m.ActivePane(s)
	view = m.View(s)
	assert.Equal(t, 1, view.Panes[0].TabRows)
	assert.Equal(t, 23, second.Info().Rows)
	assert.Equal(t, 23, first.Info().Rows)

	// The pane alone again gets the row back.
	m.ClosePane(second)
	require.Eventually(t, func() bool { return len(m.View(s).Panes[0].Tabs) == 1 }, wait, 5*time.Millisecond)
	assert.Equal(t, 0, m.View(s).Panes[0].TabRows)
	require.Eventually(t, func() bool { return first.Info().Rows == 24 }, wait, 5*time.Millisecond,
		"the last pane of the place has %d rows, want 24", first.Info().Rows)
}

func TestANewTabSharesThePlaceOfItsPane(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	first := m.ActivePane(s)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	second := m.ActivePane(s)
	require.NotSame(t, first, second)

	places, shown := tabsOf(m, s)
	require.Len(t, places, 1, "a tab adds no place")
	assert.Equal(t, []*Pane{first, second}, places[0])
	assert.Equal(t, []*Pane{second}, shown)
	assert.Equal(t, 80, second.Info().Cols)
	assert.Equal(t, 23, second.Info().Rows)
	assert.Equal(t, 23, first.Info().Rows, "the pane behind keeps the size of the place")
	info, _ := m.Info(s)
	assert.Equal(t, 2, info.Windows[0].Panes)

	m.SelectTab(s, first)
	assert.Same(t, first, m.ActivePane(s))
	_, shown = tabsOf(m, s)
	assert.Equal(t, []*Pane{first}, shown)
	m.StepTab(s, 1)
	assert.Same(t, second, m.ActivePane(s))
	m.StepTab(s, 1)
	assert.Same(t, first, m.ActivePane(s), "a step past the last tab comes round to the first")
	assert.Same(t, second, m.Tab(s, 1))
	assert.Nil(t, m.Tab(s, 2))

	// A tab made from the first of the tabs goes after it, not at the end.
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	third := m.ActivePane(s)
	places, _ = tabsOf(m, s)
	assert.Equal(t, []*Pane{first, third, second}, places[0])

	// A split divides the pane in focus, inside its tab: the row keeps its tabs, and that tab holds both halves.
	require.NoError(t, m.Split(s, layout.Columns, Spawn{}))
	view := m.View(s)
	require.Len(t, view.Panes, 2)
	require.Len(t, view.Bars, 1)
	require.Len(t, view.Bars[0].Tabs, 3)
	assert.Equal(t, 2, view.Bars[0].Tabs[1].Panes)
	assert.Equal(t, 80, view.Bars[0].Rect.W, "the row of tabs is over both halves")
	m.StepPane(s, 1)
	assert.Same(t, third, m.ActivePane(s), "a step through the panes goes to the pane a place shows")
}

func TestATabThatEndsLeavesItsPlaceToTheOthers(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	first := m.ActivePane(s)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	second := m.ActivePane(s)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	third := m.ActivePane(s)

	// A pane behind a tab ends, and the shown one stays.
	m.ClosePane(first)
	require.Eventually(t, func() bool { places, _ := tabsOf(m, s); return len(places[0]) == 2 }, wait, 5*time.Millisecond)
	assert.Same(t, third, m.ActivePane(s))

	// The shown pane ends, and the tab before it shows.
	m.KillPane(s)
	require.Eventually(t, func() bool { places, _ := tabsOf(m, s); return len(places[0]) == 1 }, wait, 5*time.Millisecond)
	assert.Same(t, second, m.ActivePane(s))
	assert.True(t, m.View(s).Panes[0].Tabs[0].Shown)

	m.KillPane(s)
	require.Eventually(t, func() bool { _, ok := m.Info(s); return !ok }, wait, 5*time.Millisecond, "the last tab takes the session with it")
}

func TestATabMovesToAnotherPlaceOrToAPlaceOfItsOwn(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	a := m.ActivePane(s)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	b := m.ActivePane(s)
	require.NoError(t, m.MoveTab(s, a, a, PlaceTab, 5), "an index past the end is the end")
	places, _ := tabsOf(m, s)
	assert.Equal(t, []*Pane{b, a}, places[0])

	// A tab let go on the right of its own place takes that half.
	require.NoError(t, m.MoveTab(s, b, b, PlaceRight, 0))
	places, _ = tabsOf(m, s)
	require.Len(t, places, 2)
	assert.Equal(t, []*Pane{a}, places[0])
	assert.Equal(t, []*Pane{b}, places[1])
	assert.Same(t, b, m.ActivePane(s))
	assert.Equal(t, 39, b.Info().Cols)
	require.ErrorContains(t, m.MoveTab(s, b, b, PlaceLeft, 0), "alone in its place")

	// It goes back among the tabs of the other place, at the front.
	require.NoError(t, m.MoveTab(s, b, a, PlaceTab, 0))
	places, shown := tabsOf(m, s)
	require.Len(t, places, 1, "the place the pane left is gone")
	assert.Equal(t, []*Pane{b, a}, places[0])
	assert.Equal(t, []*Pane{b}, shown)
	assert.Equal(t, 80, b.Info().Cols)

	// A tab moves along its own row.
	require.NoError(t, m.MoveTab(s, b, a, PlaceTab, 1))
	places, _ = tabsOf(m, s)
	assert.Equal(t, []*Pane{a, b}, places[0])

	// A pane behind a tab goes over its place.
	require.NoError(t, m.MoveTab(s, a, b, PlaceUp, 0))
	view := m.View(s)
	require.Len(t, view.Panes, 2)
	assert.Same(t, a, view.Panes[0].Pane)
	assert.Equal(t, 0, view.Panes[0].Rect.Y)
	assert.Same(t, b, view.Panes[1].Pane)

	// A floating pane lands among the tabs of a place.
	require.NoError(t, m.FloatPane(s, Spawn{}))
	float := m.ActivePane(s)
	require.NoError(t, m.MoveTab(s, float, a, PlaceTab, -1))
	view = m.View(s)
	assert.Empty(t, view.Floats)
	assert.Len(t, view.Panes[0].Tabs, 2)
	assert.Same(t, float, m.ActivePane(s))

	// And a pane behind a tab floats, which leaves its place to the other.
	m.SelectTab(s, a)
	require.NoError(t, m.ToggleFloat(s))
	view = m.View(s)
	require.Len(t, view.Floats, 1)
	assert.Same(t, a, view.Floats[0].Pane)
	assert.Same(t, float, view.Panes[0].Pane)
	assert.Len(t, view.Panes[0].Tabs, 1)
}

// seenAll reports whether every pane a place shows tells its watchers of output.
func seenAll(m *Mux, s *Session) bool {
	for _, pane := range m.View(s).Panes {
		if !pane.Pane.visible.Load() {
			return false
		}
	}
	return true
}

func TestAPaneThatLeavesItsTabsIsSeen(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	a := m.ActivePane(s)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	b := m.ActivePane(s)
	require.False(t, a.visible.Load(), "a pane behind a tab draws for nobody")

	// The pane behind the tab takes a place of its own, and its place has no tabs left.
	require.NoError(t, m.MoveTab(s, a, b, PlaceLeft, 0))
	require.Len(t, m.View(s).Panes, 2)
	assert.True(t, seenAll(m, s), "both panes are on screen")

	// The shown pane of a place leaves it, and the pane that was behind it shows.
	require.NoError(t, m.MoveTab(s, a, b, PlaceTab, -1))
	require.False(t, b.visible.Load())
	require.NoError(t, m.MoveTab(s, a, a, PlaceDown, 0))
	require.Len(t, m.View(s).Panes, 2)
	assert.True(t, seenAll(m, s), "the pane that came to the front is on screen")

	// The shown pane floats, and leaves its place to the pane behind it.
	require.NoError(t, m.MoveTab(s, a, b, PlaceTab, -1))
	require.False(t, b.visible.Load())
	require.NoError(t, m.ToggleFloat(s))
	assert.True(t, a.visible.Load())
	assert.True(t, b.visible.Load(), "the place is the other pane's alone")
}

func TestOutputBehindATabMarksTheTab(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	m.Attach(s, 1, 80, 24)
	first := m.ActivePane(s)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	first.Type([]byte("echo behind\n"))
	require.Eventually(t, func() bool { return m.View(s).Panes[0].Tabs[0].Activity }, wait, 5*time.Millisecond)
	assert.False(t, m.View(s).Panes[0].Tabs[1].Activity)
	m.SelectTab(s, first)
	assert.False(t, m.View(s).Panes[0].Tabs[0].Activity, "a tab that comes to the front loses its mark")
}

// A tab beside a pane takes a row from it, and a shell such as bash draws its prompt again for the new size.
func TestARedrawForANewSizeDoesNotMarkTheTab(t *testing.T) {
	m := newTabbedMux(t)
	script := "trap 'echo redrawn; sleep 1.5; echo news' WINCH; echo ready; while :; do sleep 0.05; done"
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24, Spawn: Spawn{Command: []string{"/bin/sh", "-c", script}}})
	m.Attach(s, 1, 80, 24)
	shows(t, m, s, "ready")
	first := m.ActivePane(s)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	holds := func(text string) func() bool {
		return func() bool { return strings.Contains(first.Capture(), text) }
	}
	require.Eventually(t, holds("redrawn"), wait, 5*time.Millisecond)
	assert.Never(t, func() bool { return m.View(s).Panes[0].Tabs[0].Activity }, 300*time.Millisecond, 5*time.Millisecond)
	require.Eventually(t, holds("news"), wait, 5*time.Millisecond)
	require.Eventually(t, func() bool { return m.View(s).Panes[0].Tabs[0].Activity }, wait, 5*time.Millisecond, "later output is news")
}

func TestTabsAreSavedAndComeBack(t *testing.T) {
	hosts := &keyedHosts{}
	m := New(Config{Shell: "/bin/sh", Scrollback: 100, Hosts: hosts, TabRows: 1})
	t.Cleanup(m.Close)
	s := newSession(t, m, SessionOptions{Name: "work", Cols: 80, Rows: 24, Spawn: Spawn{Host: "box"}})
	require.NoError(t, m.NewTab(s, nil, Spawn{Host: "box"}))
	require.NoError(t, m.NewTab(s, nil, Spawn{Host: LocalHost}))
	require.NoError(t, m.Split(s, layout.Columns, Spawn{Host: LocalHost}))
	m.FocusSide(s, layout.Left)
	m.StepTab(s, -1)
	state := m.Save()
	require.Len(t, state.Sessions, 1)
	require.Empty(t, state.Sessions[0].Windows[0].Stacks, "the layout holds the tabs")
	require.Len(t, state.Sessions[0].Windows[0].Layout.Tabs, 3)
	assert.NotNil(t, state.Sessions[0].Windows[0].Layout.Tabs[2].A, "the tab that was split holds both halves")
	assert.Len(t, state.Sessions[0].Windows[0].Panes, 4)

	next := New(Config{Shell: "/bin/sh", Scrollback: 100, Hosts: &keyedHosts{}, TabRows: 1})
	t.Cleanup(next.Close)
	n, err := next.Restore(state, nil)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	back, err := next.Find("work")
	require.NoError(t, err)
	view := next.View(back)
	require.Len(t, view.Bars, 1, "the row of tabs comes back as it was")
	tabs := view.Bars[0].Tabs
	require.Len(t, tabs, 3)
	assert.True(t, tabs[1].Shown, "the tab that showed shows again")
	assert.Equal(t, "box", tabs[0].Pane.Info().Host)
	assert.Equal(t, 2, tabs[2].Panes, "the tab that was split holds both of its panes")
	assert.Equal(t, "", tabs[2].Pane.Info().Host)
	require.Len(t, view.Panes, 1)
}

// tabbedSide is the authority of a mirror of a gmux host, which has tabs.
type tabbedSide struct{ tmuxSide }

func (a *tabbedSide) NewTab(p string) { a.say("new-tab %s", p) }
func (a *tabbedSide) MoveTab(p, target string, place Place, index int) {
	a.say("move-tab %s %s %d %d", p, target, place, index)
}

func TestAMirrorOfAGmuxHostShowsAndMovesItsTabs(t *testing.T) {
	auth := &tabbedSide{}
	m := New(Config{Shell: "/bin/sh"})
	t.Cleanup(m.Close)
	s, err := m.NewMirror(Mirror{
		Name: "work", Host: "web", Target: "work", Authority: auth, Tabs: auth,
		NewPane: func(n int, _ Sink) (Backend, error) {
			return &tmuxPane{keyed: keyed{host: "web", done: make(chan struct{})}, number: n}, nil
		},
		Waiting: func(Sink) Backend { return &keyed{host: "web", done: make(chan struct{})} },
	})
	require.NoError(t, err)
	assert.False(t, m.Tabbed(s), "a mirror has no tabs until its host says it has")

	window := twoPanes("@0", 101, 30)
	window.Stacks = []SavedStack{{Shown: 7, Tabs: []layout.ID{8, 7, 9}}}
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{window}, TabRows: 1}))
	assert.True(t, m.Tabbed(s))
	view := m.View(s)
	require.Len(t, view.Panes, 2)
	assert.Equal(t, 1, view.TabRows)
	assert.Len(t, view.Panes[0].Tabs, 1)
	require.Len(t, view.Panes[1].Tabs, 3)
	assert.True(t, view.Panes[1].Tabs[1].Shown)
	assert.Same(t, view.Panes[1].Pane, view.Panes[1].Tabs[1].Pane)
	assert.Equal(t, 29, view.Panes[1].Pane.Info().Rows, "the terminal is under the row of tabs, as on the host")
	assert.Equal(t, 29, view.Panes[1].Tabs[0].Pane.Info().Rows, "a pane behind a tab has the size of its place")
	info, _ := m.Info(s)
	assert.Equal(t, 4, info.Windows[0].Panes)

	// What the user does with a tab goes to the host, which reports the result.
	behind := view.Panes[1].Tabs[0].Pane
	m.SelectTab(s, behind)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	require.NoError(t, m.MoveTab(s, behind, view.Panes[0].Pane, PlaceLeft, 0))
	assert.Equal(t, []string{"select-pane %8", "new-tab %7", "move-tab %8 %4 1 0"}, auth.heard())
	assert.Len(t, m.View(s).Panes, 2, "the mirror changes nothing by itself")

	// The host reports the pane in a place of its own, and the tabs follow.
	moved := MirrorWindow{
		Key: "@0", Name: "sh", Active: 8, Stacks: []SavedStack{{Shown: 7, Tabs: []layout.ID{7, 9}}},
		Layout: layout.Cell{W: 101, H: 30, Dir: layout.Columns, Kids: []layout.Cell{
			{W: 24, H: 30, ID: 8}, {X: 25, W: 25, H: 30, ID: 4}, {X: 51, W: 50, H: 30, ID: 7},
		}},
	}
	require.NoError(t, m.SetStructure(s, Structure{Windows: []MirrorWindow{moved}, TabRows: 1}))
	view = m.View(s)
	require.Len(t, view.Panes, 3)
	assert.Same(t, behind, view.Panes[0].Pane, "the pane kept its screen through the move")
	assert.Len(t, view.Panes[2].Tabs, 2)

	// A mirror of tmux has no tabs: a new tab is a new window there, and no tab moves.
	plain, ps, tmux, _ := newMirror(t)
	require.NoError(t, plain.SetStructure(ps, Structure{Windows: []MirrorWindow{twoPanes("@0", 101, 30)}}))
	require.NoError(t, plain.NewTab(ps, nil, Spawn{}))
	assert.Contains(t, tmux.heard(), "new-window")
	panes := plain.View(ps).Panes
	require.ErrorContains(t, plain.MoveTab(ps, panes[0].Pane, panes[1].Pane, PlaceTab, -1), "tmux has no tabs")
}
