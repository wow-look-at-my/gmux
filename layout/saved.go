// saved.go holds a tree written out, so that it can be saved and read back.

package layout

import (
	"errors"
	"fmt"

	"github.com/wow-look-at-my/go-containers/set"
)

// Node is a tree written out: a pane. This also covers a split of a pair of nodes and the share its first node
// takes. Otherwise, this also covers a set of tabs and the index of the one that shows.
type Node struct {
	ID    ID      `json:"id,omitempty"`
	Dir   Dir     `json:"dir,omitempty"`
	Ratio float64 `json:"ratio,omitempty"`
	A     *Node   `json:"a,omitempty"`
	B     *Node   `json:"b,omitempty"`
	Tabs  []Node  `json:"tabs,omitempty"`
	Shown int     `json:"shown,omitempty"`
}

// Export writes the tree out.
func (t *Tree) Export() Node { return export(t.root) }

func export(n *node) Node {
	switch {
	case n.isLeaf():
		return Node{ID: n.id}
	case n.isTabs():
		out := Node{Shown: n.shown}
		for _, kid := range n.kids {
			out.Tabs = append(out.Tabs, export(kid))
		}
		return out
	}
	a, b := export(n.a), export(n.b)
	return Node{Dir: n.dir, Ratio: n.ratio, A: &a, B: &b}
}

// Import reads a tree back. relabel gives each pane its ID in the new tree.
func Import(n Node, relabel func(ID) ID) (*Tree, error) {
	if relabel == nil {
		relabel = func(id ID) ID { return id }
	}
	root, err := imported(n, nil, relabel)
	if err != nil {
		return nil, err
	}
	t := &Tree{root: root}
	t.rename(root)
	seen := set.New[ID]()
	for _, id := range t.All() {
		if seen.Contains(id) {
			return nil, fmt.Errorf("a saved layout holds the pane %d twice", id)
		}
		seen.Add(id)
	}
	return t, nil
}

func imported(n Node, parent *node, relabel func(ID) ID) (*node, error) {
	if len(n.Tabs) > 0 {
		if len(n.Tabs) < 2 {
			return nil, errors.New("a saved layout has a set of one tab")
		}
		if n.Shown < 0 || n.Shown >= len(n.Tabs) {
			return nil, fmt.Errorf("a saved layout shows the tab %d of %d", n.Shown, len(n.Tabs))
		}
		s := &node{parent: parent, shown: n.Shown}
		for _, tab := range n.Tabs {
			kid, err := imported(tab, s, relabel)
			if err != nil {
				return nil, err
			}
			s.kids = append(s.kids, kid)
		}
		return s, nil
	}
	if n.A == nil && n.B == nil {
		return &node{parent: parent, id: relabel(n.ID)}, nil
	}
	if n.A == nil || n.B == nil {
		return nil, errors.New("a saved layout has a split with one side")
	}
	if n.Dir != Columns && n.Dir != Rows {
		return nil, errors.New("a saved layout has a split with no direction")
	}
	if !(n.Ratio > 0 && n.Ratio < 1) {
		return nil, fmt.Errorf("a saved layout has a split at %v", n.Ratio)
	}
	s := &node{parent: parent, dir: n.Dir, ratio: n.Ratio}
	var err error
	if s.a, err = imported(*n.A, s, relabel); err != nil {
		return nil, err
	}
	if s.b, err = imported(*n.B, s, relabel); err != nil {
		return nil, err
	}
	return s, nil
}
