package mux

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

func TestAWindowNestsAsATabOfAPane(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	target := m.ActivePane(s)
	require.NoError(t, m.NewWindow(s, Spawn{}))
	moved := m.ActivePane(s)
	m.SelectWindow(s, 0)

	require.NoError(t, m.NestWindow(s, 1, layout.ID(target.ID), PlaceTab, -1))
	assert.Equal(t, []int{2}, windowPanes(m, s), "the window of the moved pane ended")
	places, _ := tabsOf(m, s)
	require.Len(t, places, 1, "a tab adds no place")
	assert.Equal(t, []*Pane{target, moved}, places[0])
	assert.Equal(t, 1, m.View(s).Panes[0].TabRows, "the place of two tabs keeps a row for them")
	assert.Equal(t, 23, moved.Info().Rows)
}

func TestAWindowNestsBesideAPane(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	target := m.ActivePane(s)
	require.NoError(t, m.NewWindow(s, Spawn{}))
	moved := m.ActivePane(s)
	m.SelectWindow(s, 0)

	require.NoError(t, m.NestWindow(s, 1, layout.ID(target.ID), PlaceRight, 0))
	assert.Equal(t, []int{2}, windowPanes(m, s))
	places, _ := tabsOf(m, s)
	require.Len(t, places, 2, "a split adds a place")
	assert.Equal(t, [][]*Pane{{target}, {moved}}, places)
	view := m.View(s)
	assert.Less(t, view.Panes[0].Rect.X, view.Panes[1].Rect.X, "the moved pane is on the right")
	assert.Equal(t, 0, view.Panes[1].TabRows, "a pane alone in its place has no row of tabs")
	assert.Equal(t, 24, moved.Info().Rows)
}

func TestNestWindowRefusesTheWindowOnScreenAndAWindowThatIsNotThere(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	target := m.ActivePane(s)
	require.ErrorContains(t, m.NestWindow(s, 0, layout.ID(target.ID), PlaceTab, -1), "on screen")
	require.NoError(t, m.NewWindow(s, Spawn{}))
	m.SelectWindow(s, 0)
	require.ErrorContains(t, m.NestWindow(s, 5, layout.ID(target.ID), PlaceTab, -1), "no such window")
	require.ErrorContains(t, m.NestWindow(s, 1, layout.ID(99), PlaceTab, -1), "not in the window")
	assert.Equal(t, []int{1, 1}, windowPanes(m, s), "a refused move changes nothing")
}

// bars is the tabs of each row of tabs on screen, a pane. This holds by its id and a group by the count of its
// panes below zero.
func bars(m *Mux, s *Session) [][]int {
	var out [][]int
	for _, bar := range m.View(s).Bars {
		var row []int
		for _, tab := range bar.Tabs {
			if tab.Group() {
				row = append(row, -tab.Panes)
				continue
			}
			row = append(row, tab.Pane.ID)
		}
		out = append(out, row)
	}
	return out
}

func TestAWindowOfSeveralPanesNestsWholeAndTabsNestInTabs(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	first := m.ActivePane(s)

	// A second window gets a split and a tab of its own, then nests in the first as one tab.
	require.NoError(t, m.NewWindow(s, Spawn{}))
	left := m.ActivePane(s)
	require.NoError(t, m.Split(s, layout.Columns, Spawn{}))
	right := m.ActivePane(s)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	inner := m.ActivePane(s)
	m.SelectWindow(s, 0)
	require.NoError(t, m.NestWindow(s, 1, layout.ID(first.ID), PlaceTab, -1))

	assert.Equal(t, []int{4}, windowPanes(m, s), "the window is one tab of the first, with every pane it had")
	assert.Equal(t, [][]int{{first.ID, -3}, {right.ID, inner.ID}}, bars(m, s),
		"the outer row has the pane and the window that came, and the row of the window's own tabs is inside it")
	view := m.View(s)
	require.Len(t, view.Bars, 2)
	assert.Equal(t, layout.Rect{X: 0, Y: 0, W: 80, H: 1}, view.Bars[0].Rect)
	assert.Equal(t, 1, view.Bars[1].Rect.Y, "the inner row is under the outer one")
	assert.Greater(t, view.Bars[1].Rect.X, 0, "and over the right half only")
	assert.Same(t, inner, m.ActivePane(s))
	assert.Equal(t, 23, left.Info().Rows, "a pane under one row of tabs")
	assert.Equal(t, 22, inner.Info().Rows, "a pane under a row of tabs inside a row of tabs")
	assert.Equal(t, 22, right.Info().Rows, "the pane behind the inner tab has its size")
	assert.Equal(t, 23, first.Info().Rows, "the pane behind the outer tab has its size")

	// A third level: a tab beside the inner pane's own, by a second nesting.
	require.NoError(t, m.NewWindow(s, Spawn{}))
	deep := m.ActivePane(s)
	require.NoError(t, m.NewTab(s, nil, Spawn{}))
	deeper := m.ActivePane(s)
	m.SelectWindow(s, 0)
	require.NoError(t, m.NestWindow(s, 1, layout.ID(inner.ID), PlaceTab, -1))
	assert.Equal(t, [][]int{{first.ID, -5}, {right.ID, inner.ID, -2}, {deep.ID, deeper.ID}}, bars(m, s))
	assert.Equal(t, 21, deeper.Info().Rows, "a pane under three rows of tabs")

	// The outer tab shows the first pane again, and nothing of the nested window is on screen.
	m.SelectTab(s, first)
	assert.Equal(t, [][]int{{first.ID, -5}}, bars(m, s))
	require.Len(t, m.View(s).Panes, 1)

	// The saved session comes back with every level.
	state := m.save(true)
	back := newTabbedMux(t)
	_, err := back.Restore(state, nil)
	require.NoError(t, err)
	restored := back.sessions[0]
	assert.Equal(t, [][]int{{1, -5}}, bars(back, restored))
	back.StepTab(restored, 1)
	require.Len(t, bars(back, restored), 3, "the tabs inside the tab came back")

	// The nested window leaves as a tab does, and is a window again with its splits and tabs.
	group := m.View(s).Bars[0].Tabs[1]
	require.True(t, group.Group())
	require.NoError(t, m.Unnest(s, group.ID, s))
	assert.Equal(t, []int{1, 5}, windowPanes(m, s))
	assert.Equal(t, [][]int{{right.ID, inner.ID, -2}, {deep.ID, deeper.ID}}, bars(m, s))
}

// shape is the rows of tabs of a session with no pane ids in them. This is where each row lies, and for each tab
// how many panes it holds.
func shape(m *Mux, s *Session) (rects []layout.Rect, counts [][]int) {
	for _, bar := range m.View(s).Bars {
		rects = append(rects, bar.Rect)
		var row []int
		for _, tab := range bar.Tabs {
			row = append(row, tab.Panes)
		}
		counts = append(counts, row)
	}
	return rects, counts
}

func TestAMirrorOfAGmuxHostShowsTheTabsInsideItsTabs(t *testing.T) {
	// The host has a window of a split and its own tabs nested in a pane, as a session there shows it.
	host := newTabbedMux(t)
	hs := newSession(t, host, SessionOptions{Cols: 80, Rows: 24})
	first := host.ActivePane(hs)
	require.NoError(t, host.NewWindow(hs, Spawn{}))
	require.NoError(t, host.Split(hs, layout.Columns, Spawn{}))
	require.NoError(t, host.NewTab(hs, nil, Spawn{}))
	host.SelectWindow(hs, 0)
	require.NoError(t, host.NestWindow(hs, 1, layout.ID(first.ID), PlaceTab, -1))
	st, ok := host.Structure(hs)
	require.True(t, ok)
	require.NotNil(t, st.Windows[0].Tree, "a window with tabs inside tabs says its whole layout")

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
	require.NoError(t, m.SetStructure(s, st))

	wantRects, wantCounts := shape(host, hs)
	gotRects, gotCounts := shape(m, s)
	require.Len(t, wantCounts, 2, "the host shows a row of tabs inside a tab")
	assert.Equal(t, wantCounts, gotCounts, "the mirror has every row of tabs the host has")
	assert.Equal(t, wantRects, gotRects, "and each lies where it lies there")
	hostPanes, panes := host.View(hs).Panes, m.View(s).Panes
	require.Len(t, panes, len(hostPanes))
	for i := range panes {
		assert.Equal(t, hostPanes[i].Rect, panes[i].Rect)
	}
	info, _ := m.Info(s)
	assert.Equal(t, 4, info.Windows[0].Panes, "the panes behind the tabs are the mirror's too")

	// What the user does with a group goes to the host by the group's own key.
	view := m.View(s)
	group := view.Bars[0].Tabs[1]
	require.True(t, group.Group())
	alone := view.Bars[0].Tabs[0]
	require.NoError(t, m.MoveGroup(s, group.ID, alone.ID, PlaceTab, 0))
	require.NoError(t, m.NewTabBeside(s, group.ID, Spawn{}))
	m.ShowTab(s, alone.ID)
	key := fmt.Sprintf("%%%d", first.ID)
	assert.Equal(t, []string{"move-tab g1 " + key + " 0 0", "new-tab g1", "select-pane " + key}, auth.heard())

	// The host shows its first tab, and the mirror follows: nothing of the group is on screen.
	host.SelectTab(hs, first)
	st, _ = host.Structure(hs)
	require.NoError(t, m.SetStructure(s, st))
	_, gotCounts = shape(m, s)
	assert.Equal(t, [][]int{{1, 3}}, gotCounts)
	require.Len(t, m.View(s).Panes, 1)
}

func TestAGroupMovesAsOneTab(t *testing.T) {
	m := newTabbedMux(t)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	first := m.ActivePane(s)
	require.NoError(t, m.Split(s, layout.Columns, Spawn{}))
	other := m.ActivePane(s)
	require.NoError(t, m.NewWindow(s, Spawn{}))
	require.NoError(t, m.Split(s, layout.Rows, Spawn{}))
	m.SelectWindow(s, 0)
	require.NoError(t, m.NestWindow(s, 1, layout.ID(first.ID), PlaceTab, -1))
	require.Equal(t, [][]int{{first.ID, -2}}, bars(m, s))
	group := m.View(s).Bars[0].Tabs[1].ID

	// The group goes to the tabs of the other pane, whole.
	require.NoError(t, m.MoveGroup(s, group, layout.ID(other.ID), PlaceTab, 0))
	assert.Equal(t, [][]int{{-2, other.ID}}, bars(m, s))
	require.Len(t, m.View(s).Panes, 3, "the first pane, and the pair of the group")

	// It does not move into itself.
	inside := m.ActivePane(s)
	require.Error(t, m.MoveGroup(s, m.View(s).Bars[0].Tabs[0].ID, layout.ID(inside.ID), PlaceTab, -1))

	// A pane of the group closes, and the tab that is left is a pane.
	m.ClosePane(inside)
	require.Eventually(t, func() bool { return len(bars(m, s)) == 1 && bars(m, s)[0][0] > 0 }, wait, 5*time.Millisecond,
		"the group of one pane left never became a pane")
}

// names is the names of the sessions in the order of the group row.
func names(m *Mux) []string {
	var out []string
	for _, info := range m.List() {
		out = append(out, info.Name)
	}
	return out
}

func TestASessionMovesAlongTheGroupRowAndKeepsItsPlace(t *testing.T) {
	m := newMux(t)
	a := newSession(t, m, SessionOptions{Name: "a"})
	newSession(t, m, SessionOptions{Name: "b"})
	c := newSession(t, m, SessionOptions{Name: "c"})
	require.Equal(t, []string{"a", "b", "c"}, names(m))

	m.MoveSession(c, 0)
	assert.Equal(t, []string{"c", "a", "b"}, names(m))
	m.MoveSession(a, 2)
	assert.Equal(t, []string{"c", "b", "a"}, names(m))
	m.MoveSession(a, 5)
	m.MoveSession(a, -1)
	assert.Equal(t, []string{"c", "b", "a"}, names(m), "a place past the row moves nothing")

	// A new session goes at the end.
	newSession(t, m, SessionOptions{Name: "d"})
	assert.Equal(t, []string{"c", "b", "a", "d"}, names(m))

	// The order crosses a save. A session comes back in its place, those that come later too.
	state := m.save(true)
	assert.Equal(t, []string{"c", "b", "a", "d"}, state.Order)
	back := newMux(t)
	back.order = state.Order
	for _, name := range []string{"d", "a", "c"} {
		newSession(t, back, SessionOptions{Name: name})
	}
	assert.Equal(t, []string{"c", "a", "d"}, names(back), "each takes its place by the order, whatever comes first")
	newSession(t, back, SessionOptions{Name: "b"})
	assert.Equal(t, []string{"c", "b", "a", "d"}, names(back))
	newSession(t, back, SessionOptions{Name: "new"})
	assert.Equal(t, []string{"c", "b", "a", "d", "new"}, names(back), "a session the order does not name goes at the end")

	// A mirror comes back under a name of its own, and then takes the name it had: it goes back to its place.
	late := newMux(t)
	late.order = []string{"m", "n"}
	newSession(t, late, SessionOptions{Name: "n"})
	mirror := newSession(t, late, SessionOptions{Name: "work@web"})
	require.Equal(t, []string{"n", "work@web"}, names(late))
	require.NoError(t, late.RenameSession(mirror, "m"))
	assert.Equal(t, []string{"m", "n"}, names(late))
	// A rename the user makes moves nothing.
	require.NoError(t, late.RenameSession(mirror, "renamed"))
	assert.Equal(t, []string{"renamed", "n"}, names(late))

	// A move keeps the names of sessions that have not come back, so that they still come back in order.
	gone := newMux(t)
	gone.order = []string{"x", "y", "z"}
	z := newSession(t, gone, SessionOptions{Name: "z"})
	newSession(t, gone, SessionOptions{Name: "x"})
	gone.MoveSession(z, 0)
	newSession(t, gone, SessionOptions{Name: "y"})
	assert.Equal(t, []string{"z", "x", "y"}, names(gone))
}

func TestAWindowOfOnePaneMovesToAnotherSession(t *testing.T) {
	m := newTabbedMux(t)
	a := newSession(t, m, SessionOptions{Name: "a", Cols: 80, Rows: 24})
	b := newSession(t, m, SessionOptions{Name: "b", Cols: 80, Rows: 24})
	require.NoError(t, m.NewWindow(a, Spawn{}))
	moved := m.ActivePane(a)

	require.NoError(t, m.SendWindow(a, 1, b))
	assert.Equal(t, []int{1}, windowPanes(m, a))
	assert.Equal(t, []int{1, 1}, windowPanes(m, b), "the window is the last of the other session")
	assert.Same(t, moved, m.ActivePane(b))

	require.NoError(t, m.SendWindow(b, 0, b), "a move to its own session does nothing")
	assert.Equal(t, []int{1, 1}, windowPanes(m, b))

	require.NoError(t, m.Split(b, layout.Columns, Spawn{}))
	require.NoError(t, m.SendWindow(b, 1, a), "a window of several panes moves whole")
	assert.Equal(t, []int{1, 2}, windowPanes(m, a))
}
