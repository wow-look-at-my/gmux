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

// tabKey is how an element names a tab: a pane by its number, and a group, a tab that holds more than a pane.
// That tabKey is by a number after a g.
func tabKey(id layout.ID) string {
	if layout.Group(id) {
		return "g" + strconv.Itoa(int(-id))
	}
	return strconv.Itoa(int(id))
}

// keyTab reads the tab a key names.
func keyTab(key string) (layout.ID, bool) {
	rest, group := strings.CutPrefix(key, "g")
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 {
		return 0, false
	}
	if group {
		n = -n
	}
	return layout.ID(n), true
}

// paneTabID reads the tab an element of a row of tabs names.
func paneTabID(id, prefix string) (layout.ID, bool) {
	rest, ok := strings.CutPrefix(id, prefix)
	if !ok {
		return 0, false
	}
	return keyTab(rest)
}

// barOf is the row of tabs on screen that shows a tab, by the tab's id.
func barOf(view mux.WindowView, shown layout.ID) (mux.BarView, bool) {
	for _, bar := range view.Bars {
		for _, tab := range bar.Tabs {
			if tab.Shown && tab.ID == shown {
				return bar, true
			}
		}
	}
	return mux.BarView{}, false
}

// shownTab is the tab a row of tabs shows.
func shownTab(bar mux.BarView) layout.ID {
	for _, tab := range bar.Tabs {
		if tab.Shown {
			return tab.ID
		}
	}
	return 0
}

// barAt is the row of tabs at a cell of the window area.
func barAt(view mux.WindowView, x, y int) (mux.BarView, bool) {
	for _, bar := range view.Bars {
		if bar.Rect.Contains(x, y) {
			return bar, true
		}
	}
	return mux.BarView{}, false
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

// paneTabs is the tabs of one row, cut to the room the row has, and the cell that adds a tab.
func (c *Client) paneTabs(bar mux.BarView, room int) []chip {
	all := make([]chip, 0, len(bar.Tabs))
	shown := 0
	for i, tab := range bar.Tabs {
		info := tab.Pane.Info()
		n := tabKey(tab.ID)
		label := paneTabLabel(info)
		tip := "Click to show this tab. Drag it to another pane, or to a side of a pane to split there"
		if tab.Group() {
			label += " [" + strconv.Itoa(tab.Panes) + "]"
			tip = "A tab that holds several panes. Click to show it. Drag it to another pane, or to the bars for a window of its own"
		}
		// A tab that shows has no mark of what nobody saw, and still says what its program does.
		live := c.steady("pane-"+n+"-"+strconv.Itoa(tab.Pane.ID), face{
			label: label, need: statusNeed(tab.Status, tab.Bell && !tab.Shown, tab.Activity && !tab.Shown),
			stale: info.Link == mux.LinkStale || info.Link == mux.LinkWaiting,
		})
		asks := live.need
		style, mark := "tab", asks.mark()
		switch {
		case c.drag.kind == dragPaneTab && c.drag.moved && c.drag.tab == tab.ID:
			style = "tab.drag"
		case tab.Shown && tab.Active:
			style = "tab.active"
		case tab.Shown:
			style = "tab.shown"
		case asks != needNone:
			style = asks.look("tab", style)
		case live.stale:
			style = "tab.stale"
		}
		if tab.Shown {
			shown = i
		}
		id, closeID := paneTabPrefix+n, paneClosePrefix+n
		closeTip := "Close this tab and end its program"
		if tab.Group() {
			closeTip = "Close this tab and end the program of each of its panes"
		}
		all = append(all, chip{
			id: id, action: actSelectTab + n, label: live.label, mark: mark, look: c.look(id, style), tip: tip, need: asks,
			close: closer{id: closeID, action: actKillTab + n, look: c.look(closeID, "close"), tip: closeTip},
		})
	}
	n := tabKey(shownTab(bar))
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

// paneBars is each row of tabs on screen, placed over the place whose tabs it holds. A row can lie inside a tab of
// another row.
func (c *Client) paneBars(view mux.WindowView) sema.Value {
	var bars []map[string]sema.Value
	for _, bar := range view.Bars {
		if bar.Rect.X >= c.width || bar.Rect.Y+c.top() >= c.height-bottomRows {
			continue
		}
		width := min(bar.Rect.W, c.width-bar.Rect.X)
		bars = append(bars, map[string]sema.Value{
			"id":      sema.StringValue(paneBarPrefix + tabKey(shownTab(bar))),
			"x":       sema.StringValue(strconv.Itoa(bar.Rect.X)),
			"y":       sema.StringValue(strconv.Itoa(bar.Rect.Y + c.top())),
			"columns": sema.StringValue(strconv.Itoa(width)),
			"tabs":    c.records(c.paneTabs(bar, width)),
		})
	}
	return sema.RecordListValue(bars)
}

// paneBarMouse handles the pointer on a pane's row of tabs. A plain click is left to the focus ring, which reports
// the element's action. The middle button, the wheel, the right button and a drag of a tab are handled here.
func (c *Client) paneBarMouse(p *tml.Program, event tml.Mouse, over string) bool {
	c.hover = over
	id, onTab := paneTabID(over, paneTabPrefix)
	if event.Action == input.Wheel {
		// The wheel goes through the tabs of the row under it.
		if bar, ok := barAt(c.mux.View(c.session), event.X, event.Y-c.top()); ok && len(bar.Tabs) > 1 {
			at := 0
			for i, tab := range bar.Tabs {
				if tab.Shown {
					at = i
				}
			}
			step := 1
			if event.Button == input.WheelUp {
				step = -1
			}
			n := len(bar.Tabs)
			c.mux.ShowTab(c.session, bar.Tabs[((at+step)%n+n)%n].ID)
		}
		return true
	}
	if event.Action != input.Press || !onTab {
		return false
	}
	switch event.Button {
	case input.ButtonMiddle:
		c.act(p, actKillTab+tabKey(id))
		return true
	case input.ButtonRight:
		c.mux.ShowTab(c.session, id)
		c.paneMenu(under(event.X, event.Y+1))
		return true
	case input.ButtonLeft:
		c.drag = drag{kind: dragPaneTab, tab: id, startX: event.X, startY: event.Y - c.top()}
	}
	return false
}

// drop is where a dragged tab goes when the button comes up.
type drop struct {
	// target is the tab the dragged one lands on or beside: a pane's id, or a group's.
	target layout.ID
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
	if bar, ok := barAt(view, x, y); ok {
		d := drop{target: shownTab(bar), place: mux.PlaceTab, index: -1, zone: bar.Rect}
		for i, tab := range bar.Tabs {
			for _, target := range c.view.UI().Targets() {
				t := target.Rect
				if target.ID == paneTabPrefix+tabKey(tab.ID) && x < t.X+t.W {
					d.index = i
					return d, true
				}
			}
		}
		return d, true
	}
	for _, pane := range view.Panes {
		r := pane.Rect
		if !r.Contains(x, y) {
			continue
		}
		d := drop{target: layout.ID(pane.Pane.ID), place: mux.PlaceTab, index: -1, zone: r}
		inner := r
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
	moved, tab := d.moved, d.tab
	c.drag = drag{}
	if !moved {
		// The press was a click, and the ring reports it.
		return false
	}
	if event.Y < 0 {
		// The tab left the window for the bars: it is a window of its own, here or in the session it was let go on.
		to := c.session
		if s := c.groupAt(event.X, event.Y+c.top()); s != nil {
			to = s
		}
		c.report(p, c.mux.Unnest(c.session, tab, to))
		return true
	}
	if to, ok := c.dropAt(event.X, event.Y); ok {
		c.report(p, c.mux.MoveGroup(c.session, tab, to.target, to.place, to.index))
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
func (c *Client) tabList(shown layout.ID, where spot) {
	bar, ok := barOf(c.mux.View(c.session), shown)
	if !ok {
		return
	}
	items := make([]menuItem, 0, len(bar.Tabs))
	for _, tab := range bar.Tabs {
		// A tab that shows has no mark of what nobody saw, as on its row.
		asks := statusNeed(tab.Status, tab.Bell && !tab.Shown, tab.Activity && !tab.Shown)
		items = append(items, item(listed(asks, paneTabLabel(tab.Pane.Info())), actSelectTab+tabKey(tab.ID)))
	}
	c.openMenu("tabs", where, items)
}

// tabItems act on the tab in focus: a new one beside it, the ones beside it, and a place of its own.
func (c *Client) tabItems() []menuItem {
	items := []menuItem{item("New tab", "new-tab")}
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
		if at, ok := keyTab(arg); ok {
			c.report(p, c.mux.NewTabBeside(s, at, mux.Spawn{}))
			break
		}
		c.report(p, c.mux.NewTab(s, nil, mux.Spawn{}))
	case "select-tab":
		if tab, ok := keyTab(arg); ok {
			c.mux.ShowTab(s, tab)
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
	case "kill-tab", "really-kill-tab":
		tab, ok := keyTab(arg)
		if !ok {
			break
		}
		// A group ends the program of each of its panes, so it asks about all of them.
		if name == "kill-tab" && c.askToClose(c.mux.TabRunning(s, tab), "really-kill-tab:"+arg, where) {
			break
		}
		c.mux.KillTab(s, tab)
	case "split-tab":
		if pane := c.mux.ActivePane(s); pane != nil {
			c.report(p, c.mux.MoveTab(s, pane, pane, places[arg], 0))
		}
	case "tabs":
		if shown, ok := keyTab(arg); ok {
			c.tabList(shown, where)
		}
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
		// The cell asks for the most that a cell behind it asks for, so nothing that rang hides.
		most := needNone
		for i, tab := range all {
			if i < first || i > last {
				most = max(most, tab.need)
			}
		}
		shown = append(shown, asking(more(hidden), most))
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
