package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// trueColour waits until the terminal draws the text a pane printed in a true colour, and reports the colour the
// terminal got for it.
func (h *harness) trueColour(text string) vt.Color {
	h.t.Helper()
	// The text is printed in pieces, so the line the shell echoes does not hold it.
	h.term.Send(`printf '\033[38;2;10;20;30m%s%s\033[0m\n' ` + text[:2] + " " + text[2:] + "\r")
	h.term.Shows(text)
	var fg vt.Color
	require.Eventually(h.t, func() bool {
		x, y := h.term.Find(text)
		fg = h.term.Style(x, y).Fg
		return !fg.IsDefault()
	}, ttytest.Wait, 20*time.Millisecond, "the terminal drew %q in no colour", text)
	return fg
}

func TestEveryAttachDrawsInTheColoursOfItsTerminal(t *testing.T) {
	h := newHarness(t)
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORTERM", "truecolor")

	// A new session reads what the terminal shows from the environment of the command.
	done := h.background("session", "new", "-s", "live")
	h.term.Shows(" local ")
	h.reading("ready")
	assert.Equal(t, vt.RGB(10, 20, 30), h.trueColour("NEWCOLOUR"))
	h.term.Send("\x02d")
	h.await(done)

	// An attach to a session that runs reads it the same way.
	done = h.background("session", "attach", "-t", "live")
	h.reading("again")
	assert.Equal(t, vt.RGB(10, 20, 30), h.trueColour("ATTACHED"), "an attach draws a true colour as one")
	h.term.Send("\x02d")
	h.await(done)
}
