// update.go holds what the client does with each message of its program.

package ui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/input"
)

// Update takes one message. It keeps every key and pointer event that belongs to a pane or to a command. It
// leaves the view's own controls to the focus ring.
func (c *Client) Update(p *tml.Program, msg tml.Msg) bool {
	// Whatever the message changed, the terminal hears of it once the message is dealt with.
	defer c.sync(p)
	if c.heard(p, msg) {
		return false
	}
	switch msg := msg.(type) {
	case tml.Key, tml.Paste:
		c.input()
		c.touched = true
	case tml.Mouse:
		c.input()
		c.touched = c.touched || msg.Action != input.Motion
	case tml.Event:
		c.touched = true
	}
	switch msg := msg.(type) {
	case tml.Resize:
		c.width, c.height = msg.Width, msg.Height
		c.attach()
	case tml.Key:
		return c.key(p, msg)
	case tml.Paste:
		if c.overlay() != "" {
			return false
		}
		if pane := c.mux.ActivePane(c.session); pane != nil {
			c.paste(pane, msg.Text)
		}
		return true
	case tml.Mouse:
		return c.mouse(p, msg)
	case tml.Event:
		c.event(p, msg)
	case endedMsg:
		c.ended(p, msg.session)
	case clipboardMsg:
		c.clip = msg.text
		p.Copy(msg.text)
	case clipAskMsg:
		c.askClipboard(p, msg.pane)
		p.Unchanged()
	case disarmMsg:
		c.disarm()
	case menuRestMsg:
		// The pointer stopped on a line it crossed on the way to a submenu, so the line takes the mark now.
		if c.menu == nil || c.menu != msg.menu || !c.menu.Rest() {
			p.Unchanged()
		}
	case bellMsg:
		p.Bell()
		p.Unchanged()
	case notifyMsg:
		c.notified(p, msg)
	case mirroredMsg:
		c.mirrored(p, msg)
	case remoteListMsg:
		c.remoteListed(p, msg)
	case tickMsg:
		c.lit = !c.lit
	case closeMsg:
		c.quit(p, msg.why)
	}
	return false
}

// ended moves the client off a session that ended, to the nearest tab. That
// is the next session of its host on the session row, else the one before it.
func (c *Client) ended(p *tml.Program, s *mux.Session) {
	if s != c.session {
		return
	}
	next := c.nearest(s)
	if next == nil {
		c.quit(p, SessionEnded)
		return
	}
	c.show(next)
}

// nearest is the session that takes the place of a session that ended, or nil when no session is left. The
// multiplexer lists the session no more, so its place comes from the list of the last frame.
func (c *Client) nearest(s *mux.Session) *mux.Session {
	at := slices.IndexFunc(c.listed, func(info mux.SessionInfo) bool { return info.ID == s.ID })
	if at < 0 {
		for _, info := range c.mux.List() {
			if found := c.sessionByID(info.ID); found != nil && found != s {
				return found
			}
		}
		return nil
	}
	host := c.listed[at].On
	var after, before []mux.SessionInfo
	for i, info := range c.listed {
		if i > at {
			after = append(after, info)
		} else if i < at {
			before = append([]mux.SessionInfo{info}, before...)
		}
	}
	// The order to look in: the host's own sessions on each side, then the cells of the other hosts on each side.
	for _, own := range []bool{true, false} {
		for _, side := range [][]mux.SessionInfo{after, before} {
			for _, info := range side {
				if (info.On == host) != own {
					continue
				}
				if own {
					if found := c.sessionByID(info.ID); found != nil {
						return found
					}
					continue
				}
				if on := c.onHostOf(info.On); len(on) > 0 {
					return c.sessionByID(c.lastShown(info.On, on))
				}
			}
		}
	}
	for _, info := range c.mux.List() {
		if found := c.sessionByID(info.ID); found != nil && found != s {
			return found
		}
	}
	return nil
}

// key routes one key press.
func (c *Client) key(p *tml.Program, key tml.Key) bool {
	if key.Action == input.Release || key.Modifier() {
		// Only a program that asked for such keys reads them, and nothing here acts on one.
		if pane := c.mux.ActivePane(c.session); pane != nil && c.overlay() == "" && !c.prefix {
			pane.Key(key)
		}
		p.Unchanged()
		return true
	}
	name := key.String()
	switch c.overlay() {
	case "prompt", "form":
		if name == "esc" {
			c.closeOverlay()
			return true
		}
		// The field edits itself through the focus ring, and enter comes back as its action.
		return false
	case "menu":
		c.menuKey(p, name)
		return true
	case "help":
		c.closeOverlay()
		return true
	}
	hadPrefix := c.prefix
	if c.prefix {
		// A prefix kept on for a repeat only takes a key that repeats. Any other key is typed as usual.
		repeating := c.cancelArmed != nil
		c.disarm()
		if !repeating || repeats(name) {
			if c.command(p, key) {
				c.arm(p)
			}
			return true
		}
	}
	if name == prefixKey {
		c.prefix = true
		return true
	}
	if action := directAction(key); action != "" {
		c.act(p, action)
		return true
	}
	pane := c.mux.ActivePane(c.session)
	if pane == nil {
		return true
	}
	if pane.Info().Offset > 0 && c.scrollKey(pane, name) {
		return true
	}
	if c.pageKey(pane, name) {
		return true
	}
	status, _ := pane.Status()
	changed := c.typeKey(pane, key)
	if status.Waits() && answers(status, name) {
		c.answered(pane)
		return true
	}
	if !changed && !hadPrefix {
		// A typed key changes nothing the client draws. What the program answers is pane output, with a frame of its own.
		p.Unchanged()
	}
	return true
}

// pageKey keeps the page keys of a pane that shows its live screen. They move
// through the history, so page down has nothing to do there, and a shell that
// got it would print a tilde.
func (c *Client) pageKey(pane *mux.Pane, name string) bool {
	if name != "pgup" && name != "pgdown" || pane.Modes().AltScreen {
		return false
	}
	if name == "pgup" {
		pane.Scroll(max(1, pane.Info().Rows-1))
	}
	return true
}

// arm keeps the prefix on for a moment, so a repeatable key can follow without it.
func (c *Client) arm(p *tml.Program) {
	c.prefix = true
	c.cancelArmed = p.After(repeatTime, disarmMsg{})
}

func (c *Client) disarm() {
	c.prefix = false
	if c.cancelArmed != nil {
		c.cancelArmed()
		c.cancelArmed = nil
	}
}

// scrollKey moves a scrolled-back view. It reports false for a key that is not a scroll key. This then goes to
// the program and returns the view to the live screen.
func (c *Client) scrollKey(pane *mux.Pane, name string) bool {
	info := pane.Info()
	page := max(1, info.Rows-1)
	switch name {
	case "up", "k":
		pane.Scroll(1)
	case "down", "j":
		pane.Scroll(-1)
	case "pgup", "ctrl+b":
		pane.Scroll(page)
	case "pgdown", "ctrl+f", "space":
		pane.Scroll(-page)
	case "ctrl+u":
		pane.Scroll(page / 2)
	case "ctrl+d":
		pane.Scroll(-page / 2)
	case "home", "g":
		pane.ScrollTo(info.History)
	case "end", "G", "q", "esc", "enter":
		pane.ScrollTo(0)
	default:
		return false
	}
	return true
}

// menuKey moves through an open menu and its submenus. A key the menu has no use for closes it.
func (c *Client) menuKey(p *tml.Program, name string) {
	if c.logKey(name) {
		return
	}
	picked, taken := c.menu.Key(name)
	switch {
	case picked != nil:
		c.pick(p, *picked)
	case !taken:
		c.closeOverlay()
	}
}

// event takes what the focus ring made of an input value: a click on a bar element or a wheel turn over one.
// This also covers a right click, or an edit of the prompt.
func (c *Client) event(p *tml.Program, event tml.Event) {
	switch event.Kind {
	case tml.Activated:
		c.activated(p, event)
	case tml.Changed:
		if c.ask != nil && event.ID == "prompt-input" {
			c.ask.value, c.ask.cursor = event.Value, event.Cursor
		}
		c.formChanged(event)
	case tml.Scrolled:
		if c.menu != nil {
			// The wheel moves a menu with more lines than rows.
			c.menu.Scroll(event)
			return
		}
		// The wheel over the window row turns through the windows.
		if onWindowRow(event.ID) {
			c.mux.StepWindow(c.session, event.Delta)
		}
		// The wheel over the group row turns through the sessions.
		if onGroupRow(event.ID) {
			c.stepGroup(event.Delta)
		}
	case tml.Menu:
		c.contextMenu(p, event)
	}
}

// activated runs the action of the element that was clicked.
func (c *Client) activated(p *tml.Program, event tml.Event) {
	if event.Action == "prompt" {
		if ask := c.ask; ask != nil {
			c.closeOverlay()
			ask.accept(p, ask.value)
		}
		return
	}
	if c.form != nil {
		c.formActivated(p, event)
		return
	}
	if c.menu != nil {
		// A click on a line with a submenu keeps the menu open, and a click on a border picks nothing.
		if picked, taken := c.menu.Activate(event); taken {
			if picked != nil {
				c.pick(p, *picked)
			}
			return
		}
	}
	if event.Action == "" || c.overlay() != "" {
		return
	}
	// A menu the action opens goes under the element that was clicked.
	if target, ok := c.view.UI().Target(event.ID); ok {
		c.anchorX, c.anchorY, c.anchored = target.Rect.X, target.Rect.Y+target.Rect.H, true
		defer func() { c.anchored = false }()
	}
	c.act(p, event.Action)
}

// contextMenu opens the menu of the bar element under a right click.
func (c *Client) contextMenu(p *tml.Program, event tml.Event) {
	target, ok := c.view.UI().Target(event.ID)
	if !ok {
		return
	}
	// The menu opens under the element, so the element stays in view.
	where := under(target.Rect.X+max(0, event.X), target.Rect.Y+target.Rect.H)
	switch {
	case strings.HasPrefix(event.ID, tabPrefix):
		index, err := strconv.Atoi(strings.TrimPrefix(event.ID, tabPrefix))
		if err == nil {
			c.windowMenu(index, where)
		}
	case event.ID == idSession:
		// The cell of another host is that host's, on screen as off screen.
		if c.shownHost() != "" {
			c.cellMenu(c.session, where)
		} else {
			c.sessionMenu(p, where)
		}
	case event.ID == idMore:
		c.windowList(where)
	case event.ID == idMainMenu:
		c.mainMenu(p, where)
	case event.ID == idNewGroup, event.ID == "bar-groups":
		c.rowMenu(where)
	case event.ID == idMoreGroup, event.ID == idHostMore:
		c.sessionMenu(p, where)
	case c.groupCell(event.ID) != nil:
		c.cellMenu(c.groupCell(event.ID), where)
	case c.hostTab(event.ID) != nil:
		if s := c.hostTab(event.ID); s == c.session {
			c.sessionMenu(p, where)
		} else {
			c.groupMenu(s, where)
		}
	}
}
