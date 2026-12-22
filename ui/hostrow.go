// hostrow.go holds the group of a host. This covers one cell of the group row for all the sessions that show a
// session of the host. And the row under the group row with a tab for each of them.

package ui

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/sema"
)

// The ids of the host row's own cells.
const (
	hostTabPrefix = "host-tab-"
	idHostMore    = "host-tabs-more"
	idHostRow     = "bar-host"
)

// hostName is what the bars call a host. This machine has no name of its own in the multiplexer.
func hostName(host string) string {
	if host == "" {
		return mux.LocalHost
	}
	return host
}

// shownHost is the host whose session the session on screen shows, or nothing for a session of this machine.
func (c *Client) shownHost() string {
	info, _ := c.mux.Info(c.session)
	return info.On
}

// sessionRow reports whether the session row shows: the host on screen has more than one session.
func (c *Client) sessionRow() bool { return len(c.onHostOf(c.shownHost())) > 1 }

// top is the rows of bars over the window area: the group row, the row of a
// host's sessions.
func (c *Client) top() int {
	if c.sessionRow() {
		return topRows + 1
	}
	return topRows
}

// bars is the rows the bars take from the window area.
func (c *Client) bars() int { return c.top() + bottomRows }

// onHostOf is the sessions that show a session of a host, in the order of the group row.
func (c *Client) onHostOf(host string) []mux.SessionInfo {
	var on []mux.SessionInfo
	for _, info := range c.mux.List() {
		if info.On == host {
			on = append(on, info)
		}
	}
	return on
}

// lead is the session that holds the place of a session's cell on the group row. This covers the first session
// of its host, or the session itself on this machine.
func (c *Client) lead(s *mux.Session) *mux.Session {
	info, ok := c.mux.Info(s)
	if !ok {
		return s
	}
	if first := c.sessionByID(c.onHostOf(info.On)[0].ID); first != nil {
		return first
	}
	return s
}

// lastShown is the session of a host a click on the host's cell shows: the one this client showed last, else the
// first.
func (c *Client) lastShown(host string, on []mux.SessionInfo) int {
	for _, info := range on {
		if info.ID == c.lastOn[host] {
			return info.ID
		}
	}
	return on[0].ID
}

// hostLabel is what the tab of a host's session says: the name the session has on its host.
func hostLabel(info mux.SessionInfo) string {
	if info.Target != "" {
		return info.Target
	}
	return info.Name
}

// hostTabs is the cells of the host row, cut to the room the row has: a tab for each session of the host. The
// session on screen always shows.
func (c *Client) hostTabs(host string, room int) []chip {
	var all []chip
	name := hostName(host)
	held, target := c.holdsTab(), c.dropGroup()
	// No tab leaves a session that keeps its panes.
	if info, ok := c.mux.Info(c.session); ok && info.Held {
		held = false
	}
	here := 0
	for i, info := range c.onHostOf(host) {
		n := strconv.Itoa(info.ID)
		live := c.steady("session-"+n, face{label: hostLabel(info), need: sessionNeed(info)})
		cell := chip{id: hostTabPrefix + n, action: "switch-session:" + n, label: live.label}
		if info.ID == c.session.ID {
			here = i
			cell.look = "tab.active"
			cell.tip = "The session " + cell.label + " of " + name + ", which is on screen"
		} else {
			cell.look = c.look(cell.id, "tab")
			cell.tip = "The session " + cell.label + " of " + name + ". Click to show it"
			cell = asking(cell, live.need)
			// A held tab can go to a session that takes one, and the tab it is over says so louder.
			switch {
			case !held || info.Held:
			case target != nil && target.ID == info.ID:
				cell.look = "chip.group.drop"
			default:
				cell.look = "chip.group.target"
			}
		}
		all = append(all, cell)
	}
	return fitChips(all, here, room, func(hidden int) chip {
		return chip{
			id: idHostMore, action: "sessions", label: "+" + strconv.Itoa(hidden) + " …", look: c.look(idHostMore, "tab"),
			tip: "The sessions of " + name + " with no room on the row. Click for the list",
		}
	})
}

// hostTab is the session a tab of the host row stands for, or nil for any other element.
func (c *Client) hostTab(id string) *mux.Session {
	rest, ok := strings.CutPrefix(id, hostTabPrefix)
	if !ok {
		return nil
	}
	return c.sessionByID(number(rest))
}

// rowMenu is what the group row itself does, opened from its empty part and from the cell that makes a session.
// This also covers a new session, and a line for each host that shows everything on it.
func (c *Client) rowMenu(where spot) {
	items := []menuItem{item("New session", "new-session")}
	if c.hosts != nil {
		for _, name := range c.hosts.Names() {
			items = append(items, item("Connect to "+name, "host-open:"+name))
		}
		items = append(items, item("Connect to a host…", "host-open"))
	}
	c.openMenu("sessions", where, items)
}

// groupMenu is what can be done to a session that is not on screen, opened from its cell.
func (c *Client) groupMenu(s *mux.Session, where spot) {
	info, ok := c.mux.Info(s)
	if !ok {
		return
	}
	label, _ := sessionLabel(info)
	n := strconv.Itoa(info.ID)
	c.openMenu(label, where, append([]menuItem{
		item("Show", "switch-session:"+n),
		item("Rename…", "rename-session:"+n),
		item("Move left", "move-session:-1:"+n),
		item("Move right", "move-session:1:"+n),
	}, c.endItems(s, "kill-session:"+n)...))
}

// cellMenu is what can be done to a host, opened from its cell. s is a session of the host. The lines of another
// host act on all of it: no line here or on a tab connects or disconnects one session.
func (c *Client) cellMenu(s *mux.Session, where spot) {
	info, ok := c.mux.Info(s)
	if !ok {
		return
	}
	n := strconv.Itoa(info.ID)
	var items []menuItem
	if info.On != c.shownHost() {
		items = append(items, item("Show", "switch-session:"+strconv.Itoa(c.lastShown(info.On, c.onHostOf(info.On)))))
	}
	items = append(items, item("Move left", "move-host:-1:"+n), item("Move right", "move-host:1:"+n))
	if info.On != "" {
		items = append(items, submenu("Host", c.hostItems(info.On)))
	}
	c.openMenu(hostName(info.On), where, items)
}

// named is the session an action names by its id, or the session on screen for an action that names none.
func (c *Client) named(id string) *mux.Session {
	if id == "" {
		return c.session
	}
	return c.sessionByID(number(id))
}

// hostRowProps adds what the host row draws from. A session of this machine has no such row.
func (c *Client) hostRowProps(props tml.Props) {
	rows := "1,0,1,*,1"
	if c.sessionRow() {
		rows = "1,1,1,*,1"
		props["hostTabs"] = c.records(c.hostTabs(c.shownHost(), c.width))
	}
	props["screenRows"] = sema.StringValue(rows)
}
