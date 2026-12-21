// bar.go holds what the view is drawn from: the window tabs, the buttons, and the information row.

package ui

import (
	"os"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/cell"
	"github.com/wow-look-at-my/tml/sema"
)

// chip is one clickable cell of the window row. tip is what it says when the pointer rests on it.
type chip struct {
	id, action, label, look, tip string
	// close is the cell that closes a tab's window. A chip that is not a tab has none.
	close closer
	// mark is what a tab draws in the cell before its close cell, or nothing for a blank there.
	mark string
	// need is what the cell asks for the user. A "+N …" cell takes the most of the cells it stands for.
	need need
}

// closer is the cell at the end of a tab that closes the tab's window.
type closer struct {
	id, action, look, tip string
}

func (c chip) record() map[string]sema.Value {
	fields := map[string]sema.Value{
		"id":     sema.StringValue(c.id),
		"action": sema.StringValue(c.action),
		"label":  sema.StringValue(c.label),
		"look":   sema.StringValue(c.look),
		"tip":    sema.StringValue(c.tip),
	}
	if c.close.action != "" {
		fields["closeId"] = sema.StringValue(c.close.id)
		fields["closeAction"] = sema.StringValue(c.close.action)
		fields["closeLook"] = sema.StringValue(c.close.look)
		fields["closeTip"] = sema.StringValue(c.close.tip)
		fields["mark"] = sema.StringValue(c.mark)
		fields["blank"] = sema.BoolValue(c.mark == "")
	}
	return fields
}

// records is the cells as the screen reads them. A cell that asks for the user takes its lit look on every other
// second, so it flashes.
func (c *Client) records(chips []chip) sema.Value {
	items := make([]map[string]sema.Value, 0, len(chips))
	for _, cell := range chips {
		if c.lit && lights(cell.look) {
			cell.look += ".lit"
		}
		items = append(items, cell.record())
	}
	return sema.RecordListValue(items)
}

// lights reports a look that flashes: that of a tab or of a cell of the group row that asks for the user.
func lights(look string) bool { return look == "tab.alert" || look == "chip.group.alert" }

// width is the cells a chip takes: its label, a cell of padding on each side, and the close cell with its gap.
func (c chip) width() int {
	width := cell.Width(c.label) + 2
	if c.close.action != "" {
		width += 2
	}
	return width
}

// The ids and actions of the bar's own elements.
const (
	tabPrefix   = "tab-"
	closePrefix = "close-"
	actSelect   = "select-window:"
	actKill     = "kill-window:"
	idNewWindow = "new-window"
	idMore      = "tabs-more"
	idMainMenu  = "main-menu"
	idZoom      = "zoom"
	idDetach    = "detach"
	idRisk      = "risk"
)

// riskChip is the cell that warns while something can end the server and every session at once. A click runs the
// command that ends the risk.
func (c *Client) riskChip() (chip, bool) {
	if c.risk != nil {
		if risk := c.risk(); risk != "" {
			return chip{
				id: idRisk, action: "shield", label: "⚠", look: "chip.risk",
				tip: "At risk: " + risk + ". Run nothing you care about in gmux until `gmux server shield` ran one time on this machine. Click to run it",
			}, true
		}
	}
	// The server of this machine is safe. The gmux of a host a session is on can still be at risk.
	if c.hosts != nil {
		for _, far := range c.hosts.Risks() {
			return chip{
				id: idRisk, action: "shield:" + far.Host, label: "⚠ " + far.Host, look: "chip.risk",
				tip: "At risk on " + far.Host + ": " + far.Risk + ". Run nothing you care about on " + far.Host +
					" until `gmux server shield` ran one time there. Click to run it there",
			}, true
		}
	}
	return chip{}, false
}

// shieldHost runs the command that ends the risk of a host on that host, in a session of its own. This happens
// where sudo can ask for the password.
func (c *Client) shieldHost(p *tml.Program, name string) {
	for _, far := range c.hosts.Risks() {
		if far.Host != name || far.Shield == "" {
			continue
		}
		next, err := c.mux.NewSession(mux.SessionOptions{
			Cols: c.width, Rows: max(1, c.height-c.bars()), Like: c.session,
			Spawn: mux.Spawn{Host: name, Command: []string{"/bin/sh", "-c", far.Shield}},
		})
		if c.report(p, err) {
			c.show(next)
		}
		return
	}
}

// newWindow is the cell after the last tab.
var newWindow = chip{id: idNewWindow, action: "new-window", label: "+", tip: "New window"}

// buttons are the cells at the right end of the window row. They act on this client's own view of the session,
// the way the buttons at the corner of a desktop window do. The zoom cell is there only when it does something:
// when the window has more than one pane.
func (c *Client) buttons(info mux.SessionInfo) []chip {
	var cells []chip
	if risk, ok := c.riskChip(); ok {
		cells = append(cells, risk)
	}
	if next, ok := c.autoNextChip(); ok {
		cells = append(cells, next)
	}
	if alert, ok := c.alertChip(); ok {
		cells = append(cells, alert)
	}
	if typing, ok := c.typingChip(); ok {
		cells = append(cells, typing)
	}
	for _, w := range info.Windows {
		if !w.Active || w.Panes < 2 {
			continue
		}
		zoom := chip{id: idZoom, action: "zoom", label: "□", tip: "Zoom: give the pane in focus the whole window"}
		if w.Zoomed {
			zoom.label, zoom.tip = "❐", "Zoomed. Click to show every pane of the window again"
		}
		cells = append(cells, zoom)
	}
	cells = append(cells, chip{
		id: idDetach, action: "detach", label: "─",
		tip: "Detach: leave gmux. The session and its programs keep running, and gmux session attach comes back to them",
	})
	for i := range cells {
		look := cells[i].look
		if look == "" {
			look = "chip"
		}
		cells[i].look = c.look(cells[i].id, look)
	}
	return cells
}

// look picks a chip's style: the given, or the hover style while the pointer
// is on it.
func (c *Client) look(id, style string) string {
	if c.hover != id {
		return style
	}
	switch style {
	case "tab", "chip", "close", "chip.group", "chip.alert":
		return style + ".hover"
	}
	return style
}

// windowNumber is the number a user knows a window by.
func windowNumber(index int) int { return index + 1 }

// numberedWindow is the window a digit key names.
func numberedWindow(digit int) int { return (digit + 9) % 10 }

// tabMark is the mark for what happened in a window nobody looks at.
func tabMark(w mux.WindowInfo) string { return windowNeed(w).mark() }

// tabLabel is what a window's tab says: its number, its name, and the other hosts its programs run on.
func tabLabel(w mux.WindowInfo) string {
	label := strconv.Itoa(windowNumber(w.Index)) + ":" + w.Name
	// A window whose program has not started yet is named after its host, and says it once.
	if len(w.Hosts) > 0 && (len(w.Hosts) > 1 || w.Hosts[0] != w.Name) {
		label += "@" + strings.Join(w.Hosts, ",")
	}
	if w.Zoomed {
		label += " Z"
	}
	return label
}

// tabs is the window row's tabs, cut to the room the row has. The tabs that do not fit stand behind one cell that
// opens the list of all windows, and the active window always shows.
func (c *Client) tabs(info mux.SessionInfo, room int) []chip {
	all := make([]chip, 0, len(info.Windows))
	active := 0
	for i, w := range info.Windows {
		style := "tab"
		switch {
		case c.drag.kind == dragTab && c.drag.moved && c.drag.index == w.Index:
			style = "tab.drag"
		case w.Active:
			style, active = "tab.active", i
		case windowNeed(w) >= needAlert:
			style = "tab.alert"
		case windowNeed(w) != needNone:
			style = "tab.busy"
		case w.Stale:
			style = "tab.stale"
		}
		n, number := strconv.Itoa(w.Index), strconv.Itoa(windowNumber(w.Index))
		id, closeID, kills := tabPrefix+n, closePrefix+n, actKill+n
		tip := "Window " + number + ". Click to show it, click it again to rename it. Drag it along the row, to a " +
			"session, or onto a pane: the middle makes it a tab there, an edge splits"
		all = append(all, chip{
			id: id, action: actSelect + n, label: tabLabel(w), mark: tabMark(w), look: c.look(id, style), tip: tip,
			need: windowNeed(w),
			close: closer{
				id: closeID, action: kills, look: c.look(closeID, "close"),
				tip: "Close window " + number + " and end its programs",
			},
		})
	}
	return fitChips(all, active, room, func(hidden int) chip {
		return chip{
			id: idMore, action: "windows", label: "+" + strconv.Itoa(hidden) + " …", look: c.look(idMore, "tab"),
			tip: "The windows with no room on the row. Click for the list",
		}
	})
}

// menuWidth is the cells the menu cell takes at the left end of the window row.
const menuWidth = 3

// dirLeast is the room the working directory keeps on the bar while anything else can still give way.
const dirLeast = 24

// home is the user's home directory, which a path on the bar abbreviates.
var home = os.Getenv("HOME")

// shortDir writes a directory the way a prompt does.
func shortDir(dir string) string {
	if home != "" && (dir == home || strings.HasPrefix(dir, home+"/")) {
		return "~" + dir[len(home):]
	}
	return dir
}

// sessionLabel is what the session cell says, and its tooltip. A mirror names its host.
func sessionLabel(info mux.SessionInfo) (label, tip string) {
	if info.Host == "" {
		return info.Name, "This session. Click for the list of sessions"
	}
	return info.Name + " @" + info.Host, "This session runs on " + info.Host + ". Click for the list of sessions"
}

// Props is what the view draws from.
func (c *Client) Props() tml.Props {
	c.listed = c.mux.List()
	info, _ := c.mux.Info(c.session)
	actions := c.buttons(info)
	plus := newWindow
	plus.look = c.look(plus.id, "chip")
	// The group row also holds the menu cell and the client's own cells.
	taken := menuWidth
	for _, b := range actions {
		taken += b.width()
	}
	view := c.mux.View(c.session)
	windows := append(c.tabs(info, c.width-plus.width()), plus)
	props := tml.Props{
		"groups":   c.records(c.groups(c.width - taken)),
		"menuLook": sema.StringValue(c.look(idMainMenu, "chip")),
		"tabs":     c.records(windows),
		"paneBars": c.paneBars(view),
		"actions":  c.records(actions),
		"mode":     sema.StringValue(c.mode()),
		"clock":    sema.StringValue(c.clock()),
	}
	if pane := c.mux.ActivePane(c.session); pane != nil {
		p := pane.Info()
		dir := shortDir(p.Dir)
		props["dir"] = sema.StringValue(dir)
		// The directory's column takes room ahead of the gap beside it, up to what the directory needs.
		need := cell.Width(dir) + 2
		props["infoColumns"] = sema.StringValue("auto,auto,1000*[" + strconv.Itoa(min(need, dirLeast)) + ".." +
			strconv.Itoa(need) + "],auto,auto,auto,auto,*,auto,auto,auto,auto,auto")
		c.hostProps(props, p)
		c.pullProps(props, p)
		props["command"] = sema.StringValue(p.Command)
		if p.Exited {
			status, look := "✓", "ok"
			if p.Exit != 0 {
				status, look = "✗ "+strconv.Itoa(p.Exit), "failed"
			}
			props["status"] = sema.StringValue(status)
			props["statusLook"] = sema.StringValue(look)
		}
		props["size"] = sema.StringValue(strconv.Itoa(p.Cols) + "×" + strconv.Itoa(p.Rows))
	}
	c.logProps(props)
	if c.stats != nil {
		bar := c.stats.Bar()
		props["cpu"] = sema.StringValue(bar.CPU)
		props["cpuHistory"] = sema.ListValue(bar.CPUHistory)
		props["mem"] = sema.StringValue(bar.Mem)
		props["net"] = sema.StringValue(bar.Net)
		props["gpu"] = sema.StringValue(bar.GPU)
		c.statsProps(props)
	}
	c.hostRowProps(props)
	c.overlayProps(props)
	return props
}

// mode names what the keys do now, when it is not the usual thing.
func (c *Client) mode() string {
	switch {
	case c.prefix:
		return "PREFIX"
	case c.heldGroup() != 0:
		return "MOVE"
	case c.holdsTab():
		// The row says where the held tab goes when the button comes up, where that is not under the pointer.
		if to := c.dropGroup(); to != nil {
			info, _ := c.mux.Info(to)
			return "MOVE TO " + info.Name
		}
		if c.drag.kind == dragPaneTab && c.drag.y < 0 {
			return "MOVE TO A NEW WINDOW"
		}
		return "MOVE"
	}
	if pane := c.mux.ActivePane(c.session); pane != nil && pane.Info().Offset > 0 {
		return "SCROLL"
	}
	return ""
}

func (c *Client) clock() string {
	if c.longClock {
		return c.now().Format("Mon 2 Jan 15:04:05")
	}
	return c.now().Format("15:04")
}
