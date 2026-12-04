// groups.go holds the group row: the first row of the screen, with a cell for each session. The window row under it
// has the windows of the session on screen.

package ui

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/mux"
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
	for i, info := range c.mux.List() {
		label, tip := sessionLabel(info)
		cell := chip{id: idSession, action: "sessions", label: label, look: "chip.session", tip: tip}
		if info.ID != c.session.ID {
			id := strconv.Itoa(info.ID)
			cell.id, cell.action = groupPrefix+id, "switch-session:"+id
			cell.look = c.look(cell.id, "chip.group")
			cell.tip = "The session " + label + ". Click to show it. Drop a window's tab here to move the window to it"
		} else {
			here = i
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
