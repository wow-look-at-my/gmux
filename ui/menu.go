// menu.go holds what is drawn over the window: the menu, the prompt and the help.

package ui

import (
	"strconv"
	"time"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/sema"
)

// menuItem is one line of a menu. It runs an action, or it opens a submenu.
type menuItem = tml.MenuItem

// item is a line that runs an action.
func item(label, action string) menuItem { return menuItem{Label: label, Action: action} }

// submenu is a line that opens more lines beside it.
func submenu(label string, items []menuItem) menuItem { return menuItem{Label: label, Items: items} }

// spot is where a menu opens: at a cell of the screen, or in the middle of the screen.
type spot struct {
	x, y int
	set  bool
}

// under is the cell a menu opens at.
func under(x, y int) spot { return spot{x: x, y: y, set: true} }

// menuID is the id of the first <Menu> of the open menu. tml places each menu, and names each submenu.
const menuID = "menu"

// openMenu shows a menu. Its submenus open beside it.
func (c *Client) openMenu(title string, where spot, items []menuItem) {
	c.menu = tml.NewCascade(c.view.UI(), menuID, title, items)
	if where.set {
		c.menu.At(where.x, where.y)
	}
	c.ask, c.form, c.help = nil, nil, false
}

// prompt asks for one line of text.
type prompt struct {
	title, value string
	cursor       int
	accept       func(p *tml.Program, value string)
}

// openPrompt asks for a line, starting from a value the user can edit.
func (c *Client) openPrompt(title, value string, accept func(p *tml.Program, value string)) {
	c.ask = &prompt{title: title, value: value, cursor: len([]rune(value)), accept: accept}
	c.menu, c.form, c.help = nil, nil, false
}

// closeOverlay takes away whatever is drawn over the window.
func (c *Client) closeOverlay() {
	c.menu, c.ask, c.form, c.help = nil, nil, nil, false
}

// menuRest is how long the pointer stays on a line before the line takes the mark.
const menuRest = 300 * time.Millisecond

// menuRestMsg says that the pointer stayed where it was in a menu.
type menuRestMsg struct{ menu *tml.Cascade }

// restMenu starts the wait of menuRest again after each move of the pointer, and drops it when no line waits.
func (c *Client) restMenu(p *tml.Program) {
	if c.cancelRest != nil {
		c.cancelRest()
		c.cancelRest = nil
	}
	if c.menu != nil && c.menu.Aiming() {
		c.cancelRest = p.After(menuRest, menuRestMsg{menu: c.menu})
	}
}

// pick closes the menu and runs the action of the line that was picked.
func (c *Client) pick(p *tml.Program, picked menuItem) {
	c.closeOverlay()
	c.act(p, picked.Action)
}

// overlayProps adds what the menu, the prompt and the help draw from.
func (c *Client) overlayProps(props tml.Props) {
	if c.menu != nil {
		props["menus"] = c.menu.Levels()
	}
	if a := c.ask; a != nil {
		props["promptOpen"] = sema.BoolValue(true)
		props["promptTitle"] = sema.StringValue(a.title)
		props["promptValue"] = sema.StringValue(a.value)
		props["promptCursor"] = sema.StringValue(strconv.Itoa(a.cursor))
	}
	c.formProps(props)
	if c.help {
		lines := make([]map[string]sema.Value, 0, len(bindings))
		for _, b := range bindings {
			if b.help == "" {
				continue
			}
			lines = append(lines, map[string]sema.Value{
				"key":  sema.StringValue("ctrl+b " + b.label()),
				"what": sema.StringValue(b.help),
			})
		}
		props["helpOpen"] = sema.BoolValue(true)
		props["help"] = sema.RecordListValue(lines)
	}
}

// mainMenu is everything the session can do, opened from the menu cell of the
// window row.
func (c *Client) mainMenu(p *tml.Program, where spot) {
	open := func() { c.openMenu("gmux", where, c.mainItems()) }
	open()
	c.askRemote(p, open)
}

// shieldLabel is the line that has root keep the out-of-memory killer off the server. sudo asks in a new window.
const shieldLabel = "Keep the memory killer off gmux…"

// mainItems are the lines of the main menu.
func (c *Client) mainItems() []menuItem {
	items := []menuItem{
		submenu("Window", c.windowItems(c.activeWindow())),
		submenu("Pane", c.paneItems()),
		submenu("Tab", c.tabItems()),
		submenu("Session", c.sessionItems()),
		submenu("Stopped panes", c.waitingItems()),
	}
	if c.hosts != nil {
		items = append(items, submenu("Hosts", c.hostsItems()))
	}
	items = append(items, item("Keyboard shortcuts", "help"))
	if c.shield != nil && c.shield() != nil {
		items = append(items, item(shieldLabel, "shield"))
	}
	if c.stopServer != nil {
		items = append(items, submenu("Stop gmux", c.stopItems()))
	}
	return items
}

// windowMenu is the actions on one window, opened from its tab.
func (c *Client) windowMenu(index int, where spot) {
	c.openMenu("window "+strconv.Itoa(windowNumber(index)), where, c.windowItems(index))
}

// windowItems make a window, and act on the window with an index.
func (c *Client) windowItems(index int) []menuItem {
	n := strconv.Itoa(index)
	items := []menuItem{item("New window", "new-window")}
	items = append(items, c.onHost("new-window")...)
	return append(items,
		item("Rename…", "rename-window:"+n),
		item("Move left", "move-window:"+n+":-1"),
		item("Move right", "move-window:"+n+":1"),
		item("Close window", "kill-window:"+n),
	)
}

// floatItems float a new pane, or float or tile the active one. A mirror of a tmux session has none: tmux has no
// floating pane.
func (c *Client) floatItems() []menuItem {
	if !c.mux.CanFloat(c.session) {
		return nil
	}
	view := c.mux.View(c.session)
	items := []menuItem{item("Float a new pane", "float")}
	if !c.mux.Mirrored(c.session) {
		// The host of a mirror starts its own programs.
		items = append(items, c.onHost("float")...)
	}
	for _, f := range view.Floats {
		if f.Active {
			return append(items, item("Tile this pane", "toggle-float"))
		}
	}
	// A zoomed window has more than one tiled pane, and a window keeps one.
	if len(view.Panes) > 1 || view.Zoomed {
		items = append(items, item("Float this pane", "toggle-float"))
	}
	return items
}

// moveItems move the pane in focus. tmux owns the panes of a mirror, and a mirror's pane stays where tmux has it.
func (c *Client) moveItems() []menuItem {
	if c.mux.Mirrored(c.session) {
		return nil
	}
	return []menuItem{submenu("Move to", c.destinations("move-pane"))}
}

// paneMenu is the actions on the active pane, opened in the window.
func (c *Client) paneMenu(where spot) {
	c.openMenu("pane", where, c.paneItems())
}

// paneItems act on the pane in focus. They go from a new pane, through where this pane is and what it shows, to
// its end.
func (c *Client) paneItems() []menuItem {
	zoom := "Zoom"
	if c.mux.View(c.session).Zoomed {
		zoom = "Show every pane"
	}
	items := []menuItem{item("Split right", "split-right")}
	items = append(items, c.onHost("split-right")...)
	items = append(items, item("Split down", "split-down"))
	items = append(items, c.onHost("split-down")...)
	items = append(items, c.floatItems()...)
	items = append(items, item(zoom, "zoom"), item("Even out panes", "equalize"))
	items = append(items, c.moveItems()...)
	items = append(items, c.shareItems()...)
	items = append(items, c.typingItems()...)
	items = append(items,
		item("Scroll back", "scroll"),
		item("Previous prompt", "prompt:-1"),
		item("Copy last output", "copy-output"),
	)
	if c.clip != "" {
		items = append(items, item("Paste", "paste"))
	}
	return append(items, item("Close pane", "kill-pane"))
}

// sessionMenu lists the sessions to switch to, and what can be done to this.
func (c *Client) sessionMenu(p *tml.Program, where spot) {
	open := func() { c.openMenu("sessions", where, c.sessionItems()) }
	open()
	c.askRemote(p, open)
}

// sessionItems are every session, the sessions of the hosts that are up, and the actions on the session on screen.
func (c *Client) sessionItems() []menuItem {
	var items []menuItem
	for _, info := range c.mux.List() {
		label, _ := sessionLabel(info)
		label += "  " + strconv.Itoa(len(info.Windows)) + " win"
		if mark := sessionNeed(info).mark(); mark != "" {
			label += " " + mark
		}
		if info.ID == c.session.ID {
			label = "● " + label
		} else {
			label = "  " + label
		}
		items = append(items, item(label, "switch-session:"+strconv.Itoa(info.ID)))
	}
	items = append(items, c.remoteItems()...)
	items = append(items, item("New session", "new-session"))
	items = append(items, c.onHost("new-session")...)
	if c.hosts != nil {
		items = append(items, item("Connect to a host…", "host-open"))
	}
	return append(items,
		item("Rename this session…", "rename-session"),
		submenu("Move this session", []menuItem{item("Left", "move-session:-1"), item("Right", "move-session:1")}),
		item("Size to this terminal", "fit-session"),
		c.endItem(c.session, "kill-session"),
		item("Detach", "detach"),
	)
}

// endItem is the line that closes a session. The programs of a local session end with it, so that line is a step
// away. A mirror ends nothing: its programs keep running on the host.
func (c *Client) endItem(s *mux.Session, action string) menuItem {
	if c.mux.Mirrored(s) {
		return item("Disconnect", action)
	}
	return submenu("End this session", []menuItem{item("End the session and its programs", action)})
}

// stopItems end the server. Every session ends with it, so the lines are a step away from the main menu.
func (c *Client) stopItems() []menuItem {
	items := []menuItem{item("End every program", "stop-server")}
	if c.hosts != nil {
		items = append(items, item("Keep the programs on other hosts", "stop-server:keep"))
	}
	return items
}

// windowList lists every window of the session.
func (c *Client) windowList(where spot) {
	info, _ := c.mux.Info(c.session)
	items := make([]menuItem, 0, len(info.Windows))
	for _, w := range info.Windows {
		items = append(items, item(tabLabel(w)+tabMark(w), actSelect+strconv.Itoa(w.Index)))
	}
	c.openMenu("windows", where, items)
}

// sessionByID is the session with an id, among those that still run.
func (c *Client) sessionByID(id int) *mux.Session {
	for _, info := range c.mux.List() {
		if info.ID == id {
			if s, err := c.mux.Find(info.Name); err == nil {
				return s
			}
		}
	}
	return nil
}
