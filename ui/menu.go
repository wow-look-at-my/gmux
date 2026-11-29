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

<<<<<<< HEAD
// item is a line that runs an action.
func item(label, action string) menuItem { return menuItem{Label: label, Action: action} }

// submenu is a line that opens more lines beside it.
func submenu(label string, items []menuItem) menuItem { return menuItem{Label: label, Items: items} }

// spot is where a menu opens: at a cell of the screen, or in the middle of the screen.
type spot struct {
	x, y int
	set  bool
=======
// menu is a list of actions opened at a cell of the screen.
type menu struct {
	title string
	x, y  int
	items []menuItem
	// hover is the item the keys or the pointer are on, or negative.
	hover int
	// first is the item on the menu's first row. It is past the start only while the menu has more items than rows.
	first int
>>>>>>> origin/master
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

<<<<<<< HEAD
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
=======
// menuRows is how many items the open menu has room to show. A menu no frame has drawn yet shows them all.
func (c *Client) menuRows() int {
	if c.menu == nil {
		return 0
	}
	if target, ok := c.view.UI().Target(menuID); ok && target.Rect.H > 2 {
		return min(len(c.menu.items), target.Rect.H-2)
	}
	return len(c.menu.items)
}

// scrollMenu moves the open menu's first shown item by some items, and holds it between the ends.
func (c *Client) scrollMenu(by int) {
	m := c.menu
	m.first = max(0, min(m.first+by, len(m.items)-c.menuRows()))
}

// revealItem scrolls the open menu so that its marked item shows.
func (c *Client) revealItem() {
	m, rows := c.menu, c.menuRows()
	switch {
	case m.hover < 0:
	case m.hover < m.first:
		m.first = m.hover
	case m.hover >= m.first+rows:
		m.first = m.hover - rows + 1
	}
}

// menuItemOn is the item on a row of the open menu's box, or negative.
func (c *Client) menuItemOn(row int) int {
	if c.menu == nil || row < 1 || row > c.menuRows() {
		return -1
	}
	return c.menu.first + row - 1
>>>>>>> origin/master
}

// pick closes the menu and runs the action of the line that was picked.
func (c *Client) pick(p *tml.Program, picked menuItem) {
	c.closeOverlay()
	c.act(p, picked.Action)
}

// overlayProps adds what the menu, the prompt and the help draw from.
func (c *Client) overlayProps(props tml.Props) {
<<<<<<< HEAD
	if c.menu != nil {
		props["menus"] = c.menu.Levels()
=======
	if m := c.menu; m != nil {
		labels := make([]string, len(m.items))
		for i, item := range m.items {
			labels[i] = item.label
		}
		props["menuOpen"] = sema.BoolValue(true)
		props["menuTitle"] = sema.StringValue(m.title)
		props["menuX"] = sema.StringValue(strconv.Itoa(m.x))
		props["menuY"] = sema.StringValue(strconv.Itoa(m.y))
		props["menuItems"] = sema.ListValue(labels)
		props["menuSelected"] = sema.StringValue(strconv.Itoa(m.hover))
		props["menuFirst"] = sema.StringValue(strconv.Itoa(m.first))
>>>>>>> origin/master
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

// mainMenu is everything the session can do, opened from the menu cell of the window row. The bar keeps its
// clicks, so this menu is there when the program in a pane takes the pointer for itself. Each line is one thing
// the lines under it act on.
func (c *Client) mainMenu(where spot) {
	items := []menuItem{
		submenu("Window", c.windowItems(c.activeWindow())),
		submenu("Pane", c.paneItems()),
		submenu("Session", c.sessionItems()),
	}
	if c.hosts != nil {
		items = append(items, submenu("Hosts", c.hostsItems()))
	}
	items = append(items, item("Keyboard shortcuts", "help"))
	if c.stopServer != nil {
		items = append(items, submenu("Stop gmux", c.stopItems()))
	}
	c.openMenu("gmux", where, items)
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
func (c *Client) sessionMenu(where spot) {
	c.openMenu("sessions", where, c.sessionItems())
}

// sessionItems are every session, and the actions on the session on screen.
func (c *Client) sessionItems() []menuItem {
	var items []menuItem
	for _, info := range c.mux.List() {
		label := info.Name + "  " + strconv.Itoa(len(info.Windows)) + " win"
		if info.ID == c.session.ID {
			label = "● " + label
		} else {
			label = "  " + label
		}
		items = append(items, item(label, "switch-session:"+strconv.Itoa(info.ID)))
	}
	items = append(items, item("New session", "new-session"))
	items = append(items, c.onHost("new-session")...)
	return append(items,
		item("Rename this session…", "rename-session"),
		// The programs of a session end with it, so the line that ends one is a step away.
		submenu("End this session", []menuItem{item("End the session and its programs", "kill-session")}),
		item("Detach", "detach"),
	)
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
