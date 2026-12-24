// bindings.go holds the keys that follow the prefix, and the actions the keys, the bars and the menus all name.

package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/input"
)

// prefixKey is the key that says the next key is a command.
const prefixKey = "ctrl+b"

// repeatTime is how long a repeatable key may follow another without the prefix.
const repeatTime = 600 * time.Millisecond

// scrollStep is how many lines one notch of the wheel moves.
const scrollStep = 3

// binding is one key that follows the prefix.
type binding struct {
	key    string
	action string
	// help says what the key does. A binding with none is left out of the help.
	help string
	// repeat lets the key be pressed again without the prefix, for a moment.
	repeat bool
}

// label is the key as the help writes it.
func (b binding) label() string { return b.key }

var bindings = []binding{
	{key: "c", action: "new-window", help: "new tab"},
	{key: "n", action: "step-window:1", help: "next tab", repeat: true},
	{key: "p", action: "step-window:-1", help: "previous tab", repeat: true},
	{key: "1-9, 0", help: "tab by number, 0 for the tenth"},
	{key: "C", action: "new-tab", help: "new tab inside this pane"},
	{key: "N", action: "step-tab:1", help: "next tab inside this pane", repeat: true},
	{key: "P", action: "step-tab:-1", help: "previous tab inside this pane", repeat: true},
	{key: "l", action: "last-window", help: "the window before this one"},
	{key: "a", action: actAlerts, help: "the next pane that stopped or rang, in any session", repeat: true},
	{key: "w", action: "windows", help: "list of windows"},
	{key: ",", action: "rename-window", help: "rename window"},
	{key: "&", action: "kill-window", help: "close window"},
	{key: "%", action: "split-right", help: "split right"},
	{key: "\"", action: "split-down", help: "split down"},
	{key: "left", action: "focus:left", help: "focus the pane on that side", repeat: true},
	{key: "right", action: "focus:right", repeat: true},
	{key: "up", action: "focus:up", repeat: true},
	{key: "down", action: "focus:down", repeat: true},
	{key: "o", action: "step-pane:1", help: "next pane", repeat: true},
	{key: ";", action: "last-pane", help: "the pane before this one"},
	{key: "ctrl+left", action: "resize:left:1", help: "resize pane (alt: faster)", repeat: true},
	{key: "ctrl+right", action: "resize:right:1", repeat: true},
	{key: "ctrl+up", action: "resize:up:1", repeat: true},
	{key: "ctrl+down", action: "resize:down:1", repeat: true},
	{key: "alt+left", action: "resize:left:5", repeat: true},
	{key: "alt+right", action: "resize:right:5", repeat: true},
	{key: "alt+up", action: "resize:up:5", repeat: true},
	{key: "alt+down", action: "resize:down:5", repeat: true},
	{key: "space", action: "equalize", help: "even out panes"},
	{key: "{", action: "swap:-1", help: "swap pane with previous", repeat: true},
	{key: "}", action: "swap:1", help: "swap pane with next", repeat: true},
	{key: "z", action: "zoom", help: "zoom pane"},
	{key: "f", action: "float", help: "new floating pane"},
	{key: "F", action: "toggle-float", help: "float or tile the pane"},
	{key: "!", action: "move-pane", help: "move the pane to a new window"},
	{key: "m", action: "move-menu", help: "move the pane to another window or session"},
	{key: "L", action: "share-menu", help: "show the pane in more windows or sessions"},
	{key: "b", action: "typing", help: "type into this pane with the others you add"},
	{key: "B", action: "typing-off", help: "stop typing into many panes"},
	{key: "x", action: "kill-pane", help: "close pane"},
	{key: "[", action: "scroll", help: "scroll back (pgup too)"},
	{key: "pgup", action: "scroll"},
	{key: "shift+up", action: "prompt:-1", help: "previous prompt, in a shell that marks them", repeat: true},
	{key: "shift+down", action: "prompt:1", help: "next prompt", repeat: true},
	{key: "y", action: "copy-output", help: "copy the last command's output"},
	{key: "q", action: "skip-waiting", help: "later: this pane to the back of that list, on to the next"},
	{key: "Q", action: "done-waiting", help: "done: this pane off that list, on to the next"},
	{key: "e", action: "snooze-menu", help: "snooze: keep this pane off that list for a while"},
	{key: "W", action: "waiting", help: "list of the stopped panes"},
	{key: "A", action: "auto-next", help: "after an answer, go on to the next stopped pane"},
	{key: "s", action: "sessions", help: "sessions"},
	{key: "H", action: "hosts", help: "hosts"},
	{key: "$", action: "rename-session", help: "rename session"},
	{key: "d", action: "detach", help: "detach"},
	{key: "D", action: "fit-session", help: "size the session to this terminal"},
	{key: prefixKey, action: "send-prefix", help: "send ctrl+b itself"},
	{key: "?", action: "help", help: "this help"},
}

var sides = map[string]layout.Side{
	"left": layout.Left, "right": layout.Right, "up": layout.Up, "down": layout.Down,
}

// repeats reports whether a key may follow another without the prefix.
func repeats(name string) bool {
	for _, b := range bindings {
		if b.key == name {
			return b.repeat
		}
	}
	return false
}

// command runs the key that followed the prefix. It reports whether the prefix stays armed for a repeat.
func (c *Client) command(p *tml.Program, key tml.Key) bool {
	name := key.String()
	if len(name) == 1 && name[0] >= '0' && name[0] <= '9' {
		c.act(p, "tab-number:"+strconv.Itoa(numberedWindow(int(name[0]-'0'))))
		return false
	}
	for _, b := range bindings {
		if b.key == name && b.action != "" {
			c.act(p, b.action)
			return b.repeat
		}
	}
	return false
}

// act runs one named action. An action can carry arguments after colons.
func (c *Client) act(p *tml.Program, action string) {
	name, arg, _ := strings.Cut(action, ":")
	s := c.session
	// A menu opens under the bar element that asked for it. A menu that a key opens is in the middle of the screen.
	var where spot
	if c.anchored {
		where = under(c.anchorX, c.anchorY)
	}
	switch name {
	case "new-window":
		c.report(p, c.mux.NewWindow(s, mux.Spawn{}))
	case "select-window":
		c.mux.SelectWindow(s, number(arg))
	case "step-window":
		c.mux.StepWindow(s, number(arg))
	case "last-window":
		c.mux.LastWindow(s)
	case actAlerts:
		if !c.nextAlert() {
			c.say(p, "No pane is stopped")
		}
	case "kill-window", "really-kill-window":
		index := c.activeWindow()
		if arg != "" {
			index = number(arg)
		}
		if name == "kill-window" && c.askToClose(c.mux.Running(s, index), "really-kill-window:"+strconv.Itoa(index), where) {
			break
		}
		c.mux.KillWindow(s, index)
	case "move-session":
		step, id, _ := strings.Cut(arg, ":")
		c.stepSession(c.named(id), number(step))
	case "move-host":
		step, id, _ := strings.Cut(arg, ":")
		if moved := c.named(id); moved != nil {
			c.stepHost(moved, number(step))
		}
	case "move-window":
		from, step, _ := strings.Cut(arg, ":")
		c.mux.MoveWindow(s, number(from), number(from)+number(step))
	case "rename-window":
		c.renameWindow(arg)
	case "windows":
		c.windowList(where)
	case "split-right":
		c.report(p, c.mux.Split(s, layout.Columns, mux.Spawn{}))
	case "split-down":
		c.report(p, c.mux.Split(s, layout.Rows, mux.Spawn{}))
	case "focus":
		c.mux.FocusSide(s, sides[arg])
	case "step-pane":
		c.mux.StepPane(s, number(arg))
	case "last-pane":
		c.mux.LastPane(s)
	case "resize":
		side, cells, _ := strings.Cut(arg, ":")
		c.mux.ResizePane(s, sides[side], number(cells))
	case "equalize":
		c.mux.Equalize(s)
	case "swap":
		c.mux.SwapPane(s, number(arg))
	case "zoom":
		c.mux.ToggleZoom(s)
	case "float":
		c.report(p, c.mux.FloatPane(s, mux.Spawn{}))
	case "toggle-float":
		c.report(p, c.mux.ToggleFloat(s))
	case "move-pane":
		c.movePane(p, arg)
	case "move-menu":
		c.moveMenu(where)
	case "share-pane":
		c.sharePane(p, arg)
	case "share-menu":
		c.shareMenu(where)
	case "unshare-pane":
		c.report(p, c.mux.UnsharePane(s))
	case "kill-pane", "really-kill-pane":
		if name == "kill-pane" && c.askToClose(c.mux.Running(s, -1), "really-kill-pane", where) {
			break
		}
		c.mux.KillPane(s)
	default:
		if !c.actTab(p, name, arg, where) && !c.actWaiting(p, name, arg, where) {
			c.actClient(p, name, arg, where)
		}
	}
}

// actClient runs the actions that change this client and not the session.
func (c *Client) actClient(p *tml.Program, name, arg string, where spot) {
	pane := c.mux.ActivePane(c.session)
	switch name {
	case "scroll":
		if pane != nil {
			pane.Scroll(max(1, pane.Info().Rows/2))
		}
	case "paste":
		if pane != nil && c.clip != "" {
			c.paste(pane, c.clip)
		}
	case "prompt":
		if pane != nil && !pane.JumpPrompt(number(arg)) && !pane.Marked() {
			c.say(p, "the shell marks no prompt")
		}
	case "copy-output":
		if pane == nil {
			break
		}
		if text := pane.LastOutput(); text != "" {
			c.clip = text
			p.Copy(text)
			c.say(p, "copied the last output")
		} else {
			c.say(p, "no command output to copy")
		}
	case "send-prefix":
		if pane != nil {
			c.typeKey(pane, input.ParseKey(prefixKey))
		}
	case "typing":
		c.toggleTyping(p)
	case "typing-off":
		c.mux.StopTyping()
	case "copy-dir":
		if pane != nil {
			dir := pane.Info().Dir
			c.clip = dir
			p.Copy(dir)
			c.say(p, "copied "+shortDir(dir))
		}
	case "log":
		c.logFilter = ""
		c.logMenu(where)
	case "copy-log":
		if i := number(arg); i >= 0 && i < len(c.log) {
			c.clip = c.log[i].text
			p.Copy(c.clip)
		}
	case "copy-pull":
		c.copyPull(p)
	case "main-menu":
		c.mainMenu(p, where)
	case "sessions":
		c.sessionMenu(p, where)
	case "switch-session":
		if next := c.sessionByID(number(arg)); next != nil && next != c.session {
			c.show(next)
		}
	case "new-session":
		next, err := c.mux.NewSession(mux.SessionOptions{Cols: c.width, Rows: max(1, c.height-c.bars()), Like: c.session})
		if c.report(p, err) {
			c.show(next)
		}
	case "pane-menu":
		c.paneMenu(where)
	case "kill-session":
		// A session that shows a session of a host only stops showing it. The session keeps running there.
		if ending := c.named(arg); ending != nil {
			c.mux.KillSession(ending)
		}
	case "shield":
		if arg != "" && c.hosts != nil {
			c.shieldHost(p, arg)
		} else if c.shield != nil {
			if command := c.shield(); command != nil {
				c.report(p, c.mux.NewWindow(c.session, mux.Spawn{Command: command, Host: mux.LocalHost}))
			}
		}
	case "stop-server":
		if c.stopServer != nil {
			c.stopServer(arg == "keep")
		}
	case "rename-session":
		if renamed := c.named(arg); renamed != nil {
			c.renameSession(renamed)
		}
	case "detach":
		c.quit(p, Detached)
	case "fit-session":
		c.mux.Claim(c.session, c.id)
	case "help":
		c.help = true
		c.menu, c.ask = nil, nil
	case "stats":
		c.statsOpen = !c.statsOpen
	case "clock":
		c.longClock = !c.longClock
	default:
		c.actHost(p, name, arg, where)
	}
}

// renameSession opens the prompt that renames a session, with its name in the field.
func (c *Client) renameSession(s *mux.Session) {
	info, ok := c.mux.Info(s)
	if !ok {
		return
	}
	c.openPrompt("rename session", info.Name, func(p *tml.Program, value string) {
		c.report(p, c.mux.RenameSession(s, value))
	})
}

// renameWindow asks for a new name for a window: the given by number, else
// the active one.
func (c *Client) renameWindow(arg string) {
	index := c.activeWindow()
	if arg != "" {
		index = number(arg)
	}
	info, _ := c.mux.Info(c.session)
	if index < 0 || index >= len(info.Windows) {
		return
	}
	c.openPrompt("rename window", info.Windows[index].Name, func(_ *tml.Program, value string) {
		c.mux.RenameWindow(c.session, index, value)
	})
}

// askToClose opens a menu that asks before a close ends what runs, and reports whether it did. A close that ends
// nothing but a shell at its prompt asks nothing. The menu's one item closes, which is the second click. A click
// elsewhere, or escape, keeps what runs.
func (c *Client) askToClose(running []string, really string, where spot) bool {
	if len(running) == 0 {
		return false
	}
	what := strings.Join(running, ", ")
	c.openMenu(what+" still runs", where, []menuItem{item("Close, and end "+what, really)})
	return true
}

// activeWindow is the index of the window on screen.
func (c *Client) activeWindow() int {
	info, _ := c.mux.Info(c.session)
	for _, w := range info.Windows {
		if w.Active {
			return w.Index
		}
	}
	return -1
}

// report puts an error on the bar, and reports whether there was none.
func (c *Client) report(p *tml.Program, err error) bool {
	if err != nil {
		c.say(p, err.Error())
		return false
	}
	return true
}

// number reads an action's numeric argument.
func number(arg string) int {
	n, err := strconv.Atoi(arg)
	if err != nil {
		return -1
	}
	return n
}
