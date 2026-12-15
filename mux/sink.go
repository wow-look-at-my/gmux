// sink.go holds what a pane's backend tells the pane: output, a fresh screen, the link and a wake. It also holds
// the taps that see the output as the screen takes it.

package mux

import (
	"time"

	"github.com/wow-look-at-my/go-tmux/vt"
)

// Output feeds output of the program to the screen.
func (p *Pane) Output(b []byte) {
	p.mu.Lock()
	p.screen.Write(b)
	p.drew.Store(true)
	for _, tap := range p.taps {
		tap(b)
	}
	held := p.holdsFrame()
	p.mu.Unlock()
	if !held {
		p.mux.output(p)
	}
}

// Replace gives the pane a new screen built from a snapshot. Bracketed paste and focus reports carry over, because
// a snapshot cannot say whether the program asked for them.
func (p *Pane) Replace(snap Snapshot) {
	screen := vt.New(max(1, snap.Cols), max(1, snap.Rows), vt.Options{Scrollback: p.mux.cfg.Scrollback})
	_, _ = screen.Write(snap.Bytes)
	p.mu.Lock()
	old := p.screen.Modes()
	if old.BracketedPaste {
		_, _ = screen.Write([]byte("\x1b[?2004h"))
	}
	if old.FocusEvents {
		_, _ = screen.Write([]byte("\x1b[?1004h"))
	}
	if cols, rows := screen.Size(); cols != p.cols || rows != p.rows {
		screen.Resize(p.cols, p.rows)
	}
	p.bind(screen)
	// The placeholders a program printed are in the new screen, and they name pictures the one keeps.
	screen.AdoptPictures(p.screen)
	// tmux's captures say nothing of the colours the program set.
	screen.AdoptColors(p.screen)
	p.screen = screen
	p.offset = min(p.offset, screen.HistoryLen())
	p.sel = selection{}
	p.syncSince = time.Time{}
	p.mu.Unlock()
	p.tell(Event{Kind: Changed})
}

// Tap calls fn with each piece of the program's output, under the pane's
// lock.
func (p *Pane) Tap(fn func(b []byte)) (stop func()) {
	return p.tap(fn, false)
}

// TapFromStart is Tap for a program that started a moment ago. fn first gets
// a replay of the output the screen took before the call.
func (p *Pane) TapFromStart(fn func(b []byte)) (stop func()) {
	return p.tap(fn, true)
}

func (p *Pane) tap(fn func(b []byte), fromStart bool) (stop func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if fromStart {
		fn(p.screen.Replay())
	}
	if p.taps == nil {
		p.taps = map[int]func([]byte){}
	}
	p.tapID++
	id := p.tapID
	p.taps[id] = fn
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.taps, id)
	}
}

// Snapshot calls fn with the pane's screen, under the pane's lock.
func (p *Pane) Snapshot(fn func(screen *vt.Screen)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fn(p.screen)
}

// Link keeps what the backend says about the connection to the program's host.
func (p *Pane) Link(info LinkInfo) {
	p.mu.Lock()
	p.link = info
	p.mu.Unlock()
	p.tell(Event{Kind: Changed})
}

// Wake asks for a frame of the pane.
func (p *Pane) Wake() { p.mux.output(p) }
