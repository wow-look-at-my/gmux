// share.go shows the pane in focus in more windows, or takes it out of the one on screen.

package ui

import (
	"strings"

	"github.com/wow-look-at-my/tml"
)

// shareMenu lists the windows that can show the pane in focus too.
func (c *Client) shareMenu(where spot) {
	c.openMenu("show the pane in", where, c.destinations("share-pane"))
}

// sharePane shows the pane in focus in a window of a session too, named as SESSION-ID:INDEX. An empty argument is a
// new window of this session, and a negative index a new window of that session.
func (c *Client) sharePane(p *tml.Program, arg string) {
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
	c.report(p, c.mux.SharePane(pane, to, index))
}

// activeShared reports whether other windows show the pane in focus too.
func (c *Client) activeShared() bool {
	view := c.mux.View(c.session)
	for _, pv := range append(view.Panes, view.Floats...) {
		if pv.Active {
			return pv.Shared
		}
	}
	return false
}

// shareItems show the pane in focus in more windows, or take it out of this.
// A mirror's panes show in one window.
func (c *Client) shareItems() []menuItem {
	if c.mux.Mirrored(c.session) {
		return nil
	}
	items := []menuItem{submenu("Also show in", c.destinations("share-pane"))}
	if c.activeShared() {
		items = append(items, item("Remove from here", "unshare-pane"))
	}
	return items
}
