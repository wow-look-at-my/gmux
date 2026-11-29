// console.go holds the console: the terminal of a link's transport, where ssh asks for a password.

package link

import (
	"sync"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// The size of a console's terminal.
const (
	consoleCols       = 80
	consoleRows       = 12
	consoleScrollback = 200
)

// Console is the terminal of a link's transport: where ssh asks for a password and prints its errors.
type Console struct {
	link *Link

	mu     sync.Mutex
	screen *vt.Screen
	closed bool
}

func newConsole(l *Link) *Console {
	return &Console{link: l, screen: vt.New(consoleCols, consoleRows, vt.Options{Scrollback: consoleScrollback})}
}

// Draw hands the console's screen to fn under the console's lock.
func (c *Console) Draw(fn func(mux.Frame)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(mux.Frame{Screen: c.screen})
}

// Input types into the transport's terminal.
func (c *Console) Input(b []byte) {
	if len(b) == 0 {
		return
	}
	c.link.input(b)
}

// Text is the console's screen as text.
func (c *Console) Text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.screen.String()
}

// write puts the transport's output on the screen and wakes whoever draws it.
func (c *Console) write(b []byte) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.screen.Write(b)
	c.mu.Unlock()
	c.link.wake()
}

// separate starts a new line, so that a new attempt's output does not run on from the last one's.
func (c *Console) separate() {
	c.mu.Lock()
	moved := !c.closed && c.screen.Cursor().X != 0
	if moved {
		c.screen.Write([]byte("\r\n"))
	}
	c.mu.Unlock()
	if moved {
		c.link.wake()
	}
}

// close stops the screen from taking output.
func (c *Console) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
}
