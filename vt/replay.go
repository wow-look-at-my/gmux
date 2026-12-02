// replay.go holds the replay: bytes that, written to a new screen of the same
// size, make that screen the same as this. A gmux on another host sends it in
// place of tmux's captures.

package vt

import (
	"strconv"
	"strings"
)

// Replay writes the screen out as bytes for a new screen of the same size and enough scrollback: its history, both
// grids, the cursors. The scroll region, the modes, the title, the directory and the pen.
func (s *Screen) Replay() []byte {
	var b strings.Builder
	b.WriteString("\x1b[0m\x1b[H")
	pen := Style{}
	// The primary grid scrolls up through the history: each line goes in as it was written.
	lines := s.hist.n + s.rows
	for i := range lines {
		var cells []Cell
		var wrapped bool
		if i < s.hist.n {
			cells, wrapped = s.HistoryRow(i), s.HistoryWrapped(i)
		} else {
			cells, wrapped = s.pri.rows[i-s.hist.n], s.pri.wrapped[i-s.hist.n]
		}
		pen = s.replayRow(&b, cells, pen, wrapped)
		if i < lines-1 && !wrapped {
			b.WriteString("\x1b[0m\r\n")
			pen = Style{}
		}
	}
	primary := s.saved[0]
	if s.modes.AltScreen {
		b.WriteString(cup(primary.x, primary.y))
		b.WriteString("\x1b[?1049h")
		for y, cells := range s.alt.rows {
			b.WriteString("\x1b[0m")
			b.WriteString(cup(0, y))
			pen = s.replayRow(&b, cells, Style{}, false)
		}
	}
	b.WriteString("\x1b[0m")
	if s.top != 0 || s.bottom != s.rows-1 {
		b.WriteString("\x1b[" + strconv.Itoa(s.top+1) + ";" + strconv.Itoa(s.bottom+1) + "r")
	}
	s.replayModes(&b)
	y := s.y
	if s.modes.Origin {
		y -= s.top
	}
	b.WriteString(cup(s.x, y))
	if s.charsets[0] == charsetGraphics {
		b.WriteString("\x1b(0")
	}
	if s.charsets[1] == charsetGraphics {
		b.WriteString("\x1b)0")
	}
	if s.gl == 1 {
		b.WriteString("\x0e")
	}
	if s.title != "" {
		b.WriteString("\x1b]2;" + s.title + "\x07")
	}
	if s.cwd != "" {
		b.WriteString("\x1b]7;file://" + s.cwd + "\x07")
	}
	s.replayColors(&b)
	b.WriteString(sgr(s.style))
	return []byte(b.String())
}

// replayRow writes the cells of a row up to its last one that differs from a blank, and returns the pen it left.
// A wrapped row keeps its blanks: the next row must start at the edge.
func (s *Screen) replayRow(b *strings.Builder, cells []Cell, pen Style, wrapped bool) Style {
	end := len(cells)
	if !wrapped {
		for end > 0 && cells[end-1].r == 0 && cells[end-1].g == 0 && cells[end-1].Style == (Style{}) {
			end--
		}
	}
	for _, c := range cells[:end] {
		if c.Width == 0 {
			continue
		}
		style := c.Style
		if c.r == placed {
			// The colours of a picture's cell name the picture, which the other screen does not have.
			style = Style{}
		}
		if style != pen {
			b.WriteString(sgr(style))
			pen = style
		}
		b.WriteString(s.Text(c))
	}
	return pen
}

// replayModes writes the modes that differ from a new screen's.
func (s *Screen) replayModes(b *strings.Builder) {
	m := s.modes
	set := func(on bool, mode string) {
		if on {
			b.WriteString("\x1b[?" + mode + "h")
		}
	}
	set(m.AppCursor, "1")
	set(m.Origin, "6")
	if !m.AutoWrap {
		b.WriteString("\x1b[?7l")
	}
	switch m.Mouse {
	case MouseX10:
		set(true, "9")
	case MouseNormal:
		set(true, "1000")
	case MouseButton:
		set(true, "1002")
	case MouseAny:
		set(true, "1003")
	}
	set(m.MouseSGR, "1006")
	set(m.FocusEvents, "1004")
	set(m.BracketedPaste, "2004")
	if m.AppKeypad {
		b.WriteString("\x1b=")
	}
	if m.Insert {
		b.WriteString("\x1b[4h")
	}
	if m.NewLine {
		b.WriteString("\x1b[20h")
	}
	if !s.cursorOn {
		b.WriteString("\x1b[?25l")
	}
	if s.shape != CursorBlock || s.blink {
		// DECSCUSR counts block, underline and bar in pairs: the odd one blinks.
		n := 2 * (int(s.shape) + 1)
		if s.blink {
			n--
		}
		b.WriteString("\x1b[" + strconv.Itoa(n) + " q")
	}
}

func cup(x, y int) string { return "\x1b[" + strconv.Itoa(y+1) + ";" + strconv.Itoa(x+1) + "H" }

// sgr is the select graphic rendition that sets a style from nothing.
func sgr(st Style) string {
	params := []string{"0"}
	for _, a := range []struct {
		attr Attr
		code string
	}{
		{Bold, "1"}, {Faint, "2"}, {Italic, "3"}, {Underline, "4"}, {Blink, "5"}, {Reverse, "7"}, {Invisible, "8"},
		{Strikethrough, "9"}, {Overline, "53"},
	} {
		if st.Attrs&a.attr != 0 {
			params = append(params, a.code)
		}
	}
	params = append(params, colour(st.Fg, "38")...)
	params = append(params, colour(st.Bg, "48")...)
	return "\x1b[" + strings.Join(params, ";") + "m"
}

func colour(c Color, base string) []string {
	if i, ok := c.Index(); ok {
		return []string{base, "5", strconv.Itoa(int(i))}
	}
	if r, g, b, ok := c.RGB(); ok {
		return []string{base, "2", strconv.Itoa(int(r)), strconv.Itoa(int(g)), strconv.Itoa(int(b))}
	}
	return nil
}
