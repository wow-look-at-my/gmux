// attention.go holds what asks for the user. A bell or a notification marks its window, and new output marks it
// less. The mark goes up to each cell that holds the window: the window's tab and the session's cell. This also
// covers the cell of a host, and a "+N …" cell that stands for cells with no room. The alert cell counts the
// windows that rang.

package ui

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/mux"
)

// need is how much a cell asks for the user.
type need int

const (
	needNone need = iota
	// needBusy is new output that no client saw.
	needBusy
	// needWork is a program that says it works.
	needWork
	// needAlert is a bell or a notification that no client saw, or a program that waits for its user.
	needAlert
	// needAsk is a program that stopped its work to ask its user.
	needAsk
)

// The id and action of the alert cell.
const (
	idAlerts  = "alerts"
	actAlerts = "next-alert"
)

// statusNeed is what a cell asks for, from what its programs say and from the marks nobody looked at.
func statusNeed(status mux.Status, bell, activity bool) need {
	switch {
	case status == mux.Asking:
		return needAsk
	case status == mux.Waiting || bell:
		return needAlert
	case status == mux.Working:
		return needWork
	case activity:
		return needBusy
	}
	return needNone
}

// windowNeed is what a window asks for.
func windowNeed(w mux.WindowInfo) need { return statusNeed(w.Status, w.Bell, w.Activity) }

// sessionNeed is the most that a window of a session asks for.
func sessionNeed(info mux.SessionInfo) need {
	most := needNone
	for _, w := range info.Windows {
		most = max(most, windowNeed(w))
	}
	return most
}

// look is the style of a cell of a family that asks for the user, or the given style when it asks for nothing.
// The family is "tab" or "chip.group".
func (n need) look(family, style string) string {
	switch n {
	case needAsk, needAlert:
		return family + ".alert"
	case needWork, needBusy:
		return family + ".busy"
	}
	return style
}

// mark is the mark a tab draws for what its window asks.
func (n need) mark() string {
	switch n {
	case needAsk:
		return "?"
	case needAlert:
		return "!"
	case needWork:
		return "…"
	case needBusy:
		return "#"
	}
	return ""
}

// tip is what a cell's tooltip adds for what it asks.
func (n need) tip() string {
	switch n {
	case needAsk:
		return ". A program here stopped to ask"
	case needAlert:
		return ". Something here rang"
	case needWork:
		return ". A program here works"
	case needBusy:
		return ". Something here has new output"
	}
	return ""
}

// family is the style family of a cell's look: "chip.group" for a cell of the group row, else "tab".
func family(look string) string {
	if strings.HasPrefix(look, "chip.group") {
		return "chip.group"
	}
	return "tab"
}

// asking marks a cell that stands for others with the most they ask.
func asking(cell chip, most need) chip {
	if most == needNone {
		return cell
	}
	cell.look = most.look(family(cell.look), cell.look)
	cell.tip += most.tip()
	cell.need = most
	return cell
}

// alerted is one window that rang for the user.
type alerted struct {
	session *mux.Session
	info    mux.SessionInfo
	window  mux.WindowInfo
}

// alerts is the windows that ask for the user, in the order of the group row and the window row. The window on
// screen is left out: its own tabs show what it holds.
func (c *Client) alerts(least need) []alerted {
	var out []alerted
	for _, info := range c.mux.List() {
		s := c.sessionByID(info.ID)
		if s == nil {
			continue
		}
		for _, w := range info.Windows {
			if windowNeed(w) < least || (s == c.session && w.Active) {
				continue
			}
			out = append(out, alerted{session: s, info: info, window: w})
		}
	}
	return out
}

// alertChip is the cell that counts the panes that wait for the user, or false when none does.
func (c *Client) alertChip() (chip, bool) {
	queue := c.mux.Queue()
	if len(queue) == 0 {
		return chip{}, false
	}
	names := make([]string, 0, len(queue))
	for _, w := range queue {
		names = append(names, w.In+": "+w.Window)
	}
	// The front of the queue is the most urgent of it.
	most := statusNeed(queue[0].Status, true, false)
	return chip{
		id: idAlerts, action: actAlerts, label: most.mark() + " " + strconv.Itoa(len(queue)), look: "chip.alert", need: most,
		tip: "Stopped: " + strings.Join(names, ", ") + ". Click to show the next one",
	}, true
}

// showWindow shows a window of a session: the window first, so that the session comes on screen with it.
func (c *Client) showWindow(s *mux.Session, index int) {
	c.mux.SelectWindow(s, index)
	if s != c.session {
		c.show(s)
	}
}

// nextAlert shows the next pane that waits for the user, after the pane in focus. With none, it shows the next
// window that works or has new output. It reports false when nothing asks for anything.
func (c *Client) nextAlert() bool {
	if c.nextWaiting() {
		return true
	}
	list := c.alerts(needBusy)
	if len(list) == 0 {
		return false
	}
	// The first after the window on screen, in the order of the rows, else the first of all.
	next := list[0]
	sessions := c.mux.List()
	place := func(a alerted) (int, int) {
		for i, info := range sessions {
			if info.ID == a.info.ID {
				return i, a.window.Index
			}
		}
		return len(sessions), a.window.Index
	}
	here := -1
	for i, info := range sessions {
		if info.ID == c.session.ID {
			here = i
		}
	}
	at := c.activeWindow()
	for _, a := range list {
		s, w := place(a)
		if s > here || (s == here && w > at) {
			next = a
			break
		}
	}
	c.showWindow(next.session, next.window.Index)
	return true
}

// listed is the line of a tab in a list of tabs. What the tab asks comes
// first, in a column of its own.
func listed(n need, label string) string {
	mark := n.mark()
	if mark == "" {
		mark = " "
	}
	return mark + " " + label + n.word()
}

// word says after a name in a list why its tab flashes. A tab that does not flash has none.
func (n need) word() string {
	switch n {
	case needAsk:
		return "  asks"
	case needAlert:
		return "  rang"
	}
	return ""
}
