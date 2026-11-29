// typing.go sends what the user types to every pane of the set that takes each other's keys, and shows the set.

package ui

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
)

// idTyping is the cell of the window row that counts the panes that take the keys.
const idTyping = "typing"

// typeKey sends a key to the pane in focus and to every pane typed into with it. It reports whether the pane in
// focus changed what it shows.
func (c *Client) typeKey(pane *mux.Pane, key tml.Key) bool {
	changed := pane.Key(key)
<<<<<<< HEAD
	for _, other := range c.typedWith(pane) {
		other.Key(key)
=======
	for _, other := range c.mux.TypedBy(pane) {
		if other != pane {
			other.Key(key)
		}
>>>>>>> origin/master
	}
	return changed
}

// paste pastes text into the pane in focus and into every pane typed into with it.
func (c *Client) paste(pane *mux.Pane, text string) {
<<<<<<< HEAD
	pane.Paste(text)
	for _, other := range c.typedWith(pane) {
		other.Paste(text)
	}
}

// typedWith is the other panes that take what is typed into a pane. A pane whose host waits for the user shows a
// sign-in prompt, and takes keys for it. So nothing typed elsewhere goes into a prompt, and an answer typed at a
// prompt goes nowhere else.
func (c *Client) typedWith(pane *mux.Pane) []*mux.Pane {
	if pane.Info().Link == mux.LinkWaiting {
		return nil
	}
	var others []*mux.Pane
	for _, other := range c.mux.TypedBy(pane) {
		if other != pane && other.Info().Link != mux.LinkWaiting {
			others = append(others, other)
		}
	}
	return others
}

=======
	for _, target := range c.mux.TypedBy(pane) {
		target.Paste(text)
	}
}

>>>>>>> origin/master
// toggleTyping puts the pane in focus among the panes that take each other's keys, or takes it out.
func (c *Client) toggleTyping(p *tml.Program) {
	pane := c.mux.ActivePane(c.session)
	if pane == nil {
		return
	}
	on := !c.typing(pane)
	c.mux.SetTyping(pane, on)
	switch n := len(c.mux.Typing()); {
	case !on:
		c.say(p, "this pane takes only its own keys")
	case n == 1:
		c.say(p, "this pane takes the keys of every pane you add next")
	default:
		c.say(p, "your keys go to "+strconv.Itoa(n)+" panes")
	}
}

// typing reports whether a pane is in the set.
func (c *Client) typing(pane *mux.Pane) bool {
	for _, other := range c.mux.Typing() {
		if other == pane {
			return true
		}
	}
	return false
}

// typingItems are the menu items for the set.
func (c *Client) typingItems() []menuItem {
	pane := c.mux.ActivePane(c.session)
	if pane == nil {
		return nil
	}
	if !c.typing(pane) {
		return []menuItem{{"Type into many panes", "typing"}}
	}
	return []menuItem{{"Type into this only", "typing"}, {"Stop typing into all", "typing-off"}}
}

// typingChip counts the panes that take the keys. There is none while the set is empty.
func (c *Client) typingChip() (chip, bool) {
	panes := c.mux.Typing()
	if len(panes) == 0 {
		return chip{}, false
	}
	names := make([]string, 0, len(panes))
	for _, p := range panes {
		info := p.Info()
		name := info.Command
		if info.Host != "" {
			name += "@" + info.Host
		}
		names = append(names, name)
	}
	return chip{
		id: idTyping, action: "typing-off", label: "⇉" + strconv.Itoa(len(panes)),
		tip: "Your keys go to " + strconv.Itoa(len(panes)) + " panes: " + strings.Join(names, ", ") + ". Click to stop",
	}, true
}
