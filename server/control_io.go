// control_io.go holds what a control client reads and what it is sent. The line reader, the output taps, the
// reply blocks and notes, and the writer that sends them.

package server

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// tapAll sends the output of every kept pane from now on.
func (c *control) tapAll() {
	for _, s := range c.kept() {
		if p := c.s.mux.ActivePane(s); p != nil {
			c.tap(p)
		}
	}
}

// tap sends a pane's output from now on, once.
func (c *control) tap(p *mux.Pane) {
	c.mu.Lock()
	if _, ok := c.taps[p.ID]; ok || c.closed {
		c.mu.Unlock()
		return
	}
	c.taps[p.ID] = func() {}
	c.mu.Unlock()
	id := "%" + strconv.Itoa(p.ID)
	stop := p.Tap(func(b []byte) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.paused[p.ID] || c.closed {
			return
		}
		if c.queued > controlQueue {
			c.paused[p.ID] = true
			c.push("%pause " + id + "\n")
			return
		}
		c.push("%output " + id + " " + tmuxctl.Escape(b) + "\n")
	})
	c.mu.Lock()
	c.taps[p.ID] = stop
	c.mu.Unlock()
}

// block queues the answer to one command.
func (c *control) block(flag int, lines []string, failed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	guard := fmt.Sprintf("%d %d %d", time.Now().Unix(), c.number, flag)
	c.number++
	var b strings.Builder
	b.WriteString("%begin " + guard + "\n")
	for _, line := range lines {
		b.WriteString(line + "\n")
	}
	if failed {
		b.WriteString("%error " + guard + "\n")
	} else {
		b.WriteString("%end " + guard + "\n")
	}
	c.push(b.String())
}

// note queues a notification.
func (c *control) note(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.push(text + "\n")
}

// push queues text for the writer. The caller holds the lock.
func (c *control) push(text string) {
	if c.closed {
		return
	}
	c.queue = append(c.queue, []byte(text))
	c.queued += len(text)
	select {
	case c.signal <- struct{}{}:
	default:
	}
}

// write sends the queue to the client until the client closes.
func (c *control) write() {
	for range c.signal {
		c.mu.Lock()
		queue := c.queue
		c.queue, c.queued = nil, 0
		closed := c.closed
		c.mu.Unlock()
		for _, b := range queue {
			if _, err := c.conn.Write(b); err != nil {
				c.close()
				return
			}
		}
		if closed {
			return
		}
	}
}

// close stops the taps, says the client is done, and lets the writer finish.
func (c *control) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.queue = append(c.queue, []byte("%exit\n"))
	c.closed = true
	taps := c.taps
	c.taps = map[int]func(){}
	c.mu.Unlock()
	for _, stop := range taps {
		stop()
	}
	select {
	case c.signal <- struct{}{}:
	default:
	}
	_ = c.conn.CloseRead()
}

// lineReader reads the command lines of a control client.
type lineReader struct {
	r   io.Reader
	buf []byte
}

func newLineReader(r io.Reader) *lineReader { return &lineReader{r: r} }

func (l *lineReader) next() (string, error) {
	chunk := make([]byte, 32<<10)
	for {
		for i, b := range l.buf {
			if b == '\n' {
				line := strings.TrimSuffix(string(l.buf[:i]), "\r")
				l.buf = append(l.buf[:0], l.buf[i+1:]...)
				return line, nil
			}
		}
		n, err := l.r.Read(chunk)
		l.buf = append(l.buf, chunk[:n]...)
		if err != nil && n == 0 {
			return "", err
		}
	}
}
