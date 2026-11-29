// move.go moves the pane in focus to another window or another session, from the keys, the menus and the pointer.

package ui

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/tml"
)

// moveMenu lists where the pane in focus can go.
func (c *Client) moveMenu(x, y int) {
	c.openMenu("move the pane to", x, y, c.destinations("move-pane"))
}

// destinations lists the places for the pane in focus, as items of an action that takes SESSION-ID:INDEX. They are
// a new window of this session, the other windows of every session, and a new window of each other session. tmux
// owns the windows of a mirror, so no mirror is listed.
func (c *Client) destinations(action string) []menuItem {
	items := []menuItem{{"A new window", action}}
	for _, info := range c.mux.List() {
		s := c.sessionByID(info.ID)
		if s == nil || c.mux.Mirrored(s) {
			continue
		}
		id := strconv.Itoa(info.ID)
		here := info.ID == c.session.ID
		for _, w := range info.Windows {
			if here && w.Active {
				continue
			}
			label := tabLabel(w)
			if !here {
				label = info.Name + " " + label
			}
			items = append(items, menuItem{label, action + ":" + id + ":" + strconv.Itoa(w.Index)})
		}
		if !here {
			items = append(items, menuItem{info.Name + " new window", action + ":" + id + ":-1"})
		}
	}
	return items
}

// movePane moves the pane in focus to a window of a session, named as SESSION-ID:INDEX. An empty argument is a new
// window of this session, and a negative index a new window of that session. A client whose session ended because
// its last pane left goes with the pane.
func (c *Client) movePane(p *tml.Program, arg string) {
	to, index := c.session, -1
	if arg != "" {
		id, at, _ := strings.Cut(arg, ":")
		to, index = c.sessionByID(number(id)), number(at)
	}
	pane := c.mux.ActivePane(c.session)
	if to == nil || pane == nil {
		c.say(p, "that session has ended")
		return
	}
	if !c.report(p, c.mux.MovePane(pane, to, index)) {
		return
	}
	if _, alive := c.mux.Info(c.session); !alive {
		c.show(to)
	}
}
