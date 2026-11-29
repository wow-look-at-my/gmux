package ui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/vt"
	"github.com/wow-look-at-my/tml/cell"
)

func TestAPaneDrawsTheColoursItsProgramSet(t *testing.T) {
	r := newRig(t, 60, 20)
	// The mark is written by its number, so the line that was typed does not hold it.
	r.typeLine(`printf '\033]4;1;#ff8000\033\\\033]11;#000020\033\\\033]12;#00ff00\033\\\033[31m\100warm\033[0m\n'`)
	r.shows("@warm")
	x, y, found := r.find("@")
	require.True(t, found)

	frame := r.frame()
	assert.Equal(t, cell.RGB(0xff, 0x80, 0), frame.At(x, y).Style.Fg, "the palette entry the program set")
	assert.Equal(t, cell.RGB(0, 0, 0x20), frame.At(x, y).Style.Bg, "on the background it set")
	assert.Equal(t, cell.RGB(0, 0, 0x20), frame.At(x+30, y).Style.Bg, "which the empty cells have too")

	var cursor vt.Cursor
	r.mux.ActivePane(r.session).Draw(func(f mux.Frame) { cursor = f.Screen.Cursor() })
	drawn := frame.At(cursor.X, topRows+cursor.Y).Style
	assert.Equal(t, cell.RGB(0, 0xff, 0), drawn.Bg, "the cursor is a block of its colour")
	assert.Equal(t, cell.RGB(0, 0, 0x20), drawn.Fg, "and the text on it has the background's")
	assert.False(t, drawn.Has(cell.Reverse))

	// The terminal's own colours come back when the program gives them back.
	r.typeLine(`printf '\033]104\033\\\033]111\033\\\033]112\033\\'`)
	// The line is looked for again: a shell that printed more above it has scrolled by now.
	r.eventually(func() bool {
		x, y, found = r.find("@")
		return found && r.frame().At(x, y).Style.Fg == cell.Indexed(1)
	}, "the palette entry never went back")
	frame = r.frame()
	assert.Equal(t, cell.Color{}, frame.At(x+30, y).Style.Bg)
	r.mux.ActivePane(r.session).Draw(func(f mux.Frame) { cursor = f.Screen.Cursor() })
	assert.True(t, frame.At(cursor.X, topRows+cursor.Y).Style.Has(cell.Reverse), "the cursor is the terminal's again")
}
