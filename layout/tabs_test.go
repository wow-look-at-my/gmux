package layout

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tabbedTree is a tree whose sets of tabs keep one row.
func tabbedTree(first ID) *Tree {
	t := New(first)
	t.TabRows = 1
	return t
}

func TestATabGoesBehindTheOneThatShowsAndKeepsItsSize(t *testing.T) {
	tr := tabbedTree(1)
	require.True(t, tr.AddTab(1, 2, -1))
	assert.Equal(t, []ID{1}, tr.Panes(), "the tab that showed still shows")
	assert.Equal(t, []ID{1, 2}, tr.All())
	assert.True(t, tr.Hidden(2))
	assert.True(t, tr.Tabbed(1))

	f := tr.Layout(Rect{0, 0, 80, 24})
	require.Len(t, f.Bars, 1)
	assert.Equal(t, Bar{Rect: Rect{0, 0, 80, 1}, Tabs: []ID{1, 2}, Shown: 1}, f.Bars[0])
	assert.Equal(t, []Placed{{ID: 1, Rect: Rect{0, 1, 80, 23}}}, f.Panes, "the pane is under the row of its tabs")
	assert.Equal(t, []Placed{{ID: 2, Rect: Rect{0, 1, 80, 23}}}, f.Behind)

	require.True(t, tr.Show(2))
	assert.Equal(t, []ID{2}, tr.Panes())
	require.True(t, tr.Remove(2))
	assert.False(t, tr.Tabbed(1), "one tab left is no set of tabs")
	assert.Empty(t, tr.Layout(Rect{0, 0, 80, 24}).Bars)
}

func TestASplitOfATabStaysInsideTheTab(t *testing.T) {
	tr := tabbedTree(1)
	tr.AddTab(1, 2, -1)
	require.True(t, tr.Split(1, Columns, 3, false))
	f := tr.Layout(Rect{0, 0, 81, 24})
	require.Len(t, f.Bars, 1)
	assert.Equal(t, Rect{0, 0, 81, 1}, f.Bars[0].Rect, "the row of tabs is over both halves")
	require.Len(t, f.Bars[0].Tabs, 2)
	assert.True(t, Group(f.Bars[0].Tabs[0]), "the tab that was split holds both panes")
	r, _ := f.Pane(3)
	assert.Equal(t, Rect{41, 1, 40, 23}, r)
	require.True(t, tr.Show(2))
	assert.Equal(t, []ID{2}, tr.Panes(), "the other tab hides both halves")

	// A tab dragged to a side of another tab of its row leaves the row, and goes beside all of it.
	require.True(t, tr.MoveSplit(2, f.Bars[0].Tabs[0], Rows, false))
	f = tr.Layout(Rect{0, 0, 81, 25})
	assert.Empty(t, f.Bars, "one tab was left, so there is no row")
	assert.Equal(t, []ID{1, 3, 2}, tr.Panes())
	r, _ = f.Pane(2)
	assert.Equal(t, Rect{0, 13, 81, 12}, r)
}

func TestTabsNestInTabs(t *testing.T) {
	// A second tree with a split and tabs of its own becomes one tab of the first.
	inner := tabbedTree(10)
	inner.Split(10, Columns, 11, false)
	inner.AddTab(11, 12, -1)

	tr := tabbedTree(1)
	group, ok := tr.GraftTab(1, inner, -1)
	require.True(t, ok)
	assert.True(t, Group(group), "a tab that holds more than a pane has a group id")
	assert.True(t, tr.Nested())
	assert.Equal(t, []ID{1, 10, 11, 12}, tr.All())
	tabs, shown := tr.Tabs(1)
	assert.Equal(t, []ID{1, group}, tabs)
	assert.Equal(t, ID(1), shown)
	assert.Equal(t, []ID{10, 11, 12}, tr.Under(group))
	assert.Equal(t, ID(10), tr.Face(group))
	assert.Equal(t, group, tr.Tab(10), "the nearest tab over a pane of a group")
	assert.Equal(t, ID(12), tr.Tab(12), "a pane that is a tab of the rows inside the group")

	require.True(t, tr.Show(12))
	assert.Equal(t, []ID{10, 12}, tr.Panes(), "the outer tab and the inner tab both show")
	f := tr.Layout(Rect{0, 0, 81, 24})
	require.Len(t, f.Bars, 2)
	assert.Equal(t, Rect{0, 0, 81, 1}, f.Bars[0].Rect)
	assert.Equal(t, Rect{41, 1, 40, 1}, f.Bars[1].Rect, "the inner row is under the outer one")
	r, _ := f.Pane(12)
	assert.Equal(t, Rect{41, 2, 40, 22}, r)
	r, _ = f.Pane(1)
	assert.Equal(t, Rect{0, 1, 81, 23}, r, "the pane behind the outer tab has its size")

	// The focus moves across the split under the rows of tabs.
	next, ok := tr.Neighbor(12, Left, Rect{0, 0, 81, 24})
	require.True(t, ok)
	assert.Equal(t, ID(10), next)

	// A third level, and the tree written out comes back the same.
	deep := tabbedTree(20)
	deep.AddTab(20, 21, -1)
	_, ok = tr.GraftTab(12, deep, -1)
	require.True(t, ok)
	tr.Show(21)
	assert.Len(t, tr.Layout(Rect{0, 0, 81, 24}).Bars, 3)
	back, err := Import(tr.Export(), nil)
	require.NoError(t, err)
	back.TabRows = 1
	assert.Equal(t, tr.Layout(Rect{0, 0, 81, 24}).Panes, back.Layout(Rect{0, 0, 81, 24}).Panes)
	assert.Equal(t, tr.All(), back.All())
	assert.Len(t, back.Layout(Rect{0, 0, 81, 24}).Bars, 3)

	// A group moves whole, never into itself, and leaves as a tree of its own.
	assert.False(t, tr.MoveTab(group, 12, -1))
	require.True(t, tr.MoveTab(group, 1, 0))
	tabs, _ = tr.Tabs(1)
	assert.Equal(t, []ID{group, 1}, tabs)
	out, ok := tr.Prune(group)
	require.True(t, ok)
	assert.Equal(t, []ID{1}, tr.All())
	assert.False(t, tr.Nested())
	assert.Equal(t, []ID{10, 11, 12, 20, 21}, out.All())
}

func TestATabMovesAlongItsRowAndToASideOfItself(t *testing.T) {
	tr := tabbedTree(1)
	tr.AddTab(1, 2, -1)
	tr.AddTab(1, 3, -1)
	require.True(t, tr.MoveTab(3, 1, 0))
	tabs, shown := tr.Tabs(1)
	assert.Equal(t, []ID{3, 1, 2}, tabs)
	assert.Equal(t, ID(1), shown, "the tab that shows stays")

	require.True(t, tr.MoveSplit(1, 1, Columns, false), "a tab leaves for the side of the tabs it was one of")
	assert.Equal(t, []ID{3, 1}, tr.Panes())
	assert.False(t, tr.MoveSplit(1, 1, Rows, false), "a pane that is no tab has no side of itself to go to")
}
