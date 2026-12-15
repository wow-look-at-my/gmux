// groups.go holds the group row: the first row of the screen, with a cell for each session. The window row under it
// has the windows of the session on screen.

package ui

import (
	"strconv"
	"strings"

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
	for i, info := range sessions {
		label, tip := sessionLabel(info)
		mark := sessionMark(info)
		if mark != "" {
			label += " " + mark
		}
		cell := chip{id: idSession, action: "sessions", label: label, look: "chip.session", tip: tip}
		if info.ID != c.session.ID {
			id := strconv.Itoa(info.ID)
			cell.id, cell.action = groupPrefix+id, "switch-session:"+id
			cell.look = c.look(cell.id, "chip.group")
			if mark != "" {
				cell.look = c.look(cell.id, "chip.group.waits")
			}
			// A held tab can go to any other session. Its cell says so, and the one the tab is over says it louder.
			switch {
			case !held || info.Held:
			case target != nil && target.ID == info.ID:
				cell.look = "chip.group.drop"
			default:
				cell.look = "chip.group.target"
			}
			cell.tip = "The session " + label + ". Click to show it. Drop a tab here to move it to this session. Drag the cell along the row to move the session"
		} else {
			here = i
			cell.tip += ". Drag the cell along the row to move the session"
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
	to := c.groupAt(c.drag.x, c.drag.y+topRows)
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
		for i, info := range c.mux.List() {
			if info.ID == s.ID {
				best, bestGap, found = i, gap, true
			}
		}
	}
	return best, found
}

// movingGroup moves a held session cell along the group row. The event's row counts from the top of the window
// area, so the group row is -topRows. The cell the held one would take is lit while it is held.
func (c *Client) movingGroup(p *tml.Program, event tml.Mouse) bool {
	d := &c.drag
	d.x, d.y = event.X, event.Y
	if event.X-d.startX >= tabDragStart || d.startX-event.X >= tabDragStart || event.Y != -topRows {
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
		c.mux.MoveSession(s, to)
	}
	return true
}

// stepSession moves the session on screen some places along the group row. It stops at the ends.
func (c *Client) stepSession(step int) {
	all := c.mux.List()
	for i, info := range all {
		if info.ID == c.session.ID {
			c.mux.MoveSession(c.session, max(0, min(len(all)-1, i+step)))
			return
		}
	}
}

// groupAt is the session whose cell on the group row is under a cell of the screen, or nil.
func (c *Client) groupAt(x, y int) *mux.Session {
	rest, ok := strings.CutPrefix(c.hit(x, y), groupPrefix)
	if !ok {
		return nil
	}
	return c.sessionByID(number(rest))
}

// onWindowRow reports whether an element is a cell of the window row that the wheel turns the windows over.
func onWindowRow(id string) bool {
	return id == idMore || id == "bar-windows" || strings.HasPrefix(id, tabPrefix) || strings.HasPrefix(id, closePrefix)
}

// onGroupRow reports whether an element is a cell of the group row that the wheel turns the sessions over.
func onGroupRow(id string) bool {
	return id == idSession || id == idMoreGroup || id == "bar-groups" || strings.HasPrefix(id, groupPrefix)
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
