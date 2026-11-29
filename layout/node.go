// node.go holds a tree written out, so that it can be saved and read back.

package layout

import (
	"errors"
	"fmt"
	"github.com/wow-look-at-my/go-containers/set"
)

// Node is a tree written out: a pane, or a split of a pair of nodes and the share its first node takes.
type Node struct {
	ID    ID      `json:"id,omitempty"`
	Dir   Dir     `json:"dir,omitempty"`
	Ratio float64 `json:"ratio,omitempty"`
	A     *Node   `json:"a,omitempty"`
	B     *Node   `json:"b,omitempty"`
}

// Export writes the tree out.
func (t *Tree) Export() Node { return export(t.root) }

func export(n *node) Node {
	if n.isLeaf() {
		return Node{ID: n.id}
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
	seen := set.New[ID]()
	for _, id := range t.Panes() {
		if seen.Contains(id) {
			return nil, fmt.Errorf("a saved layout holds the pane %d twice", id)
		}
		seen.Add(id)
	}
	return t, nil
}

func imported(n Node, parent *node, relabel func(ID) ID) (*node, error) {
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
