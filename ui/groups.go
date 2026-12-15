// groups.go holds the group row: the first row of the screen, with a cell for each session. The window row under it
// has the windows of the session on screen.

package ui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/input"
)

// The ids of the group row's own cells.
const (
	idSession   = "session"
	groupPrefix = "group-"
	idNewGroup  = "new-group"
	idMoreGroup = "groups-more"
)

// groups is the group row's cells, cut to the room the row has: a cell for each session, and the cell that makes
// one. The sessions with no room stand behind one cell that opens the list of them all.
func (c *Client) groups(room int) []chip {
	all := []chip{}
	here := 0
	held, target := c.holdsTab(), c.dropGroup()
	// A held session cell: the cell lights, and so does the place it takes when the button comes up.
	moving, slot := c.heldGroup(), -1
	if moving != 0 {
		if at, ok := c.groupSlot(c.drag.x); ok {
			slot = at
		}
	}
	sessions := c.mux.List()
	for _, info := range sessions {
		// No tab leaves a session that keeps its panes.
		held = held && (info.ID != c.session.ID || !info.Held)
	}
	shown, hosts := c.shownHost(), set.New[string]()
	for i, info := range sessions {
<<<<<<< HEAD
		label, tip := sessionLabel(info)
		mark := sessionMark(info)
		if mark != "" {
			label += " " + mark
=======
		// The sessions of a host have one cell, at the place of the first. This machine is a host like any other.
		if hosts.Contains(info.Host) {
			continue
		}
		hosts.Add(info.Host)
		label, on := hostName(info.Host), info.Host == shown
		tip := "The sessions of " + label + ". Click for the list of sessions"
		of := c.onHostOf(info.Host)
		to, asks := c.lastShown(info.Host, of), needNone
		// The cell of a host asks for the most that a session of the host asks for.
		for _, other := range of {
			asks = max(asks, sessionNeed(other))
>>>>>>> bc5755ff5add9222ab59c02ded5a0fbfc2f5b38d
		}
		cell := chip{id: idSession, action: "sessions", label: label, look: "chip.session", tip: tip}
		if !on {
			id := strconv.Itoa(info.ID)
			cell.id, cell.action = groupPrefix+id, "switch-session:"+strconv.Itoa(to)
			cell.look = c.look(cell.id, "chip.group")
			if mark != "" {
				cell.look = c.look(cell.id, "chip.group.waits")
			}
			// A held tab can go to any other session. Its cell says so, and the one the tab is over says it louder.
			switch {
			case !held || info.Held:
			case target != nil && target.ID == to:
				cell.look = "chip.group.drop"
			default:
				cell.look = "chip.group.target"
			}
			cell.tip = "The sessions of " + label + ". Click to show them. Drop a tab here to move it there. Drag the cell along the row to move it"
			if cell.look == c.look(cell.id, "chip.group") {
				cell = asking(cell, asks)
			}
		} else {
			here = len(all)
			cell.tip += ". Drag the cell along the row to move it"
		}
		switch {
		case moving == 0:
		case info.ID == moving:
			cell.look = "chip.group.held"
		case i == slot:
			cell.look = "chip.group.target"
		}
		all = append(all, cell)
	}
	plus := chip{id: idNewGroup, action: "new-session", label: "+", tip: "New session"}
	plus.look = c.look(plus.id, "chip")
	more := func(hidden int) chip {
		return chip{
			id: idMoreGroup, action: "sessions", label: "+" + strconv.Itoa(hidden) + " …", look: c.look(idMoreGroup, "chip.group"),
			tip: "The sessions with no room on the row. Click for the list",
		}
	}
	return append(fitChips(all, here, room-plus.width(), more), plus)
}

// holdsTab reports whether the pointer holds a tab, a window's or a pane's, and has moved it.
func (c *Client) holdsTab() bool {
	return (c.drag.kind == dragTab || c.drag.kind == dragPaneTab) && c.drag.moved
}

// dropGroup is the session a held tab is over on the group row, where it goes
// when the button comes up.
func (c *Client) dropGroup() *mux.Session {
	if !c.holdsTab() || c.drag.y >= 0 {
		return nil
	}
	to := c.groupAt(c.drag.x, c.drag.y+c.top())
	if to == nil {
		return nil
	}
	// A session that keeps its panes takes none.
	if info, ok := c.mux.Info(to); !ok || info.Held {
		return nil
	}
	return to
}

// groupCell is the session an element of the group row stands for: the one on screen for its own cell, and another
// for its cell. It is nil for any other element.
func (c *Client) groupCell(id string) *mux.Session {
	if id == idSession {
		return c.session
	}
	rest, ok := strings.CutPrefix(id, groupPrefix)
	if !ok {
		return nil
	}
	return c.sessionByID(number(rest))
}

// heldGroup is the id of the session whose cell the pointer holds and has moved, or zero.
func (c *Client) heldGroup() int {
	if c.drag.kind != dragGroup || !c.drag.moved {
		return 0
	}
	return c.drag.index
}

// groupSlot is the place on the group row a held cell takes when the button comes up at a column. This covers the
// place of the cell nearest that column. It reports false when the row shows no cell of a session.
func (c *Client) groupSlot(x int) (int, bool) {
	best, bestGap, found := 0, 0, false
	for _, target := range c.view.UI().Targets() {
		s := c.groupCell(target.ID)
		if s == nil {
			continue
		}
		gap := 0
		switch r := target.Rect; {
		case x < r.X:
			gap = r.X - x
		case x >= r.X+r.W:
			gap = x - (r.X + r.W - 1)
		}
		if found && gap >= bestGap {
			continue
		}
		// The cell of a host stands at the place of the host's first session.
		lead := c.lead(s).ID
		for i, info := range c.mux.List() {
			if info.ID == lead {
				best, bestGap, found = i, gap, true
			}
		}
	}
	return best, found
}

// movingGroup moves a held session cell along the group row. The event's row counts from the top of the window
// area, so the group row is -c.top(). The cell the held one would take is lit while it is held.
func (c *Client) movingGroup(p *tml.Program, event tml.Mouse) bool {
	d := &c.drag
	d.x, d.y = event.X, event.Y
	if event.X-d.startX >= tabDragStart || d.startX-event.X >= tabDragStart || event.Y != -c.top() {
		d.moved = true
	}
	if event.Action != input.Release {
		if d.moved {
			p.Send(frameMsg{})
		}
		return d.moved
	}
	moved, id := d.moved, d.index
	c.drag = drag{}
	if !moved {
		// The press was a click, and the ring reports it.
		return false
	}
	s := c.sessionByID(id)
	if to, ok := c.groupSlot(event.X); ok && s != nil {
		c.moveGroup(s, to)
	}
	return true
}

// moveGroup moves the cell of a session to a place of the group row. The sessions of a host have one cell, so they
// all go, in their order.
func (c *Client) moveGroup(s *mux.Session, to int) {
	info, ok := c.mux.Info(s)
	if !ok {
		c.mux.MoveSession(s, to)
		return
	}
	for k, member := range c.onHostOf(info.Host) {
		all := c.mux.List()
		at := slices.IndexFunc(all, func(other mux.SessionInfo) bool { return other.ID == member.ID })
		place := to
		if at > to {
			// A session that comes from the right goes after the ones that went before it.
			place = min(to+k, len(all)-1)
		}
		if m := c.sessionByID(member.ID); m != nil {
			c.mux.MoveSession(m, place)
		}
	}
}

// stepHost moves the cell of the host of a session some cells along the group row. It stops at the ends.
func (c *Client) stepHost(s *mux.Session, step int) {
	if s == nil {
		return
	}
	lead := c.lead(s).ID
	// cells is the place in the list of the session each cell of the row stands at.
	var cells []int
	at, hosts := -1, set.New[string]()
	for i, info := range c.mux.List() {
		if hosts.Contains(info.Host) {
			continue
		}
		hosts.Add(info.Host)
		if info.ID == lead {
			at = len(cells)
		}
		cells = append(cells, i)
	}
	if at >= 0 {
		c.moveGroup(s, cells[max(0, min(len(cells)-1, at+step))])
	}
}

// stepSession moves a session some places among the sessions of its host, which is some tabs along the session
// row. It stops at the ends.
func (c *Client) stepSession(s *mux.Session, step int) {
	info, ok := c.mux.Info(s)
	if !ok {
		return
	}
	on := c.onHostOf(info.Host)
	at := slices.IndexFunc(on, func(other mux.SessionInfo) bool { return other.ID == info.ID })
	to := max(0, min(len(on)-1, at+step))
	if at < 0 || to == at {
		return
	}
	place := slices.IndexFunc(c.mux.List(), func(other mux.SessionInfo) bool { return other.ID == on[to].ID })
	c.mux.MoveSession(s, place)
}

// groupAt is the session a held tab goes to from a cell of the screen, or nil. A tab of the session row names its
// session. The cell of a host names the session of the host that this client showed last.
func (c *Client) groupAt(x, y int) *mux.Session {
	over := c.hit(x, y)
	if s := c.hostTab(over); s != nil {
		return s
	}
	rest, ok := strings.CutPrefix(over, groupPrefix)
	if !ok {
		return nil
	}
	info, ok := c.mux.Info(c.sessionByID(number(rest)))
	if !ok {
		return nil
	}
	return c.sessionByID(c.lastShown(info.Host, c.onHostOf(info.Host)))
}

// onWindowRow reports whether an element is a cell of the window row that the wheel turns the windows over.
func onWindowRow(id string) bool {
	return id == idMore || id == "bar-windows" || strings.HasPrefix(id, tabPrefix) || strings.HasPrefix(id, closePrefix)
}

// onGroupRow reports whether an element is a cell of the group row that the wheel turns the sessions over.
func onGroupRow(id string) bool {
	return id == idSession || id == idMoreGroup || id == "bar-groups" || strings.HasPrefix(id, groupPrefix) ||
		id == idHostRow || id == idHostMore || strings.HasPrefix(id, hostTabPrefix)
}

// stepGroup shows the session step places along the group row. It goes round the ends.
func (c *Client) stepGroup(step int) {
	all := c.mux.List()
	for i, info := range all {
		if info.ID == c.session.ID {
			next := all[((i+step)%len(all)+len(all))%len(all)]
			if s := c.sessionByID(next.ID); s != nil && s != c.session {
				c.show(s)
			}
			return
		}
	}
}
