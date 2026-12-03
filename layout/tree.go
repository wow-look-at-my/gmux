// tree.go holds the layout tree and its structural edits. A node is a pane,
// a split of a pair of nodes, or a set of tabs: several nodes in one place,
// of which shows. Any node can be a tab, so tabs nest to any depth.

package layout

import "slices"

// node is a leaf when it has no children. A split has a and b. A set of tabs has kids.
type node struct {
	parent *node
	// id is a leaf's pane.
	id    ID
	dir   Dir
	ratio float64
	a, b  *node
	// kids are the tabs of a set of tabs, and shown is the one on screen.
	kids  []*node
	shown int
}

func (n *node) isLeaf() bool { return n.a == nil && n.kids == nil }

func (n *node) isTabs() bool { return n.kids != nil }

// children are the nodes right under n.
func (n *node) children() []*node {
	switch {
	case n.isTabs():
		return n.kids
	case n.isLeaf():
		return nil
	}
	return []*node{n.a, n.b}
}

// leaves are the panes under n, those behind a tab too.
func (n *node) leaves(out []ID) []ID {
	if n.isLeaf() {
		return append(out, n.id)
	}
	for _, kid := range n.children() {
		out = kid.leaves(out)
	}
	return out
}

// visible are the panes under n that are on screen.
func (n *node) visible(out []ID) []ID {
	switch {
	case n.isLeaf():
		return append(out, n.id)
	case n.isTabs():
		return n.kids[n.shown].visible(out)
	}
	return n.b.visible(n.a.visible(out))
}

// find is the node with an id: a pane's leaf, or a group.
func (n *node) find(id ID) *node {
	if n.id == id && (n.isLeaf() || id < 0) {
		return n
	}
	for _, kid := range n.children() {
		if f := kid.find(id); f != nil {
			return f
		}
	}
	return nil
}

// holds reports whether other is n or under it.
func (n *node) holds(other *node) bool {
	for c := other; c != nil; c = c.parent {
		if c == n {
			return true
		}
	}
	return false
}

func (n *node) clone(parent *node) *node {
	c := &node{parent: parent, id: n.id, dir: n.dir, ratio: n.ratio, shown: n.shown}
	if n.a != nil {
		c.a = n.a.clone(c)
		c.b = n.b.clone(c)
	}
	for _, kid := range n.kids {
		c.kids = append(c.kids, kid.clone(c))
	}
	return c
}

// Tree is the layout of one window. It always holds at least one pane.
type Tree struct {
	root *node
	// gen changes on every structural edit, which voids older Refs.
	gen uint64
	// TabRows is the rows a set of tabs keeps over its place for the row of its tabs.
	TabRows int
	// groups counts the group ids given out.
	groups ID
}

// New returns a tree of the pane first.
func New(first ID) *Tree {
	return &Tree{root: &node{id: first}}
}

// Len returns the number of panes on screen.
func (t *Tree) Len() int { return len(t.Panes()) }

// Panes returns the panes on screen in tree order: depth first, first child first.
func (t *Tree) Panes() []ID { return t.root.visible(nil) }

// All returns every pane, those behind a tab too, in tree order.
func (t *Tree) All() []ID { return t.root.leaves(nil) }

// Has reports whether the pane or the group id is in the tree.
func (t *Tree) Has(id ID) bool { return t.root.find(id) != nil }

// Nested reports whether a tab of the tree holds more than a pane.
func (t *Tree) Nested() bool {
	var nested func(n *node) bool
	nested = func(n *node) bool {
		if n.id < 0 {
			return true
		}
		return slices.ContainsFunc(n.children(), nested)
	}
	return nested(t.root)
}

// Group reports whether an id names a tab that holds more than a pane.
func Group(id ID) bool { return id < 0 }

// name gives a node the id its place calls for: a group id. This happens while it is one tab of several and no
// pane, and none otherwise. A leaf keeps its pane.
func (t *Tree) name(n *node) {
	if n == nil || n.isLeaf() {
		return
	}
	if n.parent != nil && n.parent.isTabs() {
		if n.id == 0 {
			t.groups--
			n.id = t.groups
		}
		return
	}
	n.id = 0
}

// replace puts n where old was.
func (t *Tree) replace(old, n *node) {
	p := old.parent
	n.parent = p
	switch {
	case p == nil:
		t.root = n
	case p.isTabs():
		for i, kid := range p.kids {
			if kid == old {
				p.kids[i] = n
			}
		}
	case p.a == old:
		p.a = n
	default:
		p.b = n
	}
	t.name(n)
}

// splitAt puts a split where target is, which holds target and n. n comes second unless before is true.
func (t *Tree) splitAt(target *node, dir Dir, n *node, before bool) {
	s := &node{dir: dir, ratio: 0.5}
	t.replace(target, s)
	target.parent, n.parent = s, s
	if before {
		s.a, s.b = n, target
	} else {
		s.a, s.b = target, n
	}
	t.name(s)
	t.name(target)
	t.name(n)
	t.gen++
}

// tabAt puts n among the tabs that target is one of, at an index, or at the end for a negative one. A target that
// is no tab yet becomes the first of a new set of tabs.
func (t *Tree) tabAt(target, n *node, index int) {
	p := target.parent
	if p == nil || !p.isTabs() {
		tabs := &node{kids: []*node{}}
		t.replace(target, tabs)
		target.parent = tabs
		tabs.kids = append(tabs.kids, target)
		p = tabs
		t.name(tabs)
		t.name(target)
	}
	if index < 0 || index > len(p.kids) {
		index = len(p.kids)
	}
	shown := p.kids[p.shown]
	kids := append([]*node{}, p.kids[:index]...)
	kids = append(kids, n)
	p.kids = append(kids, p.kids[index:]...)
	n.parent = p
	for i, kid := range p.kids {
		if kid == shown {
			p.shown = i
		}
	}
	t.name(n)
	t.gen++
}

// detach takes a node out of the tree. Its sibling takes the place of a split, and a set of tabs with one tab left
// gives its place to that tab. The root cannot leave.
func (t *Tree) detach(n *node) bool {
	p := n.parent
	if p == nil {
		return false
	}
	if p.isTabs() {
		at := 0
		for i, kid := range p.kids {
			if kid == n {
				at = i
			}
		}
		kids := append([]*node{}, p.kids[:at]...)
		p.kids = append(kids, p.kids[at+1:]...)
		switch {
		case p.shown == at:
			// The tab beside a shown tab that leaves shows: the one before it, or the next for the first.
			p.shown = max(0, at-1)
		case p.shown > at:
			p.shown--
		}
		if len(p.kids) == 1 {
			only := p.kids[0]
			p.kids = nil
			t.replace(p, only)
		}
	} else {
		sib := p.a
		if sib == n {
			sib = p.b
		}
		p.a, p.b = nil, nil
		t.replace(p, sib)
	}
	n.parent = nil
	t.gen++
	return true
}

// AddTab makes a new pane a tab beside target, at an index among the tabs, or
// at the end for a negative one. A target that is no tab yet becomes the
// first of a new set of tabs.
func (t *Tree) AddTab(target, added ID, index int) bool {
	at := t.root.find(target)
	if at == nil || t.Has(added) {
		return false
	}
	t.tabAt(at, &node{id: added}, index)
	return true
}

// Remove deletes a pane or a group. The last pane cannot be removed.
func (t *Tree) Remove(id ID) bool {
	n := t.root.find(id)
	return n != nil && t.detach(n)
}

// MoveTab moves a pane or a group to the tabs that target is one of. That MoveTab is at an index, or at the
// end for a negative one. Among its own tabs it only changes place. A node does not move into itself.
func (t *Tree) MoveTab(id, target ID, index int) bool {
	n, at := t.root.find(id), t.root.find(target)
	if n == nil || at == nil || (n != at && n.holds(at)) {
		return false
	}
	if p := n.parent; p != nil && p.isTabs() && (at == n || at.parent == p) {
		shown := p.kids[p.shown]
		kids := make([]*node, 0, len(p.kids))
		for _, kid := range p.kids {
			if kid != n {
				kids = append(kids, kid)
			}
		}
		if index < 0 || index > len(kids) {
			index = len(kids)
		}
		moved := append([]*node{}, kids[:index]...)
		moved = append(moved, n)
		p.kids = append(moved, kids[index:]...)
		for i, kid := range p.kids {
			if kid == shown {
				p.shown = i
			}
		}
		t.gen++
		return true
	}
	if n == at || !t.detach(n) {
		return false
	}
	t.tabAt(at, n, index)
	return true
}

// take gives the whole of another tree to this as a node, and leaves the
// other empty. A group of the other tree gets an id of this tree once it has
// its place here.
func (t *Tree) take(o *Tree) *node {
	n := o.root
	o.root = nil
	var clear func(n *node)
	clear = func(n *node) {
		if !n.isLeaf() {
			n.id = 0
		}
		for _, kid := range n.children() {
			clear(kid)
		}
	}
	clear(n)
	return n
}

// rename gives every group under n an id of this tree.
func (t *Tree) rename(n *node) {
	t.name(n)
	for _, kid := range n.children() {
		t.rename(kid)
	}
}

// GraftTab puts the whole of another tree among the tabs that target is one of, as one tab. The other tree is
// empty after it. It returns the id of the new tab: a pane's, or a group's.
func (t *Tree) GraftTab(target ID, o *Tree, index int) (ID, bool) {
	at := t.root.find(target)
	if at == nil || o == nil || o.root == nil || o == t {
		return 0, false
	}
	n := t.take(o)
	t.tabAt(at, n, index)
	t.rename(n)
	return n.id, true
}

// Split puts a split where target is, which holds target and a new pane added. added comes second unless before is
// true. The split of a pane that is one tab of several is inside that tab: the pane divides, and its tab holds
// both halves.
func (t *Tree) Split(target ID, dir Dir, added ID, before bool) bool {
	at := t.root.find(target)
	if at == nil || t.Has(added) {
		return false
	}
	t.splitAt(at, dir, &node{id: added}, before)
	return true
}

// MoveSplit moves a pane or a group to a side of target, as half of a new split there. A tab moved to a side of
// itself, or of another tab of its own row, leaves the row and goes beside all of it. On any other target it goes
// inside the place of that target.
func (t *Tree) MoveSplit(id, target ID, dir Dir, before bool) bool {
	n, at := t.root.find(id), t.root.find(target)
	if n == nil || at == nil || (n != at && n.holds(at)) {
		return false
	}
	if row := n.parent; row != nil && row.isTabs() && (at == n || at.parent == row) {
		rest := row.kids[0]
		if rest == n {
			rest = row.kids[1]
		}
		t.detach(n)
		// A row with one tab left gave its place to that tab.
		if rest.parent == row {
			rest = row
		}
		t.splitAt(rest, dir, n, before)
		return true
	}
	if n == at || !t.detach(n) {
		return false
	}
	t.splitAt(at, dir, n, before)
	return true
}

// GraftSplit puts the whole of another tree on a side of target, as half of a new split there.
func (t *Tree) GraftSplit(target ID, dir Dir, o *Tree, before bool) bool {
	at := t.root.find(target)
	if at == nil || o == nil || o.root == nil || o == t {
		return false
	}
	n := t.take(o)
	t.splitAt(at, dir, n, before)
	t.rename(n)
	return true
}

// Prune takes a pane or a group out of the tree and returns it as a tree of its own.
func (t *Tree) Prune(id ID) (*Tree, bool) {
	n := t.root.find(id)
	if n == nil || !t.detach(n) {
		return nil, false
	}
	o := &Tree{root: n, TabRows: t.TabRows, groups: t.groups}
	o.name(n)
	return o, true
}

// Rename gives the leaf old the id renamed. The place and its share stay.
func (t *Tree) Rename(old, renamed ID) bool {
	leaf := t.root.find(old)
	if leaf == nil || !leaf.isLeaf() || (old != renamed && t.Has(renamed)) {
		return false
	}
	leaf.id = renamed
	return true
}

// Swap exchanges the positions of the panes a and b.
func (t *Tree) Swap(a, b ID) bool {
	na, nb := t.root.find(a), t.root.find(b)
	if na == nil || nb == nil || !na.isLeaf() || !nb.isLeaf() {
		return false
	}
	na.id, nb.id = nb.id, na.id
	return true
}

// Show brings a pane or a group on screen: every set of tabs over it shows the tab that holds it.
func (t *Tree) Show(id ID) bool {
	n := t.root.find(id)
	if n == nil {
		return false
	}
	for c := n; c.parent != nil; c = c.parent {
		if p := c.parent; p.isTabs() {
			for i, kid := range p.kids {
				if kid == c {
					p.shown = i
				}
			}
		}
	}
	return true
}

// Hidden reports whether a pane or a group is behind another tab, at any depth.
func (t *Tree) Hidden(id ID) bool {
	n := t.root.find(id)
	if n == nil {
		return false
	}
	for c := n; c.parent != nil; c = c.parent {
		if p := c.parent; p.isTabs() && p.kids[p.shown] != c {
			return true
		}
	}
	return false
}

// Tabs are the tabs that a pane or a group is one of, in order, and the one that shows. A node that is no tab is
// alone: the list holds it, and it shows.
func (t *Tree) Tabs(id ID) (tabs []ID, shown ID) {
	n := t.root.find(id)
	if n == nil || n.parent == nil || !n.parent.isTabs() {
		return []ID{id}, id
	}
	p := n.parent
	for _, kid := range p.kids {
		tabs = append(tabs, kid.id)
	}
	return tabs, p.kids[p.shown].id
}

// Tabbed reports whether a pane or a group is one tab of several.
func (t *Tree) Tabbed(id ID) bool {
	n := t.root.find(id)
	return n != nil && n.parent != nil && n.parent.isTabs()
}

// Under are the panes under a pane or a group: the pane itself, or every pane of the group.
func (t *Tree) Under(id ID) []ID {
	n := t.root.find(id)
	if n == nil {
		return nil
	}
	return n.leaves(nil)
}

// Face is the pane that stands for a pane or a group on its tab: the first pane of it that its own tabs show.
func (t *Tree) Face(id ID) ID {
	n := t.root.find(id)
	if n == nil {
		return 0
	}
	return n.visible(nil)[0]
}

// Tab is the tab that holds a pane, among the nearest set of tabs over it: the pane itself, or a group. It is
// zero for a pane under no tabs.
func (t *Tree) Tab(id ID) ID {
	n := t.root.find(id)
	if n == nil {
		return 0
	}
	for c := n; c.parent != nil; c = c.parent {
		if c.parent.isTabs() {
			return c.id
		}
	}
	return 0
}

// weight counts the leaves reachable from n through splits of direction d.
func weight(n *node, d Dir) int {
	if n.isLeaf() || n.isTabs() || n.dir != d {
		return 1
	}
	return weight(n.a, d) + weight(n.b, d)
}

func equalize(n *node) {
	if n.isLeaf() {
		return
	}
	if !n.isTabs() {
		wa, wb := weight(n.a, n.dir), weight(n.b, n.dir)
		n.ratio = float64(wa) / float64(wa+wb)
	}
	for _, kid := range n.children() {
		equalize(kid)
	}
}

// Equalize gives every pane under a run of same-direction splits equal space.
func (t *Tree) Equalize() { equalize(t.root) }

// Next returns the pane step positions after id among the panes on screen, with wrap-around. An id that is not on
// screen gives the first pane.
func (t *Tree) Next(id ID, step int) ID {
	ids := t.Panes()
	n := len(ids)
	for i, v := range ids {
		if v == id {
			return ids[((i+step%n)%n+n)%n]
		}
	}
	return ids[0]
}

// Clone returns a deep copy. Refs of t name nothing in the copy.
func (t *Tree) Clone() *Tree {
	return &Tree{root: t.root.clone(nil), gen: t.gen, TabRows: t.TabRows, groups: t.groups}
}
