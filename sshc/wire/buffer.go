// buffer.go holds window.

package wire

import (
	"io"
	"sync"
)

func newCond() *sync.Cond { return sync.NewCond(new(sync.Mutex)) }

// window is how much a channel can send.
type window struct {
	*sync.Cond
	win    uint32
	closed bool
}

// add grows the window. It reports false for more than a window can hold.
func (w *window) add(win uint32) bool {
	if win == 0 {
		return true
	}
	w.L.Lock()
	defer w.L.Unlock()
	if w.win+win < win {
		return false
	}
	w.win += win
	w.Broadcast()
	return true
}

// close makes every wait for room fail.
func (w *window) close() {
	w.L.Lock()
	defer w.L.Unlock()
	w.closed = true
	w.Broadcast()
}

// reserve waits for room and takes up to win of it.
func (w *window) reserve(win uint32) (uint32, error) {
	w.L.Lock()
	defer w.L.Unlock()
	for w.win == 0 && !w.closed {
		w.Wait()
	}
	win = min(win, w.win)
	w.win -= win
	if w.closed {
		return win, io.EOF
	}
	return win, nil
}

// buffer holds data until it is read. Its writer never waits.
type buffer struct {
	*sync.Cond

	head *element
	tail *element

	closed bool
}

type element struct {
	buf  []byte
	next *element
}

func newBuffer() *buffer {
	e := new(element)
	return &buffer{
		Cond: newCond(),
		head: e,
		tail: e,
	}
}

// write keeps buf, which must not change after that.
func (b *buffer) write(buf []byte) {
	b.L.Lock()
	defer b.L.Unlock()
	e := &element{buf: buf}
	b.tail.next = e
	b.tail = e
	b.Signal()
}

// eof ends the buffer. A read still gets what is in it.
func (b *buffer) eof() {
	b.L.Lock()
	defer b.L.Unlock()
	b.closed = true
	b.Signal()
}

// Read waits for data, or for the end of the buffer.
func (b *buffer) Read(buf []byte) (n int, err error) {
	b.L.Lock()
	defer b.L.Unlock()

	for len(buf) > 0 {
		if len(b.head.buf) > 0 {
			r := copy(buf, b.head.buf)
			buf, b.head.buf = buf[r:], b.head.buf[r:]
			n += r
			continue
		}
		if b.head != b.tail {
			b.head = b.head.next
			continue
		}
		if n > 0 {
			break
		}
		if b.closed {
			err = io.EOF
			break
		}
		b.Wait()
	}
	return n, err
}
