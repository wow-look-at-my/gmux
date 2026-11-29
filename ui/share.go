// share.go shows the pane in focus in more windows, or takes it out of the one on screen.

package ui

import (
<<<<<<< HEAD
=======
	"strconv"
>>>>>>> origin/master
	"strings"

	"github.com/wow-look-at-my/tml"
)

<<<<<<< HEAD
// shareMenu lists the windows that can show the pane in focus too.
func (c *Client) shareMenu(x, y int) {
	c.openMenu("show the pane in", x, y, c.destinations("share-pane"))
=======
// shareMenu lists the windows that can show the pane in focus too. This covers a new window of this session, and
// every window of every session but the one on screen. tmux owns a mirror's windows, so no mirror is listed.
func (c *Client) shareMenu(x, y int) {
	items := []menuItem{{"A new window", "share-pane"}}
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
			items = append(items, menuItem{label, "share-pane:" + id + ":" + strconv.Itoa(w.Index)})
		}
		if !here {
			items = append(items, menuItem{info.Name + " new window", "share-pane:" + id + ":-1"})
		}
	}
	c.openMenu("show the pane in", x, y, items)
>>>>>>> origin/master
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
	items := []menuItem{{"Show it elsewhere…", "share-menu"}}
	if c.activeShared() {
		items = append(items, menuItem{"Remove from here", "unshare-pane"})
	}
	return items
}
