// cells.go holds layouts written in cells, the form tmux uses, and the trees built from them.

package layout

import (
	"errors"
	"fmt"
	"github.com/wow-look-at-my/go-containers/set"
)

// Cell is a layout in cells, as tmux writes it: a pane, or a split of several cells side by side or stacked. A
// divider cell lies between each pair.
type Cell struct {
	X, Y, W, H int
	// ID is a pane's. A split has none.
	ID ID
	// Dir is a split's.
	Dir  Dir
	Kids []Cell
}

// Rect is where the cell lies.
func (c Cell) Rect() Rect { return Rect{c.X, c.Y, c.W, c.H} }

// Build returns the tree of a layout. Laid out in the cell's rect, the tree puts every pane exactly where the
// layout does.
func Build(c Cell) (*Tree, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	t := &Tree{root: build(c, nil)}
	seen := set.New[ID]()
	for _, id := range t.Panes() {
		if seen.Contains(id) {
			return nil, fmt.Errorf("a layout holds the pane %d twice", id)
		}
		seen.Add(id)
	}
	return t, nil
}

func build(c Cell, parent *node) *node {
	if len(c.Kids) == 0 {
		return &node{parent: parent, id: c.ID}
	}
	return chain(c.Dir, c.Kids, parent)
}

// chain nests a list of cells to the right: the first cell, then a split of the rest. Each ratio is the first
// child's cells over the cells its split shares out, so the layout comes back to the cell.
func chain(dir Dir, kids []Cell, parent *node) *node {
	if len(kids) == 1 {
		return build(kids[0], parent)
	}
	total := len(kids) - 1
	for _, kid := range kids {
		total += span(kid.Rect(), dir)
	}
	first := span(kids[0].Rect(), dir)
	n := &node{parent: parent, dir: dir, ratio: float64(first) / float64(total-1)}
	n.a = build(kids[0], n)
	n.b = chain(dir, kids[1:], n)
	return n
}

// check reports a layout whose cells do not tile their split.
func (c Cell) check() error {
	if len(c.Kids) == 0 {
		if c.W < 1 || c.H < 1 {
			return fmt.Errorf("a layout has a pane of %dx%d", c.W, c.H)
		}
		return nil
	}
	if len(c.Kids) < 2 {
		return errors.New("a layout has a split of one cell")
	}
	if c.Dir != Columns && c.Dir != Rows {
		return errors.New("a layout has a split with no direction")
	}
	other := Rows
	if c.Dir == Rows {
		other = Columns
	}
	at := origin(c.Rect(), c.Dir)
	for _, kid := range c.Kids {
		if origin(kid.Rect(), c.Dir) != at || cross(kid.Rect(), c.Dir) != cross(c.Rect(), c.Dir) ||
			origin(kid.Rect(), other) != origin(c.Rect(), other) {
			return fmt.Errorf("a layout has a cell at %d,%d that does not tile its split", kid.X, kid.Y)
		}
		if err := kid.check(); err != nil {
			return err
		}
		at += span(kid.Rect(), c.Dir) + 1
	}
	if at-1 != origin(c.Rect(), c.Dir)+span(c.Rect(), c.Dir) {
		return fmt.Errorf("a layout's cells do not fill their split at %d,%d", c.X, c.Y)
	}
	return nil
}

// Cells returns the tree as a layout in area. A run of splits in one direction becomes one split of many cells.
func (t *Tree) Cells(area Rect) Cell { return t.root.cells(area) }

func (n *node) cells(r Rect) Cell {
	if n.isLeaf() {
		return Cell{X: r.X, Y: r.Y, W: r.W, H: r.H, ID: n.id}
	}
	if n.isTabs() {
		// A layout in cells has no tabs: the tab that shows stands for the place, row of tabs and all.
		return n.kids[n.shown].cells(r)
	}
	a, _, b, _, _ := n.parts(r)
	c := Cell{X: r.X, Y: r.Y, W: r.W, H: r.H, Dir: n.dir}
	for _, kid := range []Cell{n.a.cells(a), n.b.cells(b)} {
		if len(kid.Kids) > 0 && kid.Dir == n.dir {
			c.Kids = append(c.Kids, kid.Kids...)
			continue
		}
		c.Kids = append(c.Kids, kid)
	}
	return c
}
