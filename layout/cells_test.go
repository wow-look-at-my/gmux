package layout

import (
	"encoding/json"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// randCell cuts r into a random layout, as tmux writes one: a split never holds a split of its own direction.
func randCell(rng *rand.Rand, r Rect, parent Dir, top bool, next *ID) Cell {
	dirs := []Dir{Columns, Rows}
	rng.Shuffle(len(dirs), func(i, j int) { dirs[i], dirs[j] = dirs[j], dirs[i] })
	for _, dir := range dirs {
		if !top && dir == parent {
			continue
		}
		total := span(r, dir)
		most := (total + 1) / 2
		if most < 2 || rng.Intn(3) == 0 {
			continue
		}
		count := 2 + rng.Intn(min(most, 4)-1)
		sizes := make([]int, count)
		left := total - (count - 1)
		for i := range sizes {
			sizes[i] = 1
			left--
		}
		for left > 0 {
			sizes[rng.Intn(count)]++
			left--
		}
		c := Cell{X: r.X, Y: r.Y, W: r.W, H: r.H, Dir: dir}
		at := origin(r, dir)
		for _, size := range sizes {
			kid := Rect{at, r.Y, size, r.H}
			if dir == Rows {
				kid = Rect{r.X, at, r.W, size}
			}
			c.Kids = append(c.Kids, randCell(rng, kid, dir, false, next))
			at += size + 1
		}
		return c
	}
	*next++
	return Cell{X: r.X, Y: r.Y, W: r.W, H: r.H, ID: *next}
}

// leaves lists the panes of a layout with their rects.
func leaves(c Cell, out map[ID]Rect) map[ID]Rect {
	if len(c.Kids) == 0 {
		out[c.ID] = c.Rect()
		return out
	}
	for _, kid := range c.Kids {
		leaves(kid, out)
	}
	return out
}

func TestBuildPlacesEveryPaneWhereTheLayoutDoes(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for range 500 {
		area := Rect{0, 0, 1 + rng.Intn(120), 1 + rng.Intn(50)}
		var next ID
		c := randCell(rng, area, Columns, true, &next)
		tr, err := Build(c)
		require.NoError(t, err)
		want := leaves(c, map[ID]Rect{})
		frame := tr.Layout(area)
		require.Len(t, frame.Panes, len(want))
		for _, placed := range frame.Panes {
			assert.Equal(t, want[placed.ID], placed.Rect, "pane %d of %+v", placed.ID, c)
		}
		assert.Equal(t, c, tr.Cells(area), "the tree gives the layout back")
	}
}

func TestBuildReadsATmuxLayout(t *testing.T) {
	// The panes of a window split side by side, the right one split again in a stack.
	c := Cell{W: 100, H: 30, Dir: Columns, Kids: []Cell{
		{W: 50, H: 30, ID: 1},
		{X: 51, W: 49, H: 30, Dir: Rows, Kids: []Cell{
			{X: 51, W: 49, H: 14, ID: 2},
			{X: 51, Y: 15, W: 49, H: 15, ID: 3},
		}},
	}}
	tr, err := Build(c)
	require.NoError(t, err)
	assert.Equal(t, []ID{1, 2, 3}, tr.Panes())
	frame := tr.Layout(c.Rect())
	r, _ := frame.Pane(3)
	assert.Equal(t, Rect{51, 15, 49, 15}, r)
}

func TestBuildRefusesALayoutThatDoesNotTile(t *testing.T) {
	cases := map[string]Cell{
		"empty pane": {W: 0, H: 3, ID: 1},
		"one kid":    {W: 10, H: 3, Dir: Columns, Kids: []Cell{{W: 10, H: 3, ID: 1}}},
		"gap": {W: 10, H: 3, Dir: Columns, Kids: []Cell{
			{W: 4, H: 3, ID: 1}, {X: 6, W: 4, H: 3, ID: 2},
		}},
		"short": {W: 10, H: 3, Dir: Columns, Kids: []Cell{
			{W: 4, H: 3, ID: 1}, {X: 5, W: 4, H: 3, ID: 2},
		}},
		"height": {W: 10, H: 3, Dir: Columns, Kids: []Cell{
			{W: 4, H: 3, ID: 1}, {X: 5, W: 5, H: 2, ID: 2},
		}},
		"twice": {W: 10, H: 3, Dir: Columns, Kids: []Cell{
			{W: 4, H: 3, ID: 1}, {X: 5, W: 5, H: 3, ID: 1},
		}},
	}
	for name, c := range cases {
		_, err := Build(c)
		assert.Error(t, err, name)
	}
}

func TestCellsJoinsARunOfSplitsInOneDirection(t *testing.T) {
	tr := New(1)
	tr.Split(1, Columns, 2, false)
	tr.Split(1, Columns, 3, false)
	c := tr.Cells(Rect{W: 30, H: 5})
	require.Len(t, c.Kids, 3)
	assert.Equal(t, Columns, c.Dir)
	for _, kid := range c.Kids {
		assert.Empty(t, kid.Kids)
	}
}

func TestExportImportKeepsTheTree(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	for range 200 {
		tr := randTree(rng)
		data, err := json.Marshal(tr.Export())
		require.NoError(t, err)
		var n Node
		require.NoError(t, json.Unmarshal(data, &n))
		back, err := Import(n, nil)
		require.NoError(t, err)
		area := Rect{0, 0, 90, 40}
		assert.Equal(t, tr.Layout(area).Panes, back.Layout(area).Panes)
	}
}

func TestImportRelabelsPanes(t *testing.T) {
	tr := New(1)
	tr.Split(1, Rows, 2, false)
	back, err := Import(tr.Export(), func(id ID) ID { return id + 10 })
	require.NoError(t, err)
	assert.Equal(t, []ID{11, 12}, back.Panes())
}

func TestImportRefusesABrokenTree(t *testing.T) {
	leaf := &Node{ID: 1}
	other := &Node{ID: 2}
	cases := map[string]Node{
		"one side":  {Dir: Columns, Ratio: 0.5, A: leaf},
		"ratio":     {Dir: Columns, Ratio: 1, A: leaf, B: other},
		"direction": {Dir: 7, Ratio: 0.5, A: leaf, B: other},
		"twice":     {Dir: Columns, Ratio: 0.5, A: leaf, B: leaf},
	}
	for name, n := range cases {
		_, err := Import(n, nil)
		assert.Error(t, err, name)
	}
}
