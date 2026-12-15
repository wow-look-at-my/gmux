// waiting.go holds the queue of the panes that wait for their user, as this client shows it: the marks on the
// bars. This also covers the count on the information row, the menu, and the keys that go through the queue.

package ui

import (
	"strconv"
	"time"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
)

// The ids of the queue's own cells.
const (
	idWaits    = "waits"
	idAutoNext = "auto-next"
)

// statusMark is the mark of a tab for what its programs do: one asks, one waits or rang, one works, or one drew.
func statusMark(status mux.Status, bell, activity bool) string {
	switch {
	case status == mux.Asking:
		return "?"
	case status == mux.Waiting || bell:
		return "!"
	case status == mux.Working:
		return "…"
	case activity:
		return "#"
	}
	return ""
}

// sessionMark is the mark of a session's cell on the group row: the most urgent mark of its windows.
func sessionMark(info mux.SessionInfo) string {
	status, bell := mux.Idle, false
	for _, w := range info.Windows {
		status, bell = max(status, w.Status), bell || w.Bell
	}
	if mark := statusMark(status, bell, false); mark != "…" {
		return mark
	}
	return ""
}

// waitsLabel is what the information row says of the queue, or nothing while no pane waits.
func (c *Client) waitsLabel() string {
	queue := c.mux.Queue()
	if len(queue) == 0 {
		return ""
	}
	label := strconv.Itoa(len(queue)) + " wait"
	if len(queue) == 1 {
		label += "s"
	}
	if queue[0].Status == mux.Asking {
		label = "? " + label
	}
	return label
}

// autoNextChip is the cell that says this client goes on to the next pane after an answer. It is there only while
// it does.
func (c *Client) autoNextChip() (chip, bool) {
	if !c.autoNext {
		return chip{}, false
	}
	return chip{
		id: idAutoNext, action: "auto-next", label: "»",
		tip: "After you answer a pane, gmux goes to the next pane that waits. Click to stay after an answer",
	}, true
}

// goTo brings a pane on screen, in whatever session holds it.
func (c *Client) goTo(pane *mux.Pane) {
	if s := c.mux.Reveal(pane); s != nil && s != c.session {
		c.show(s)
	}
}

// nextWaiting goes to the pane after this in the queue, or to the first when
// this pane is not in it.
func (c *Client) nextWaiting(p *tml.Program) {
	here := c.mux.ActivePane(c.session)
	queue := c.mux.Queue()
	at := -1
	for i, w := range queue {
		if w.Pane == here {
			at = i
		}
	}
	if len(queue) == 0 || (at >= 0 && len(queue) == 1) {
		c.say(p, "no other pane waits")
		return
	}
	c.goTo(queue[(at+1)%len(queue)].Pane)
}

// firstWaiting goes to the front of the queue, when the pane there is not
// this.
func (c *Client) firstWaiting() {
	here := c.mux.ActivePane(c.session)
	for _, w := range c.mux.Queue() {
		if w.Pane != here {
			c.goTo(w.Pane)
			return
		}
	}
}

// answers reports whether a key answers a pane that waits: the key that sends a line, or one that picks a choice of
// a question.
func answers(status mux.Status, name string) bool {
	if name == "enter" {
		return true
	}
	if status != mux.Asking || len(name) != 1 {
		return name == "esc" && status == mux.Asking
	}
	return name == "y" || name == "n" || name[0] >= '1' && name[0] <= '9'
}

// answered takes a pane that got such a key out of the queue, and goes on to the next when the client is set to.
func (c *Client) answered(pane *mux.Pane) {
	if c.mux.Answered(pane) && c.autoNext {
		c.firstWaiting()
	}
}

// actWaiting runs the actions of the queue. It reports false for any other action.
func (c *Client) actWaiting(p *tml.Program, name, arg string, where spot) bool {
	pane := c.mux.ActivePane(c.session)
	switch name {
	case "waiting":
		c.openMenu("waiting", where, c.waitingItems())
	case "next-waiting":
		c.nextWaiting(p)
	case "go-pane":
		if target := c.mux.FindPane(number(arg)); target != nil {
			c.goTo(target)
		}
	case "auto-next":
		c.autoNext = !c.autoNext
	case "wake":
		if target := c.mux.FindPane(number(arg)); target != nil {
			c.mux.Snooze(target, 0)
		}
	case "skip-waiting", "done-waiting", "snooze", "mark-waiting", "snooze-menu":
		if pane == nil {
			break
		}
		switch name {
		case "skip-waiting":
			c.mux.Skip(pane)
			c.firstWaiting()
		case "done-waiting":
			c.mux.Dismiss(pane)
			c.firstWaiting()
		case "snooze":
			c.mux.Snooze(pane, time.Duration(number(arg))*time.Minute)
			c.firstWaiting()
		case "mark-waiting":
			c.mux.Say(pane, mux.Report{Status: mux.Waiting})
		case "snooze-menu":
			c.openMenu("snooze this pane", where, snoozeItems())
		}
	default:
		return false
	}
	return true
}

// snoozeItems keep the pane in focus out of the queue for a time.
func snoozeItems() []menuItem {
	return []menuItem{
		item("For 10 minutes", "snooze:10"),
		item("For an hour", "snooze:60"),
		item("Until I answer it", "snooze:-1"),
	}
}

// age writes how long ago a time was, in the largest unit that fits.
func age(since, now time.Time) string {
	d := now.Sub(since)
	switch {
	case since.IsZero() || d < time.Minute:
		return "now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	}
	return strconv.Itoa(int(d/time.Hour)) + "h"
}

// noteRoom is the most of a program's a line of the menu holds.
const noteRoom = 40

// waiterLabel is one pane of the queue as a line of the menu.
func waiterLabel(w mux.Waiter, now time.Time) string {
	label := statusMark(w.Status, true, false) + " " + w.In + ": " + w.Window
	if w.Command != "" && w.Command != w.Window {
		label += "  " + w.Command
	}
	label += "  " + age(w.Since, now)
	if note := []rune(w.Note); len(note) > noteRoom {
		label += "  " + string(note[:noteRoom]) + "…"
	} else if w.Note != "" {
		label += "  " + w.Note
	}
	return label
}

// waitingItems are the panes of the queue, what the queue does, and what it does with the pane in focus.
func (c *Client) waitingItems() []menuItem {
	now := c.now()
	var items []menuItem
	queue := c.mux.Queue()
	here := c.mux.ActivePane(c.session)
	listed := false
	for _, w := range queue {
		listed = listed || w.Pane == here
		items = append(items, item(waiterLabel(w, now), "go-pane:"+strconv.Itoa(w.Pane.ID)))
	}
	if len(queue) > 0 {
		items = append(items, item("Go to the next", "next-waiting"))
	}
	for _, w := range c.mux.Snoozed() {
		items = append(items, item("Wake "+w.In+": "+w.Window, "wake:"+strconv.Itoa(w.Pane.ID)))
	}
	pane := []menuItem{item("Add it to the list", "mark-waiting")}
	if listed {
		pane = []menuItem{
			item("Later: to the back of the list", "skip-waiting"),
			item("Done: take it off the list", "done-waiting"),
		}
	}
	pane = append(pane, submenu("Snooze", snoozeItems()))
	items = append(items, submenu("This pane", pane))
	after := "Go to the next after an answer"
	if c.autoNext {
		after = "Stay after an answer"
	}
	return append(items, item(after, "auto-next"))
}
