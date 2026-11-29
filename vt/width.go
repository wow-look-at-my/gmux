// width.go holds the width of text as the screen prints it.

package vt

import "github.com/clipperhouse/displaywidth"

// zwj joins the glyph after it to the glyph before it.
const zwj = '‍'

// TextWidth is the cells a line of text takes when the screen prints it, by the same rules as printing: a control
// character takes none. A combining mark joins the glyph before it, and a glyph is a bounded number of cells wide.
func TextWidth(s string) int {
	width, joined := 0, false
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			continue
		}
		if r < 0x80 {
			width++
			joined = false
			continue
		}
		w := displaywidth.Rune(r)
		if w == 0 || joined {
			joined = r == zwj
			continue
		}
		width += min(w, 2)
		joined = false
	}
	return width
}
