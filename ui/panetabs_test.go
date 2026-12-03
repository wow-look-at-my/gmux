package ui

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml/input"
)

// newTabbedRig is a rig whose panes keep a row for their tabs, as a server's panes do.
func newTabbedRig(t *testing.T, width, height int) *rig {
	t.Helper()
	return newRigOn(t, width, height, mux.Config{TabRows: TabRows, Shell: plainShell()}, nil)
}

// tabID is the id of a pane's tab.
func tabID(p *mux.Pane) string { return paneTabPrefix + strconv.Itoa(p.Info().ID) }

// drag holds the left button from one cell to another, with a move between.
func (r *rig) dragTo(fromX, fromY, toX, toY int) {
	r.t.Helper()
	r.mouse(input.Press, input.ButtonLeft, fromX, fromY)
	r.mouse(input.Motion, input.ButtonLeft, (fromX+toX)/2, (fromY+toY)/2)
	r.mouse(input.Motion, input.ButtonLeft, toX, toY)
	r.frame()
	r.mouse(input.Release, input.ButtonLeft, toX, toY)
	r.frame()
}

// placed is the panes the places on screen show, and the tabs of each place.
func (r *rig) placed() (shown []*mux.Pane, tabs [][]*mux.Pane) {
	for _, pane := range r.mux.View(r.session).Panes {
		shown = append(shown, pane.Pane)
		var row []*mux.Pane
		for _, tab := range pane.Tabs {
			row = append(row, tab.Pane)
		}
		tabs = append(tabs, row)
	}
	return shown, tabs
}

// onScreen reports whether an element with an id is in the frame.
func (r *rig) onScreen(id string) bool {
	r.t.Helper()
	r.frame()
	_, ok := r.client.View().UI().Target(id)
	return ok
}

func TestAPaneHasARowOfTabsWhileItsPlaceHoldsSeveral(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	first := r.mux.ActivePane(r.session)
	windows, _ := r.bars()
	assert.Regexp(t, `^ 1:\S+ ×  \+`, windows, "the row over the window has the tab of the one window, and the cell that adds one")
	assert.Equal(t, 21, first.Info().Rows, "a pane alone in its place has no row of tabs, so its terminal has every row")
	assert.False(t, r.onScreen(tabID(first)), "a pane alone in its place has no tab")
	assert.False(t, r.onScreen(paneBarPrefix+strconv.Itoa(first.Info().ID)))
	assert.False(t, r.onScreen(paneNewPrefix+strconv.Itoa(first.Info().ID)))
	r.typeLine("clear; echo on-the-top-row")
	r.eventually(func() bool { return strings.HasPrefix(r.window()[0], "on-the-top-row") },
		"the terminal of a pane alone does not start on the first row of the window")

	// The keys add a tab in the pane. The place then has a row of tabs, and both terminals are under it.
	r.keys("ctrl+b", "C")
	second := r.mux.ActivePane(r.session)
	require.NotSame(t, first, second)
	assert.Contains(t, r.window()[0], "sh ×", "the pane's first row is its tabs")
	assert.Contains(t, r.window()[0], "+")
	assert.Equal(t, 20, second.Info().Rows, "the terminal is under the row of tabs")
	assert.Equal(t, 20, first.Info().Rows, "the pane behind the tab is under it too")
	windows, _ = r.bars()
	assert.NotContains(t, windows, "2:", "a tab in a pane is no window")
	r.typeLine("echo under-the-tabs")
	r.shows("under-the-tabs")
	assert.NotContains(t, r.window()[0], "under-the-tabs")

	tip, _ := r.tooltip(tabID(first))
	assert.Contains(t, tip, "Drag it")

	// The cell after the tabs adds a tab too.
	r.clickOn(paneNewPrefix + strconv.Itoa(second.Info().ID))
	third := r.mux.ActivePane(r.session)
	_, tabs := r.placed()
	assert.Equal(t, [][]*mux.Pane{{first, second, third}}, tabs)

	// A click on a tab shows its pane, and the keys step through the tabs.
	r.clickOn(tabID(first))
	assert.Same(t, first, r.mux.ActivePane(r.session))
	r.keys("ctrl+b", "N")
	assert.Same(t, second, r.mux.ActivePane(r.session))
	r.keys("ctrl+b", "P")
	assert.Same(t, first, r.mux.ActivePane(r.session))
	r.clickOn(tabID(third))
	assert.Same(t, third, r.mux.ActivePane(r.session))

	// The cell at the end of a tab closes it.
	r.clickOn(paneClosePrefix + strconv.Itoa(second.Info().ID))
	r.eventually(func() bool { _, tabs := r.placed(); return len(tabs[0]) == 2 }, "the tab never closed")
	_, tabs = r.placed()
	assert.Equal(t, [][]*mux.Pane{{first, third}}, tabs)

	// The last tab but one closes, and the pane alone gets its row back.
	r.clickOn(paneClosePrefix + strconv.Itoa(third.Info().ID))
	r.eventually(func() bool { _, tabs := r.placed(); return len(tabs[0]) == 1 }, "the tab never closed")
	r.eventually(func() bool { return first.Info().Rows == 21 }, "the pane alone never got the row of its tabs back")
	assert.False(t, r.onScreen(tabID(first)), "the pane alone again has no tab")
}

func TestATabDragsToASideOfAPaneAndToAnotherPane(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	first := r.mux.ActivePane(r.session)
	r.keys("ctrl+b", "C")
	second := r.mux.ActivePane(r.session)

	// Let go on the right quarter of the pane, the tab takes the right half.
	x, y := r.at(tabID(second))
	r.dragTo(x, y, 75, 12)
	shown, tabs := r.placed()
	require.Equal(t, []*mux.Pane{first, second}, shown)
	assert.Equal(t, [][]*mux.Pane{{first}, {second}}, tabs)
	view := r.mux.View(r.session)
	assert.Equal(t, 41, view.Panes[1].Rect.X)
	assert.False(t, r.onScreen(tabID(second)), "the new pane is alone in its place, so it has no row of tabs")
	assert.False(t, r.onScreen(tabID(first)), "and the pane it left is alone too")
	assert.Equal(t, 21, second.Info().Rows)

	// Let go in the middle of the other pane, it joins that pane's tabs at the end.
	r.keys("ctrl+b", "C")
	third := r.mux.ActivePane(r.session)
	_, tabs = r.placed()
	require.Equal(t, [][]*mux.Pane{{first}, {second, third}}, tabs)
	x, y = r.at(tabID(third))
	r.dragTo(x, y, 20, 12)
	_, tabs = r.placed()
	assert.Equal(t, [][]*mux.Pane{{first, third}, {second}}, tabs)

	// A press and a release with no move is a click.
	x, y = r.at(tabID(first))
	r.click(input.ButtonLeft, x, y)
	assert.Same(t, first, r.mux.ActivePane(r.session))
	_, tabs = r.placed()
	assert.Equal(t, [][]*mux.Pane{{first, third}, {second}}, tabs)

	// Let go on a row of tabs, it goes among them before the tab under the pointer.
	x, y = r.at(tabID(third))
	fx, fy := r.at(tabID(first))
	r.dragTo(x, y, fx, fy)
	_, tabs = r.placed()
	assert.Equal(t, [][]*mux.Pane{{third, first}, {second}}, tabs)

	// Let go at the bottom of a pane, it takes the lower half.
	x, y = r.at(tabID(first))
	r.dragTo(x, y, 20, 21)
	view = r.mux.View(r.session)
	require.Len(t, view.Panes, 3)
	for _, pane := range view.Panes {
		assert.Len(t, pane.Tabs, 1, "every pane is alone in its place")
		switch pane.Pane {
		case first:
			assert.Equal(t, 0, pane.Rect.X)
			assert.Greater(t, pane.Rect.Y, 0, "the tab took the lower half")
		case third:
			assert.Equal(t, 0, pane.Rect.X)
			assert.Equal(t, 0, pane.Rect.Y)
		}
	}
}

func TestAHeldTabMarksWhereItWouldLand(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	r.keys("ctrl+b", "C")
	second := r.mux.ActivePane(r.session)
	x, y := r.at(tabID(second))
	r.mouse(input.Press, input.ButtonLeft, x, y)
	r.mouse(input.Motion, input.ButtonLeft, 75, 12)
	assert.Equal(t, 40, r.client.dropMark().X, "the right half is marked")
	assert.Equal(t, 40, r.client.dropMark().W)
	_, info := r.bars()
	assert.Contains(t, info, "MOVE")
	r.mouse(input.Release, input.ButtonLeft, 75, 12)
	assert.True(t, r.client.dropMark().Empty())

	// A window's tab held over a pane marks where it would land too.
	r.withQuietWindows("logs")
	x, y = r.at(tabPrefix + "1")
	r.mouse(input.Press, input.ButtonLeft, x, y)
	r.mouse(input.Motion, input.ButtonLeft, 5, 12)
	assert.Equal(t, 0, r.client.dropMark().X, "the left half of the pane under the pointer is marked")
	assert.Equal(t, 20, r.client.dropMark().W)
	// Back on the window row, the tab marks no pane.
	r.mouse(input.Motion, input.ButtonLeft, x+20, y)
	assert.True(t, r.client.dropMark().Empty())
	r.mouse(input.Release, input.ButtonLeft, x+20, y)
	assert.True(t, r.client.dropMark().Empty())
}

func TestTheWindowRowShowsTabsForSeveralWindows(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	r.keys("ctrl+b", "c")
	windows, _ := r.bars()
	assert.Contains(t, windows, "1:")
	assert.Contains(t, windows, "2:")
	r.keys("ctrl+b", "p")
	info, _ := r.mux.Info(r.session)
	assert.True(t, info.Windows[0].Active)

	// A tab nested in a pane is no window.
	r.keys("ctrl+b", "C")
	windows, _ = r.bars()
	assert.NotContains(t, windows, "3:")
	_, tabs := r.placed()
	assert.Len(t, tabs[0], 2)
}
