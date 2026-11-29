// menu.go holds what is drawn over the window: the menu, the prompt and the help.

package ui

import (
	"strconv"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/sema"
)

type menuItem struct{ label, action string }

// menu is a list of actions opened at a cell of the screen.
type menu struct {
	title string
	x, y  int
	items []menuItem
	// hover is the item the keys or the pointer are on, or negative.
	hover int
	// first is the item on the menu's first row. It is past the start only while the menu has more items than rows.
	first int
}

// menuID is the id of the menu's element. The view's <Menu> sizes itself and stays on screen by itself.
const menuID = "menu"

// openMenu shows a menu at a cell.
func (c *Client) openMenu(title string, x, y int, items []menuItem) {
	c.menu = &menu{title: title, x: x, y: y, items: items, hover: -1}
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
}

// menuItemAt is the item of the open menu under a cell of the screen, or negative.
func (c *Client) menuItemAt(x, y int) int {
	target, ok := c.view.UI().Target(menuID)
	if !ok || x < target.Rect.X || x >= target.Rect.X+target.Rect.W {
		return -1
	}
	return c.menuItemOn(y - target.Rect.Y)
}

// pick runs an item of the open menu and closes the menu.
func (c *Client) pick(p *tml.Program, index int) {
	m := c.menu
	c.closeOverlay()
	if m != nil && index >= 0 && index < len(m.items) {
		c.act(p, m.items[index].action)
	}
}

// overlayProps adds what the menu, the prompt and the help draw from.
func (c *Client) overlayProps(props tml.Props) {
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

// windowMenu is the actions on one window, opened from its tab.
func (c *Client) windowMenu(index, x, y int) {
	n := strconv.Itoa(index)
	items := []menuItem{
		{"Rename…", "rename-window:" + n},
		{"Move left", "move-window:" + n + ":-1"},
		{"Move right", "move-window:" + n + ":1"},
		{"New window", "new-window"},
	}
	items = append(items, c.hostItems("new-window")...)
	items = append(items, menuItem{"Close", "kill-window:" + n})
	c.openMenu("window "+strconv.Itoa(windowNumber(index)), x, y, items)
}

// mainMenu is everything the session can do, opened from the menu cell of the window row. The bar keeps its
// clicks, so this menu is there when the program in a pane takes the pointer for itself.
func (c *Client) mainMenu(x, y int) {
	items := []menuItem{
		{"New window", "new-window"},
		{"Split right", "split-right"},
		{"Split down", "split-down"},
	}
	// The host picks of a new pane share one line, and so does what is done to
	// the pane in focus.
	if c.hosts != nil {
		items = append(items, menuItem{"On a host…", "spawn-menu"})
	}
	items = append(items,
		menuItem{"Pane…", "pane-menu"},
		menuItem{"Close pane", "kill-pane"},
		menuItem{"Rename window…", "rename-window"},
		menuItem{"Sessions…", "sessions"},
	)
	if c.hosts != nil {
		items = append(items, menuItem{"Hosts…", "hosts"})
	}
	items = append(items, menuItem{"Detach", "detach"})
	if c.stopServer != nil {
		items = append(items, menuItem{"Stop gmux…", "stop-menu"})
	}
	items = append(items, menuItem{"Keys…", "help"})
	c.openMenu("gmux", x, y, items)
}

// floatItems float a new pane, or float or tile the active one. A mirror of a tmux session has none: tmux has no
// floating pane.
func (c *Client) floatItems() []menuItem {
	if !c.mux.CanFloat(c.session) {
		return nil
	}
	view := c.mux.View(c.session)
	items := []menuItem{{"Float a new pane", "float"}}
	if !c.mux.Mirrored(c.session) {
		// The host of a mirror starts its own programs.
		items = append(items, c.hostItems("float")...)
	}
	for _, f := range view.Floats {
		if f.Active {
			return append(items, menuItem{"Tile this pane", "toggle-float"})
		}
	}
	// A zoomed window has more than one tiled pane, and a window keeps one.
	if len(view.Panes) > 1 || view.Zoomed {
		items = append(items, menuItem{"Float this pane", "toggle-float"})
	}
	return items
}

// moveItems move the pane in focus. tmux owns the panes of a mirror, and a mirror's pane stays where tmux has it.
func (c *Client) moveItems() []menuItem {
	if c.mux.Mirrored(c.session) {
		return nil
	}
	return []menuItem{{"Move to a new window", "move-pane"}, {"Move to…", "move-menu"}}
}

// paneMenu is the actions on the active pane, opened in the window, or from the main menu.
func (c *Client) paneMenu(x, y int) {
	zoom := "Zoom"
	if c.mux.View(c.session).Zoomed {
		zoom = "Show every pane"
	}
	items := []menuItem{
		{"Split right", "split-right"},
		{"Split down", "split-down"},
	}
	items = append(items, c.hostItems("split-right", "split-down")...)
	items = append(items, c.floatItems()...)
	items = append(items, c.moveItems()...)
	items = append(items, c.shareItems()...)
	items = append(items, c.typingItems()...)
	items = append(items, []menuItem{
		{zoom, "zoom"},
		{"Even out panes", "equalize"},
		{"Scroll back", "scroll"},
	}...)
	if c.clip != "" {
		items = append(items, menuItem{"Paste", "paste"})
	}
	items = append(items,
		menuItem{"Previous prompt", "prompt:-1"},
		menuItem{"Copy last output", "copy-output"},
		menuItem{"Close pane", "kill-pane"},
	)
	c.openMenu("pane", x, y, items)
}

// sessionMenu lists the sessions to switch to, and what can be done to this.
func (c *Client) sessionMenu(x, y int) {
	var items []menuItem
	for _, info := range c.mux.List() {
		label := info.Name + "  " + strconv.Itoa(len(info.Windows)) + " win"
		if info.ID == c.session.ID {
			label = "● " + label
		} else {
			label = "  " + label
		}
		items = append(items, menuItem{label, "switch-session:" + strconv.Itoa(info.ID)})
	}
	items = append(items, menuItem{"New session", "new-session"})
	items = append(items, c.hostItems("new-session")...)
	items = append(items,
		menuItem{"Rename…", "rename-session"},
		menuItem{"End this session…", "end-session"},
		menuItem{"Detach", "detach"},
	)
	c.openMenu("sessions", x, y, items)
}

// windowList lists every window of the session.
func (c *Client) windowList(x, y int) {
	info, _ := c.mux.Info(c.session)
	items := make([]menuItem, 0, len(info.Windows))
	for _, w := range info.Windows {
		items = append(items, menuItem{tabLabel(w) + tabMark(w), actSelect + strconv.Itoa(w.Index)})
	}
	c.openMenu("windows", x, y, items)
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
