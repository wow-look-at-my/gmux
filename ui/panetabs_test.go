package ui

import (
	"strconv"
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

func TestEachPaneHasARowOfTabs(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	first := r.mux.ActivePane(r.session)
	windows, _ := r.bars()
	assert.Contains(t, windows, " 1  × ", "the row over the window has the tab of the one window")
	assert.NotContains(t, windows, "1:", "and the tab does not say the program again")
	x, _ := r.at(idNewWindow)
	assert.Positive(t, x, "the cell that adds a window is there with one window")
	assert.Contains(t, r.window()[0], "sh ×", "the pane's first row is its tabs")
	assert.Contains(t, r.window()[0], "+")
	assert.Equal(t, 21, first.Info().Rows, "the terminal is under the row of tabs")
	r.typeLine("echo under-the-tabs")
	r.shows("under-the-tabs")
	assert.NotContains(t, r.window()[0], "under-the-tabs")

	tip, _ := r.tooltip(tabID(first))
	assert.Contains(t, tip, "Drag it")

	// The cell after the tabs adds a tab, and the keys do too.
	r.clickOn(paneNewPrefix + strconv.Itoa(first.Info().ID))
	second := r.mux.ActivePane(r.session)
	require.NotSame(t, first, second)
	r.keys("ctrl+b", "c")
	third := r.mux.ActivePane(r.session)
	_, tabs := r.placed()
	assert.Equal(t, [][]*mux.Pane{{first, second, third}}, tabs)

	// A click on a tab shows its pane, and the keys step through the tabs.
	r.frame()
	r.clickOn(tabID(first))
	assert.Same(t, first, r.mux.ActivePane(r.session))
	r.keys("ctrl+b", "n")
	assert.Same(t, second, r.mux.ActivePane(r.session))
	r.keys("ctrl+b", "p")
	assert.Same(t, first, r.mux.ActivePane(r.session))
	r.keys("ctrl+b", "3")
	assert.Same(t, third, r.mux.ActivePane(r.session))

	// The cell at the end of a tab closes it.
	r.frame()
	r.clickOn(paneClosePrefix + strconv.Itoa(second.Info().ID))
	r.eventually(func() bool { _, tabs := r.placed(); return len(tabs[0]) == 2 }, "the tab never closed")
	_, tabs = r.placed()
	assert.Equal(t, [][]*mux.Pane{{first, third}}, tabs)
}

func TestATabDragsToASideOfAPaneAndToAnotherPane(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	first := r.mux.ActivePane(r.session)
	r.keys("ctrl+b", "c")
	second := r.mux.ActivePane(r.session)
	r.frame()

	// Let go on the right quarter of the pane, the tab takes the right half.
	x, y := r.at(tabID(second))
	r.dragTo(x, y, 75, 12)
	shown, tabs := r.placed()
	require.Equal(t, []*mux.Pane{first, second}, shown)
	assert.Equal(t, [][]*mux.Pane{{first}, {second}}, tabs)
	view := r.mux.View(r.session)
	assert.Equal(t, 41, view.Panes[1].Rect.X)
	assert.Contains(t, r.window()[0][view.Panes[1].Rect.X:], "sh ×", "the new pane has a row of tabs of its own")

	// Let go on the other pane's row of tabs, it joins that pane's tabs before the tab under the pointer.
	x, y = r.at(tabID(second))
	fx, fy := r.at(tabID(first))
	r.dragTo(x, y, fx, fy)
	shown, tabs = r.placed()
	require.Equal(t, []*mux.Pane{second}, shown)
	assert.Equal(t, [][]*mux.Pane{{second, first}}, tabs)

	// Let go at the bottom of the pane, it takes the lower half.
	x, y = r.at(tabID(first))
	r.dragTo(x, y, 40, 20)
	view = r.mux.View(r.session)
	require.Len(t, view.Panes, 2)
	assert.Same(t, second, view.Panes[0].Pane)
	assert.Same(t, first, view.Panes[1].Pane)
	assert.Equal(t, 0, view.Panes[1].Rect.X)
	assert.Greater(t, view.Panes[1].Rect.Y, 0)

	// Let go in the middle of the other pane, it joins that pane's tabs at the end.
	x, y = r.at(tabID(first))
	r.dragTo(x, y, 40, 5)
	_, tabs = r.placed()
	assert.Equal(t, [][]*mux.Pane{{second, first}}, tabs)

	// A press and a release with no move is a click.
	x, y = r.at(tabID(second))
	r.click(input.ButtonLeft, x, y)
	assert.Same(t, second, r.mux.ActivePane(r.session))
	_, tabs = r.placed()
	assert.Equal(t, [][]*mux.Pane{{second, first}}, tabs)
}

func TestAHeldTabMarksWhereItWouldLand(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	r.keys("ctrl+b", "c")
	second := r.mux.ActivePane(r.session)
	r.frame()
	x, y := r.at(tabID(second))
	r.mouse(input.Press, input.ButtonLeft, x, y)
	r.mouse(input.Motion, input.ButtonLeft, 75, 12)
	assert.Equal(t, 40, r.client.dropMark().X, "the right half is marked")
	assert.Equal(t, 40, r.client.dropMark().W)
	_, info := r.bars()
	assert.Contains(t, info, "MOVE")
	r.mouse(input.Release, input.ButtonLeft, 75, 12)
	assert.True(t, r.client.dropMark().Empty())
}

func TestTheWindowRowShowsTabsForSeveralWindows(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	r.keys("ctrl+b", "C")
	windows, _ := r.bars()
	assert.Contains(t, windows, " 1  × ")
	assert.Contains(t, windows, " 2  × ")
	r.keys("ctrl+b", "P")
	info, _ := r.mux.Info(r.session)
	assert.True(t, info.Windows[0].Active)
}
