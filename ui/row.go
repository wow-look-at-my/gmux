// row.go holds the windows of the window row: the windows of every session, in one row. A session groups its
// windows, and the row shows them all, so a window of another session is one click away.

package ui

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/mux"
)

// The ids and actions of a tab whose window is in another session. Each ends in SESSION-WINDOW.
const (
	farTabPrefix   = "far-"
	farClosePrefix = "farclose-"
	actFarSelect   = "far-window:"
	actFarKill     = "far-close:"
)

// rowWindow is one window on the window row.
type rowWindow struct {
	session mux.SessionInfo
	window  mux.WindowInfo
	// here is set for a window of the session on screen.
	here bool
	// number is what the user knows the window by: its place on the row, from one.
	number int
}

// key names a window of another session in an id or an action.
func (r rowWindow) key() string {
	return strconv.Itoa(r.session.ID) + "-" + strconv.Itoa(r.window.Index)
}

// label is what the window's tab says. The number is its place on the row.
func (r rowWindow) label() string {
	w := r.window
	w.Index = r.number - 1
	return tabLabel(w)
}

// selects is the action that shows the window.
func (r rowWindow) selects() string {
	if r.here {
		return actSelect + strconv.Itoa(r.window.Index)
	}
	return actFarSelect + r.key()
}

// rowWindows are the windows of every session, the sessions in the order they were made.
func (c *Client) rowWindows() []rowWindow {
	var all []rowWindow
	for _, info := range c.mux.List() {
		for _, w := range info.Windows {
			all = append(all, rowWindow{session: info, window: w, here: info.ID == c.session.ID, number: len(all) + 1})
		}
	}
	return all
}

// farWindow reads the session and the window that the key of a tab names.
func (c *Client) farWindow(key string) (*mux.Session, int) {
	id, index, ok := strings.Cut(key, "-")
	if !ok {
		return nil, 0
	}
	return c.sessionByID(number(id)), number(index)
}

// showWindow shows a window of any session.
func (c *Client) showWindow(s *mux.Session, index int) {
	if s == nil {
		return
	}
	if s != c.session {
		c.show(s)
	}
	c.mux.SelectWindow(s, index)
}

// stepWindow shows the window step places along the row. It goes round the ends.
func (c *Client) stepWindow(step int) {
	all := c.rowWindows()
	for i, r := range all {
		if r.here && r.window.Active {
			next := all[((i+step)%len(all)+len(all))%len(all)]
			c.showWindow(c.sessionByID(next.session.ID), next.window.Index)
			return
		}
	}
}

// onWindowRow reports whether an element is a cell of the window row that the wheel turns the windows over.
func onWindowRow(id string) bool {
	if id == "session" || id == idMore || id == "bar-windows" {
		return true
	}
	for _, prefix := range []string{tabPrefix, closePrefix, farTabPrefix, farClosePrefix} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

// actRow runs an action of a tab whose window is in another session. It reports whether the action was one.
func (c *Client) actRow(name, arg string) (then string, ok bool) {
	switch name {
	case "far-window":
		c.showWindow(c.farWindow(arg))
	case "far-close":
		s, index := c.farWindow(arg)
		if s == nil {
			return "", true
		}
		// The window comes on screen first, so the user sees what a close would end.
		c.showWindow(s, index)
		return actKill + strconv.Itoa(index), true
	default:
		return "", false
	}
	return "", true
}
