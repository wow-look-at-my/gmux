// clipboard.go holds the questions programs ask about the clipboard. Only a terminal knows what it holds, so a
// question waits in its pane until a client's terminal answered.

package mux

import (
	"encoding/base64"
	"time"
)

const (
	// clipAskLife is how long a question waits for an answer. A terminal that asks its user first takes a while.
	clipAskLife = time.Minute
	// maxClipAsks is how many questions wait in one pane.
	maxClipAsks = 8
)

// clipAsk is one question a program asked about the clipboard.
type clipAsk struct {
	selection, end string
	at             time.Time
}

// clipboardKeeper is a backend whose host can answer a program's question about the clipboard itself.
type clipboardKeeper interface {
	AnswersClipboard() bool
}

// askClipboard keeps a program's question and tells the clients of it. The caller holds the pane's lock.
func (p *Pane) askClipboard(selection, end string) {
	if keeper, ok := p.backend.(clipboardKeeper); ok && keeper.AnswersClipboard() {
		return
	}
	p.clipAsks = append(p.liveClipAsks(), clipAsk{selection: selection, end: end, at: time.Now()})
	if len(p.clipAsks) > maxClipAsks {
		p.clipAsks = p.clipAsks[len(p.clipAsks)-maxClipAsks:]
	}
	p.tell(Event{Kind: ClipboardAsk, Pane: p})
}

// liveClipAsks are the questions that still wait. The caller holds the pane's lock.
func (p *Pane) liveClipAsks() []clipAsk {
	first := 0
	for first < len(p.clipAsks) && time.Since(p.clipAsks[first].at) > clipAskLife {
		first++
	}
	return p.clipAsks[first:]
}

// AnswerClipboard gives the program the answer to its oldest question about the clipboard. It reports whether
// a question waited: every client asks its terminal, and the first answer is the one the program gets.
func (p *Pane) AnswerClipboard(text string) bool {
	p.mu.Lock()
	asks := p.liveClipAsks()
	if len(asks) == 0 {
		p.clipAsks = nil
		p.mu.Unlock()
		return false
	}
	ask := asks[0]
	p.clipAsks = asks[1:]
	p.mu.Unlock()
	p.Input([]byte("\x1b]52;" + ask.selection + ";" + base64.StdEncoding.EncodeToString([]byte(text)) + ask.end))
	return true
}
