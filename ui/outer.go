// outer.go holds what the client tells the terminal that shows it, and what that terminal tells the client.

package ui

import (
	"os"

	"github.com/wow-look-at-my/go-tmux/keys"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/vt"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/input"
)

// outer is what the terminal was told last, so that it is told again only of a change.
type outer struct {
	title, dir string
	progress   vt.Progress
	keyboard   int
	// pane is the pane that was told it has the focus, or nil.
	pane *mux.Pane
	// pointer is the shape the mouse pointer was given, or "" for the terminal's own.
	pointer string
}

// host is the name of this host, which the terminal compares with its own before it trusts a directory.
var host, _ = os.Hostname()

// ProgramOptions are how a client's program talks to its terminal: the key reports, the focus, the colour scheme
// and the measure of text.
func ProgramOptions() tml.ProgramOptions {
	return tml.ProgramOptions{Keyboard: keys.Outer(0), Focus: true, Graphemes: true, Scheme: true, HostSignals: true}
}

// palette is every colour of the terminal a program in a pane can ask for.
func palette() []int {
	slots := []int{input.SlotForeground, input.SlotBackground, input.SlotCursor}
	for index := range 256 {
		slots = append(slots, index)
	}
	return slots
}

// sync brings the terminal up to date with the pane in focus. Its title, its directory, its progress, the key
// reports its program reads, and whether it has the focus.
func (c *Client) sync(p *tml.Program) {
	if c.quitting {
		return
	}
	c.syncPictures(p)
	// The pointer takes the shape the program under it asked for, and its own shape anywhere else.
	shape := ""
	if c.pointed != nil && c.overlay() == "" {
		shape = c.pointed.Pointer()
	}
	if shape != c.out.pointer {
		c.out.pointer = shape
		c.setPointer(p, shape)
	}
	pane := c.mux.ActivePane(c.session)
	focused := pane
	if !c.focus {
		focused = nil
	}
	if focused != c.out.pane {
		if c.out.pane != nil {
			c.out.pane.Focus(c.id, false)
		}
		if focused != nil {
			focused.Focus(c.id, true)
		}
		c.out.pane = focused
	}
	if pane == nil {
		return
	}
	info := pane.Info()
	if flags := keys.Outer(info.Keyboard); flags != c.out.keyboard {
		c.out.keyboard = flags
		p.SetKeyboard(flags)
	}
	if title := c.title(info); title != c.out.title {
		c.out.title = title
		p.SetTitle(title)
	}
	if info.Dir != "" && info.Dir != c.out.dir {
		c.out.dir = info.Dir
		p.SetDir(host, info.Dir)
	}
	if progress := c.mux.Progress(c.session); progress != c.out.progress {
		c.out.progress = progress
		p.SetProgress(progress.State, progress.Percent)
	}
}

// title names the terminal's window after the pane in focus and its session.
func (c *Client) title(info mux.PaneInfo) string {
	name := info.Title
	if name == "" {
		name = info.Command
	}
	session, _ := c.mux.Info(c.session)
	if name == "" {
		return session.Name
	}
	return name + " — " + session.Name
}

// unfocus tells the pane this client gave the focus to that the client is gone.
func (c *Client) unfocus() {
	if c.out.pane != nil {
		c.out.pane.Focus(c.id, false)
		c.out.pane = nil
	}
}

// heard takes what the terminal said about itself. It reports whether the message was one.
func (c *Client) heard(p *tml.Program, msg tml.Msg) bool {
	switch msg := msg.(type) {
	case tml.Focus:
		c.focus = msg.Gained
	case tml.ModeReport:
		if msg.Mode == tml.GraphemeMode {
			c.mux.SetClusters(msg.Supported())
		}
	case tml.ColorReport:
		c.mux.SetColor(msg.Slot, msg.R, msg.G, msg.B)
		if msg.Slot == input.SlotBackground {
			c.mux.SetScheme(msg.Dark())
			c.setDark(p, msg.Dark())
		}
	case tml.Scheme:
		c.mux.SetScheme(msg.Dark)
		c.setDark(p, msg.Dark)
		// A new scheme is a new palette.
		p.RequestColors(palette()...)
	case tml.KeyboardReport:
	case tml.ClipboardReport:
		c.answerClipboard(msg.Text)
	default:
		return false
	}
	// A new theme brings a view of its own, and nothing else here is on screen.
	p.Unchanged()
	return true
}

// setDark draws the bars for the scheme the terminal shows, unless the user fixed the theme.
func (c *Client) setDark(p *tml.Program, dark bool) {
	if c.fixed || dark == c.dark {
		return
	}
	if err := c.load(dark); err != nil {
		c.say(p, err.Error())
		return
	}
	p.SetView(c.view)
}

// notified passes a notification from a pane to the terminal. A notification with no title is named after the
// place it came from.
func (c *Client) notified(p *tml.Program, msg notifyMsg) {
	title := msg.title
	if title == "" {
		if session, window, ok := c.mux.Locate(msg.pane); ok {
			title = session + ": " + window
		}
	}
	p.Notify(title, msg.body)
}

// direct are the keys that run an action with no prefix. They are the keys the terminal's own windows and splits
// answer to. Those keys are with the super key, which a terminal sends only when its configuration says so.
var direct = []binding{
	{key: "meta+t", action: "new-window", help: "new window"},
	{key: "meta+w", action: "kill-pane", help: "close pane"},
	{key: "meta+d", action: "split-right", help: "split right"},
	{key: "shift+meta+d", action: "split-down", help: "split down"},
	{key: "shift+meta+left", action: "step-window:-1", help: "previous window"},
	{key: "shift+meta+right", action: "step-window:1", help: "next window"},
	{key: "meta+[", action: "step-pane:-1", help: "previous pane"},
	{key: "meta+]", action: "step-pane:1", help: "next pane"},
	{key: "alt+meta+left", action: "focus:left", help: "focus the pane on that side"},
	{key: "alt+meta+right", action: "focus:right"},
	{key: "alt+meta+up", action: "focus:up"},
	{key: "alt+meta+down", action: "focus:down"},
	{key: "ctrl+meta+left", action: "resize:left:1", help: "resize pane"},
	{key: "ctrl+meta+right", action: "resize:right:1"},
	{key: "ctrl+meta+up", action: "resize:up:1"},
	{key: "ctrl+meta+down", action: "resize:down:1"},
	{key: "shift+meta+enter", action: "zoom", help: "zoom pane"},
	{key: "ctrl+meta+=", action: "equalize", help: "even out panes"},
	{key: "meta+up", action: "prompt:-1", help: "previous prompt"},
	{key: "meta+down", action: "prompt:1", help: "next prompt"},
	{key: "meta+1", action: actSelect + "0", help: "window by number"},
	{key: "meta+2", action: actSelect + "1"},
	{key: "meta+3", action: actSelect + "2"},
	{key: "meta+4", action: actSelect + "3"},
	{key: "meta+5", action: actSelect + "4"},
	{key: "meta+6", action: actSelect + "5"},
	{key: "meta+7", action: actSelect + "6"},
	{key: "meta+8", action: actSelect + "7"},
	{key: "meta+9", action: actSelect + "8"},
}

// directAction is the action of a key that needs no prefix, or "".
func directAction(key tml.Key) string {
	if key.Mod&input.Meta == 0 || key.Action == input.Release {
		return ""
	}
	name := key.Keystroke()
	for _, b := range direct {
		if b.key == name {
			return b.action
		}
	}
	return ""
}

// DirectKey is one key that runs an action with no prefix, for a listing outside the client.
type DirectKey struct {
	// Key is the keystroke, and Sequence the bytes a terminal sends for it.
	Key, Sequence, Help string
}

// DirectKeys lists the keys that need no prefix, in the order the client matches them.
func DirectKeys() []DirectKey {
	out := make([]DirectKey, 0, len(direct))
	help := ""
	for _, b := range direct {
		if b.help != "" {
			help = b.help
		}
		seq := keys.Encode(input.ParseKey(b.key), keys.Modes{Keyboard: keys.Disambiguate})
		out = append(out, DirectKey{Key: b.key, Sequence: string(seq), Help: help})
	}
	return out
}
