// clipboard.go takes a program's question about the clipboard to the client's terminal, and the terminal's
// answer back to the program.

package ui

import (
	"time"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
)

// clipAskLife is how long the terminal has to answer.
const clipAskLife = time.Minute

// clipAsked is one question the terminal was asked for a pane.
type clipAsked struct {
	pane *mux.Pane
	at   time.Time
}

// askClipboard asks the terminal what the clipboard holds, for a program in a pane.
func (c *Client) askClipboard(p *tml.Program, pane *mux.Pane) {
	c.clipAsks = append(c.liveClipAsks(), clipAsked{pane: pane, at: c.now()})
	p.RequestClipboard()
}

// liveClipAsks are the questions the terminal can still answer.
func (c *Client) liveClipAsks() []clipAsked {
	first := 0
	for first < len(c.clipAsks) && c.now().Sub(c.clipAsks[first].at) > clipAskLife {
		first++
	}
	return c.clipAsks[first:]
}

// answerClipboard hands the terminal's answer to the pane whose question is
// the oldest.
func (c *Client) answerClipboard(text string) {
	asks := c.liveClipAsks()
	if len(asks) == 0 {
		c.clipAsks = nil
		return
	}
	c.clipAsks = asks[1:]
	asks[0].pane.AnswerClipboard(text)
}
