package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
)

func TestASplitStaysInsideItsTabAndTheTabClosesWhole(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	first := r.mux.ActivePane(r.session)
	quiet := mux.Spawn{Command: []string{"sleep", "600"}}
	require.NoError(t, r.mux.NewTab(r.session, nil, quiet))
	second := r.mux.ActivePane(r.session)

	// The key that splits divides the pane in focus. The other tab of the row is not split with it.
	require.NoError(t, r.mux.Split(r.session, layout.Columns, quiet))
	third := r.mux.ActivePane(r.session)
	view := r.mux.View(r.session)
	require.Len(t, view.Bars, 1)
	assert.Equal(t, 80, view.Bars[0].Rect.W, "the row of tabs is over both halves")
	require.Len(t, view.Bars[0].Tabs, 2)
	group := view.Bars[0].Tabs[1]
	require.True(t, group.Group(), "the tab that was split holds both of its panes")
	assert.Equal(t, 2, group.Panes)
	r.clickOn(tabID(first))
	require.Len(t, r.mux.View(r.session).Panes, 1, "the other tab hides both halves")
	assert.Same(t, first, r.mux.ActivePane(r.session))

	// The close cell of the group asks about what runs in all of its panes, and then closes them all.
	r.clickOn(paneClosePrefix + tabKey(group.ID))
	require.Equal(t, "menu", r.client.overlay())
	assert.Contains(t, strings.Join(r.lines(), "\n"), "Close, and end sleep")
	_, tabs := r.placed()
	require.Len(t, tabs[0], 2, "nothing closed yet")
	r.clickItem(0)
	r.eventually(func() bool { return len(r.mux.Panes(r.session)) == 1 }, "the panes of the group never closed")
	assert.NotContains(t, r.mux.Panes(r.session), second)
	assert.NotContains(t, r.mux.Panes(r.session), third)
	assert.Empty(t, r.mux.View(r.session).Bars, "the pane that is left is alone, and has no row of tabs")
}

func TestAWindowOfSeveralPanesNestsAndItsTabsShowInsideItsTab(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	first := r.mux.ActivePane(r.session)
	quiet := mux.Spawn{Command: []string{"sleep", "600"}}

	// A second window with a split and a tab of its own.
	require.NoError(t, r.mux.NewWindow(r.session, quiet))
	left := r.mux.ActivePane(r.session)
	require.NoError(t, r.mux.Split(r.session, layout.Columns, quiet))
	right := r.mux.ActivePane(r.session)
	require.NoError(t, r.mux.NewTab(r.session, nil, quiet))
	inner := r.mux.ActivePane(r.session)
	r.mux.SelectWindow(r.session, 0)
	r.frame()

	// Its tab let go on the middle of the pane: the whole window is one tab there.
	x, y := r.at(tabPrefix + "1")
	r.dragTo(x, y, 40, 12)
	info, _ := r.mux.Info(r.session)
	require.Len(t, info.Windows, 1, "the window is a tab now")
	view := r.mux.View(r.session)
	require.Len(t, view.Bars, 2, "the row of the pane's tabs, and the row of the window's own tabs inside its tab")
	group := view.Bars[0].Tabs[1]
	require.True(t, group.Group())
	assert.Equal(t, 3, group.Panes)
	groupTab := paneTabPrefix + tabKey(group.ID)
	assert.True(t, r.onScreen(groupTab))
	assert.True(t, r.onScreen(tabID(first)))
	assert.True(t, r.onScreen(tabID(inner)), "the tabs inside the tab are on screen")
	assert.True(t, r.onScreen(tabID(right)))
	assert.Contains(t, r.window()[0], "[3]", "the tab of a group says how many panes it holds")
	assert.True(t, r.onScreen(paneClosePrefix+tabKey(group.ID)), "a group has a cell that closes it, as a pane has")
	tip, _ := r.tooltip(groupTab)
	assert.Contains(t, tip, "several panes")
	assert.Equal(t, 1, view.Bars[1].Rect.Y, "the inner row is under the outer one")
	assert.Equal(t, 19, inner.Info().Rows, "a pane under both rows")
	assert.Equal(t, 20, left.Info().Rows)

	// The first tab hides all of the window, and the group's tab shows it again.
	r.clickOn(tabID(first))
	assert.Same(t, first, r.mux.ActivePane(r.session))
	assert.False(t, r.onScreen(tabID(inner)))
	require.Len(t, r.mux.View(r.session).Panes, 1)
	r.clickOn(groupTab)
	assert.True(t, r.onScreen(tabID(inner)))
	require.Len(t, r.mux.View(r.session).Panes, 2)

	// A tab of the inner row goes to the outer row by a drag, and back on the middle of a pane inside.
	r.now = r.now.Add(time.Hour)
	x, y = r.at(tabID(inner))
	fx, fy := r.at(tabID(first))
	r.dragTo(x, y, fx, fy)
	view = r.mux.View(r.session)
	require.Len(t, view.Bars, 1, "the window's own row had one tab left, and is gone")
	assert.Len(t, view.Bars[0].Tabs, 3)

	// The group's tab let go on the window row: it is a window again, with its split.
	r.now = r.now.Add(time.Hour)
	group = view.Bars[0].Tabs[2]
	require.True(t, group.Group())
	r.clickOn(paneTabPrefix + tabKey(group.ID))
	x, y = r.at(paneTabPrefix + tabKey(group.ID))
	r.dragTo(x, y, 60, 1)
	info, _ = r.mux.Info(r.session)
	require.Len(t, info.Windows, 2)
	assert.True(t, info.Windows[1].Active)
	require.Len(t, r.mux.View(r.session).Panes, 2, "the window that left has its panes side by side")
	assert.Same(t, left, r.mux.View(r.session).Panes[0].Pane)
}
