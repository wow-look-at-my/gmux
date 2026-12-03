// panetabs.go holds the row of tabs over each tiled pane: what it draws, and what the pointer does on it. A tab is
// one pane of the place. A tab drags to another place, or to a side of a pane, where it takes a place of its own.

package ui

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/cell"
	"github.com/wow-look-at-my/tml/input"
	"github.com/wow-look-at-my/tml/sema"
)

// TabRows is the rows a tiled pane keeps at its top for the tabs of its place.
const TabRows = 1

// The ids and actions of a pane's row of tabs. Each ends in the id of a pane.
const (
	paneBarPrefix   = "pbar-"
	paneTabPrefix   = "ptab-"
	paneClosePrefix = "pclose-"
	paneNewPrefix   = "pnew-"
	paneMorePrefix  = "pmore-"
	actSelectTab    = "select-tab:"
	actKillTab      = "kill-tab:"
	actNewTab       = "new-tab:"
)

// body is the cells of a tiled pane under its row of tabs. A pane too short for both has no row.
func body(r layout.Rect, tabRows int) layout.Rect {
	if r.H > tabRows {
		r.Y += tabRows
		r.H -= tabRows
	}
	return r
}

// paneTabID reads the pane an element of a row of tabs names.
func paneTabID(id, prefix string) (int, bool) {
	rest, ok := strings.CutPrefix(id, prefix)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil
}

// onPaneBar reports whether an element is part of a pane's row of tabs.
func onPaneBar(id string) bool {
	for _, prefix := range []string{paneBarPrefix, paneTabPrefix, paneClosePrefix, paneNewPrefix, paneMorePrefix} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

// paneTabLabel is what a pane's tab says: its program, and the host it runs
// on when that is another.
func paneTabLabel(info mux.PaneInfo) string {
	label := info.Command
	if label == "" {
		label = "pane"
	}
	if info.Host != "" {
		label += " @" + info.Host
	}
	return label
}

// paneTabs is the tabs of one place, cut to the room its row has, and the cell that adds a tab.
func (c *Client) paneTabs(pane mux.PaneView, room int) []chip {
	all := make([]chip, 0, len(pane.Tabs))
	shown := 0
	for i, tab := range pane.Tabs {
		info := tab.Pane.Info()
		n := strconv.Itoa(info.ID)
		style, mark := "tab", ""
		switch {
		case c.drag.kind == dragPaneTab && c.drag.moved && c.drag.pane == tab.Pane:
			style = "tab.drag"
		case tab.Shown && pane.Active:
			style = "tab.active"
		case tab.Shown:
			style = "tab.shown"
		case tab.Bell:
			style, mark = "tab.alert", "!"
		case tab.Activity:
			style, mark = "tab.busy", "#"
		case info.Link == mux.LinkStale || info.Link == mux.LinkWaiting:
			style = "tab.stale"
		}
		if tab.Shown {
			shown = i
		}
		id, closeID := paneTabPrefix+n, paneClosePrefix+n
		all = append(all, chip{
			id: id, action: actSelectTab + n, label: paneTabLabel(info), mark: mark, look: c.look(id, style),
			tip: "Click to show this tab. Drag it to another pane, or to a side of a pane to split there",
			close: closer{
				id: closeID, action: actKillTab + n, look: c.look(closeID, "close"),
				tip: "Close this tab and end its program",
			},
		})
	}
	n := strconv.Itoa(pane.Pane.ID)
	plus := chip{id: paneNewPrefix + n, action: actNewTab + n, label: "+", tip: "New tab in this pane"}
	plus.look = c.look(plus.id, "chip")
	more := func(hidden int) chip {
		id := paneMorePrefix + n
		return chip{
			id: id, action: "tabs:" + n, label: "+" + strconv.Itoa(hidden) + " …", look: c.look(id, "tab"),
			tip: "The tabs with no room on the row. Click for the list",
		}
	}
	return append(fitChips(all, shown, room-plus.width(), more), plus)
}

// paneBars is the row of tabs of each tiled pane on screen, placed over the top row of the pane.
func (c *Client) paneBars(view mux.WindowView) sema.Value {
	var bars []map[string]sema.Value
	if view.TabRows > 0 {
		for _, pane := range view.Panes {
			if pane.TabRows == 0 || pane.Rect.X >= c.width || pane.Rect.Y+topRows >= c.height-bottomRows {
				continue
			}
			width := min(pane.Rect.W, c.width-pane.Rect.X)
			bars = append(bars, map[string]sema.Value{
				"id":      sema.StringValue(paneBarPrefix + strconv.Itoa(pane.Pane.ID)),
				"x":       sema.StringValue(strconv.Itoa(pane.Rect.X)),
				"y":       sema.StringValue(strconv.Itoa(pane.Rect.Y + topRows)),
				"columns": sema.StringValue(strconv.Itoa(width)),
				"tabs":    records(c.paneTabs(pane, width)),
			})
		}
	}
	return sema.RecordListValue(bars)
}

// paneBarMouse handles the pointer on a pane's row of tabs. A plain click is left to the focus ring, which reports
// the element's action. The middle button, the wheel, the right button and a drag of a tab are handled here.
func (c *Client) paneBarMouse(p *tml.Program, event tml.Mouse, over string) bool {
	c.hover = over
	id, onTab := paneTabID(over, paneTabPrefix)
	if event.Action == input.Wheel {
		// The wheel goes through the tabs of the place under it.
		if pane := c.paneAt(event.X, event.Y-topRows); pane != nil {
			c.mux.SelectPane(c.session, pane)
			step := 1
			if event.Button == input.WheelUp {
				step = -1
			}
			c.mux.StepTab(c.session, step)
		}
		return true
	}
	if event.Action != input.Press || !onTab {
		return false
	}
	pane := c.mux.PaneByID(c.session, id)
	if pane == nil {
		return true
	}
	switch event.Button {
	case input.ButtonMiddle:
		c.act(p, actKillTab+strconv.Itoa(id))
		return true
	case input.ButtonRight:
		c.mux.SelectTab(c.session, pane)
		c.paneMenu(under(event.X, event.Y+1))
		return true
	case input.ButtonLeft:
		c.drag = drag{kind: dragPaneTab, pane: pane, startX: event.X, startY: event.Y - topRows}
	}
	return false
}

// paneAt is the pane a tiled place shows at a cell of the window area, or nil.
func (c *Client) paneAt(x, y int) *mux.Pane {
	for _, pane := range c.mux.View(c.session).Panes {
		if pane.Rect.Contains(x, y) {
			return pane.Pane
		}
	}
	return nil
}

// drop is where a dragged tab goes when the button comes up.
type drop struct {
	target *mux.Pane
	place  mux.Place
	index  int
	// zone is the cells of the window area the tab takes, which the window marks while the tab is held.
	zone layout.Rect
}

// dropAt is where a tab let go at a cell of the window area goes. On a row of tabs it goes among them, before the
// tab under the pointer. On the outer quarter of a pane it takes that side of the pane. In the middle it joins the
// pane's tabs.
func (c *Client) dropAt(x, y int) (drop, bool) {
	view := c.mux.View(c.session)
	for _, pane := range view.Panes {
		r := pane.Rect
		if !r.Contains(x, y) {
			continue
		}
		d := drop{target: pane.Pane, place: mux.PlaceTab, index: -1, zone: r}
		inner := body(r, pane.TabRows)
		if y < inner.Y {
			d.zone = layout.Rect{X: r.X, Y: r.Y, W: r.W, H: inner.Y - r.Y}
			for i, tab := range pane.Tabs {
				for _, target := range c.view.UI().Targets() {
					t := target.Rect
					if target.ID == paneTabPrefix+strconv.Itoa(tab.Pane.ID) && x < t.X+t.W {
						d.index = i
						return d, true
					}
				}
			}
			return d, true
		}
		switch {
		case x < r.X+r.W/4:
			d.place, d.zone = mux.PlaceLeft, layout.Rect{X: r.X, Y: r.Y, W: r.W / 2, H: r.H}
		case x >= r.X+r.W-r.W/4:
			d.place, d.zone = mux.PlaceRight, layout.Rect{X: r.X + r.W - r.W/2, Y: r.Y, W: r.W / 2, H: r.H}
		case y < inner.Y+inner.H/4:
			d.place, d.zone = mux.PlaceUp, layout.Rect{X: r.X, Y: r.Y, W: r.W, H: r.H / 2}
		case y >= inner.Y+inner.H-inner.H/4:
			d.place, d.zone = mux.PlaceDown, layout.Rect{X: r.X, Y: r.Y + r.H - r.H/2, W: r.W, H: r.H / 2}
		}
		return d, true
	}
	return drop{}, false
}

// movingPaneTab drags a pane's tab. The event's row counts from the top of the window area.
func (c *Client) movingPaneTab(p *tml.Program, event tml.Mouse) bool {
	d := &c.drag
	d.x, d.y = event.X, event.Y
	if dx := event.X - d.startX; dx >= tabDragStart || -dx >= tabDragStart || event.Y != d.startY {
		d.moved = true
	}
	if event.Action != input.Release {
		if d.moved {
			// The mark of where the tab would land follows the pointer.
			p.Send(frameMsg{})
		}
		return d.moved
	}
	moved, pane := d.moved, d.pane
	c.drag = drag{}
	if !moved {
		// The press was a click, and the ring reports it.
		return false
	}
	if event.Y < 0 {
		// The tab left the window for the bars: it is a window of its own, here or in the session it was let go on.
		to := c.session
		if s := c.groupAt(event.X, event.Y+topRows); s != nil {
			to = s
		}
		c.report(p, c.mux.MovePane(pane, to, -1))
		return true
	}
	if to, ok := c.dropAt(event.X, event.Y); ok {
		c.report(p, c.mux.MoveTab(c.session, pane, to.target, to.place, to.index))
	}
	return true
}

// dropMark is the cells a held tab would take, or an empty rect while no tab is held over a pane.
func (c *Client) dropMark() layout.Rect {
	held := c.drag.kind == dragPaneTab || c.drag.kind == dragTab
	if !held || !c.drag.moved || c.drag.y < 0 {
		return layout.Rect{}
	}
	d, ok := c.dropAt(c.drag.x, c.drag.y)
	if !ok {
		return layout.Rect{}
	}
	return d.zone
}

// tabList lists every tab of the place of a pane.
func (c *Client) tabList(id int, where spot) {
	for _, pane := range c.mux.View(c.session).Panes {
		if pane.Pane.ID != id {
			continue
		}
		items := make([]menuItem, 0, len(pane.Tabs))
		for _, tab := range pane.Tabs {
			info := tab.Pane.Info()
			items = append(items, item(paneTabLabel(info), actSelectTab+strconv.Itoa(info.ID)))
		}
		c.openMenu("tabs", where, items)
	}
}

// tabItems act on the tab in focus: a new one beside it, the ones beside it, and a place of its own.
func (c *Client) tabItems() []menuItem {
	items := []menuItem{item("New tab", "new-tab")}
	items = append(items, c.onHost("new-tab")...)
	items = append(items, item("Next tab", "step-tab:1"), item("Previous tab", "step-tab:-1"))
	if c.mux.Tabbed(c.session) {
		items = append(items, submenu("Move to a pane of its own", []menuItem{
			item("On the left", "split-tab:left"),
			item("On the right", "split-tab:right"),
			item("Above", "split-tab:up"),
			item("Below", "split-tab:down"),
		}))
	}
	return append(items, item("Close tab", "kill-pane"))
}

// places are the sides a tab takes when it leaves its place.
var places = map[string]mux.Place{
	"left": mux.PlaceLeft, "right": mux.PlaceRight, "up": mux.PlaceUp, "down": mux.PlaceDown,
}

// actTab runs an action about tabs. It reports whether the action was one.
func (c *Client) actTab(p *tml.Program, name, arg string, where spot) bool {
	s := c.session
	switch name {
	case "new-tab":
		if !c.mux.Tabbed(s) {
			c.report(p, c.mux.NewWindow(s, mux.Spawn{}))
			break
		}
		var at *mux.Pane
		if arg != "" {
			at = c.mux.PaneByID(s, number(arg))
		}
		c.report(p, c.mux.NewTab(s, at, mux.Spawn{}))
	case "select-tab":
		if pane := c.mux.PaneByID(s, number(arg)); pane != nil {
			c.mux.SelectTab(s, pane)
		}
	case "step-tab":
		if c.mux.Tabbed(s) {
			c.mux.StepTab(s, number(arg))
		} else {
			// A session with no tabs has windows in their place: a mirror of a tmux session.
			c.mux.StepWindow(s, number(arg))
		}
	case "tab-number":
		// A number is a tab of the window row.
		c.mux.SelectWindow(s, number(arg))
	case "kill-tab":
		if pane := c.mux.PaneByID(s, number(arg)); pane != nil {
			c.mux.SelectTab(s, pane)
			c.act(p, "kill-pane")
		}
	case "split-tab":
		if pane := c.mux.ActivePane(s); pane != nil {
			c.report(p, c.mux.MoveTab(s, pane, pane, places[arg], 0))
		}
	case "tabs":
		c.tabList(number(arg), where)
	default:
		return false
	}
	return true
}

// fitChips cuts a row of tabs to the room it has. The tabs that do not fit stand behind one cell that more makes,
// and the tab at keep always shows.
func fitChips(all []chip, keep, room int, more func(hidden int) chip) []chip {
	total := 0
	for _, tab := range all {
		total += tab.width()
	}
	if total <= room || len(all) == 0 {
		return all
	}
	// Grow outward from the kept tab while there is room for the tab and for the cell that names the rest.
	first, last := keep, keep
	used := all[keep].width()
	for {
		grew := false
		for _, next := range []int{last + 1, first - 1} {
			if next < 0 || next >= len(all) || next < first-1 || next > last+1 {
				continue
			}
			hidden := len(all) - (last - first + 2)
			reserve := 0
			if hidden > 0 {
				reserve = more(hidden).width()
			}
			if used+all[next].width()+reserve > room {
				continue
			}
			used += all[next].width()
			first, last = min(first, next), max(last, next)
			grew = true
		}
		if !grew {
			break
		}
	}
	shown := append([]chip(nil), all[first:last+1]...)
	if hidden := len(all) - len(shown); hidden > 0 {
		shown = append(shown, more(hidden))
	}
	return shown
}

// markDrop shades the cells a held tab would take.
func (w *panes) markDrop(c cell.Canvas) {
	r := w.client.dropMark()
	if r.Empty() {
		return
	}
	c.Restyle(r.X, r.Y, r.W, r.H, func(drawn cell.Cell) cell.Style { return drawn.Style.Reverse(!drawn.Style.Has(cell.Reverse)) })
}
