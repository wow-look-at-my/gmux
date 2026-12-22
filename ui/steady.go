// steady.go keeps the bars still. What a program does to a tab waits a moment before the tab shows it.

package ui

import (
	"time"

	"github.com/wow-look-at-my/tml"
)

// settleTime is how long a change that is not this client's own input waits before the bars show it.
const settleTime = 100 * time.Millisecond

// face is the part of a tab or a cell that a program changes by itself.
type face struct {
	label string
	need  need
	stale bool
}

// steadied is the face a cell shows, and since when its live face is another. since is zero while they agree.
type steadied struct {
	shown face
	since time.Time
}

// steady is the face a cell draws for its live face. A new cell shows its
// face at once, and so does every cell after this client's own input. Any
// other change shows when the settle time is over, and never when the face is
// back by then. A face that never rests shows its newest state each settle
// time.
func (c *Client) steady(key string, live face) face {
	cell, known := c.facesBefore[key]
	switch {
	case !known || c.touched || c.settle <= 0 || live == cell.shown:
		cell = steadied{shown: live}
	case cell.since.IsZero():
		cell.since = time.Now()
		if c.wake != nil {
			time.AfterFunc(c.settle, c.wake)
		}
	case time.Since(cell.since) >= c.settle:
		cell = steadied{shown: live}
	}
	if c.faces == nil {
		c.faces = map[string]steadied{}
	}
	c.faces[key] = cell
	return cell.shown
}

// steadyFrame ends a frame. The next one compares with the faces this drew,
// and forgets a cell that is gone.
func (c *Client) steadyFrame() {
	c.facesBefore, c.faces, c.touched = c.faces, nil, false
}

// changed asks for one frame for all the changes of a settle time. It runs on the goroutine that made the change.
func (c *Client) changed(p *tml.Program) {
	c.paceMu.Lock()
	defer c.paceMu.Unlock()
	if c.changing {
		return
	}
	c.changing = true
	time.AfterFunc(c.settle, func() {
		c.paceMu.Lock()
		c.changing = false
		c.paceMu.Unlock()
		p.Send(frameMsg{})
	})
}
