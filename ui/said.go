// said.go holds the log of one client: what it said, the last of it on the information row, and the list.

package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/cell"
	"github.com/wow-look-at-my/tml/sema"
)

// logMax bounds the log. The oldest lines go first.
const logMax = 200

// oldNote is the width an old line keeps on the information row.
const oldNote = 32

// logged is one line of the log.
type logged struct {
	at   time.Time
	text string
}

// logProps writes the last line of the log to its cell. A new line shows whole. An old one is dim and short.
func (c *Client) logProps(props tml.Props) {
	if len(c.log) == 0 {
		return
	}
	text, look := c.log[len(c.log)-1].text, "chip.note"
	if !c.now().Before(c.noteUntil) {
		look = "chip.note.old"
		text = cell.Lines(text)[0].Truncate(oldNote, "…").String()
	}
	props["note"] = sema.StringValue(text)
	props["noteLook"] = sema.StringValue(c.look("log", look))
}

// logMenu lists the log, the newest line first, and only the lines that hold the filter. The list moves with the
// keys and the wheel. A line that is picked is copied.
func (c *Client) logMenu(where spot) {
	var items []menuItem
	has := strings.ToLower(c.logFilter)
	for i := len(c.log) - 1; i >= 0; i-- {
		line := c.log[i]
		if strings.Contains(strings.ToLower(line.text), has) {
			items = append(items, item(line.at.Format("15:04:05")+"  "+line.text, "copy-log:"+strconv.Itoa(i)))
		}
	}
	title := "log · type to filter"
	if c.logFilter != "" {
		title = "log · " + c.logFilter
	}
	if len(items) == 0 {
		items = []menuItem{item("no line holds that", "log")}
	}
	c.openMenu(title, where, items)
	c.logList, c.logAt = c.menu, where
}

// logKey takes a key for the open list of the log. A key that types adds to the filter, and backspace takes from
// it. It reports whether the key was one of those. The arrows, enter and escape stay the menu's.
func (c *Client) logKey(name string) bool {
	if c.menu == nil || c.menu != c.logList {
		return false
	}
	switch {
	case name == "backspace":
		if c.logFilter == "" {
			return true
		}
		runes := []rune(c.logFilter)
		c.logFilter = string(runes[:len(runes)-1])
	case name == "space":
		c.logFilter += " "
	case len([]rune(name)) == 1:
		c.logFilter += name
	default:
		return false
	}
	c.logMenu(c.logAt)
	return true
}
