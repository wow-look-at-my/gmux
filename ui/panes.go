// panes.go holds the widget that draws a session's active window: every pane's screen, and the lines between them.

package ui

import (
	"fmt"
	"strconv"
	"time"

	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/vt"
	"github.com/wow-look-at-my/tml/cell"
	"github.com/wow-look-at-my/tml/widget"
)

// panes is the element behind <Panes>. One instance belongs to one client.
type panes struct {
	client *Client

	// line is the glyph row a pane's row is built in, kept between frames.
	line cell.Line
	// styles remembers the canvas style of each terminal style seen.
	styles map[vt.Style]cell.Style
	// texts remembers the string of each rune drawn, so a frame allocates none.
	texts map[rune]string
	// lines marks the cells of the window area that hold a divider.
	lines []bool
	look  paneStyles
}

func newPanes(client *Client) *panes {
	return &panes{client: client, styles: map[vt.Style]cell.Style{}, texts: map[rune]string{}}
}

// Measure takes all the space on offer: the window area is whatever the bars leave.
func (w *panes) Measure(maxW, maxH int) (int, int) { return max(0, maxW), max(0, maxH) }

// paneStyles are the styles the window's own marks are drawn in. The theme holds their colours.
type paneStyles struct {
	border, active, fill, note cell.Style
	// down is the note on a pane whose host is out of reach, and ask the note on one whose host waits for the user.
	down, ask cell.Style
	// typing is the mark on a pane that takes the keys typed into the others of its set.
	typing, shared cell.Style
}

// setTheme takes the colours of the window's marks from the view's theme.
func (w *panes) setTheme(theme cell.Palette) error {
	names := []string{
		"paneLine", "paneLineActive", "paneBeyond", "scrollNoteText", "scrollNote",
		"linkNoteText", "linkNote", "linkAskText", "linkAsk", "typingNoteText", "typingNote", "sharedNoteText", "sharedNote",
	}
	colors := make([]cell.Color, len(names))
	for i, name := range names {
		color, err := theme.Named(name)
		if err != nil {
			return err
		}
		colors[i] = color
	}
	w.look = paneStyles{
		border: cell.Style{Fg: colors[0]},
		active: cell.Style{Fg: colors[1]},
		fill:   cell.Style{Fg: colors[2]},
		note:   cell.Style{Fg: colors[3], Bg: colors[4]},
		down:   cell.Style{Fg: colors[5], Bg: colors[6]}.Bold(true),
		ask:    cell.Style{Fg: colors[7], Bg: colors[8]}.Bold(true),
		typing: cell.Style{Fg: colors[9], Bg: colors[10]}.Bold(true),
		shared: cell.Style{Fg: colors[11], Bg: colors[12]}.Bold(true),
	}
	return nil
}

// Draw paints the window. Consider a client bigger than the session's area. That client shows the rest as a
// dotted field, the way a window shared with a smaller terminal has to look.
func (w *panes) Draw(c cell.Canvas) {
	view := w.client.mux.View(w.client.session)
	width, height := c.Size()
	if view.Area.W < width || view.Area.H < height {
		c.Repeat(0, 0, width, height, "·", w.look.fill)
	}
	c.Erase(0, 0, min(width, view.Area.W), min(height, view.Area.H))
	w.dividers(c, view)
	for _, pane := range view.Panes {
		// The row of tabs is an element over the pane's first row. The terminal is under it.
		r := body(pane.Rect, view.TabRows)
		w.pane(c.Sub(r.X, r.Y, r.W, r.H), pane, view.Gutter)
	}
	for _, pane := range view.Floats {
		w.float(c, pane, view.Gutter)
	}
	w.markDrop(c)
}

// floatEdge is the frame of a floating pane. Its round corners tell it from the lines between tiled panes.
var floatEdge = func() cell.Border {
	border, ok := cell.BorderNamed("rounded")
	if !ok {
		panic("tml has no rounded border")
	}
	return border
}()

// float draws a floating pane over what is beneath it. The program's name and host are in the top edge of the
// frame, and the pane's screen is inside it.
func (w *panes) float(c cell.Canvas, pane mux.PaneView, gutter int) {
	r, b := pane.Rect, mux.FloatBorder
	c.Erase(r.X, r.Y, r.W, r.H)
	style := w.look.border
	if pane.Active {
		style = w.look.active
	}
	c.Box(r.X, r.Y, r.W, r.H, floatEdge, style)
	info := pane.Pane.Info()
	title := " " + info.Command
	if info.Host != "" {
		title += " @" + info.Host
	}
	if r.W > 4 {
		c.Sub(r.X+2, r.Y, r.W-4, 1).Text(0, 0, title+" ", style)
	}
	w.pane(c.Sub(r.X+b, r.Y+b, r.W-2*b, r.H-2*b), pane, gutter)
}

// junctions are the line glyphs by which neighbours hold a line: up, down, left, right, as bits in that order.
var junctions = [16]string{
	" ", "│", "│", "│", "─", "┘", "┐", "┤", "─", "└", "┌", "├", "─", "┴", "┬", "┼",
}

// dividers draws the lines between panes, joined where they meet. The lines around the active pane take the accent.
func (w *panes) dividers(c cell.Canvas, view mux.WindowView) {
	if len(view.Dividers) == 0 {
		return
	}
	area := view.Area
	if need := area.W * area.H; cap(w.lines) < need {
		w.lines = make([]bool, need)
	} else {
		w.lines = w.lines[:need]
		clear(w.lines)
	}
	at := func(x, y int) bool {
		return x >= 0 && y >= 0 && x < area.W && y < area.H && w.lines[y*area.W+x]
	}
	for _, d := range view.Dividers {
		for y := d.Rect.Y; y < d.Rect.Y+d.Rect.H; y++ {
			for x := d.Rect.X; x < d.Rect.X+d.Rect.W; x++ {
				if x >= 0 && y >= 0 && x < area.W && y < area.H {
					w.lines[y*area.W+x] = true
				}
			}
		}
	}
	var active layout.Rect
	for _, pane := range view.Panes {
		if pane.Active {
			r := pane.Rect
			active = layout.Rect{X: r.X - 1, Y: r.Y - 1, W: r.W + 2, H: r.H + 2}
		}
	}
	for _, d := range view.Dividers {
		for y := d.Rect.Y; y < d.Rect.Y+d.Rect.H; y++ {
			for x := d.Rect.X; x < d.Rect.X+d.Rect.W; x++ {
				mask := 0
				if at(x, y-1) {
					mask |= 1
				}
				if at(x, y+1) {
					mask |= 2
				}
				if at(x-1, y) {
					mask |= 4
				}
				if at(x+1, y) {
					mask |= 8
				}
				glyph := junctions[mask]
				// A line one cell long has no neighbour to take its direction from.
				if mask == 0 {
					glyph = junctions[1]
					if d.Dir == layout.Rows {
						glyph = junctions[4]
					}
				}
				style := w.look.border
				if active.Contains(x, y) {
					style = w.look.active
				}
				c.Text(x, y, glyph, style)
			}
		}
	}
}

// typingMark marks a pane that takes the keys typed into the others of its set, and sharedMark one that other
// windows show too.
const (
	typingMark = " ⇉ "
	sharedMark = " ⧉ "
)

// Gutter is the columns a pane keeps free at its right edge, for its scrollbar.
const Gutter = 1

// paneBar is a pane's scrollbar: its history above a view of some rows, scrolled back by an offset.
func paneBar(history, offset, rows int) widget.Scrollbar {
	return widget.Scrollbar{View: rows, Y: history - offset, MaxY: history}
}

// scrollbar draws a pane's scrollbar in its gutter. A pane with no history to scroll has none: a shell that has
// printed less than a screen, or a full-screen program.
func (w *panes) scrollbar(c cell.Canvas, f mux.Frame, active bool, x, height int) {
	history := f.Screen.HistoryLen()
	if history == 0 || f.Screen.Modes().AltScreen {
		return
	}
	style := w.look.border
	if active {
		style = w.look.active
	}
	paneBar(history, f.Offset, height).Draw(c, x, style)
}

// pane draws one pane's screen on a canvas of the pane's size. The terminal is narrower than the pane by the gutter.
func (w *panes) pane(c cell.Canvas, pane mux.PaneView, gutter int) {
	width, height := c.Size()
	gutter = min(gutter, max(0, width-1))
	width -= gutter
	pane.Pane.Draw(func(f mux.Frame) {
		if f.Link.State == mux.LinkWaiting && f.Link.Console != nil {
			w.console(c, f.Link, pane.Active, width, height)
			return
		}
		cols, rows := f.Screen.Size()
		for y := range min(height, rows) {
			w.row(c, f, pane.Pane.ID, y, y, width)
		}
		if gutter > 0 {
			w.scrollbar(c, f, pane.Active, width, height)
		}
		// A terminal smaller than its place here fits a smaller place in another window. The rest is a dotted field.
		if cols < width || rows < height {
			c.Repeat(cols, 0, width-cols, height, "·", w.look.fill)
			c.Repeat(0, rows, min(cols, width), height-rows, "·", w.look.fill)
		}
		// The top right corner holds the notes on the link and the history, so the marks take the left.
		mark := 0
		if pane.Typing {
			mark = c.Text(mark, 0, typingMark, w.look.typing)
		}
		if pane.Shared {
			c.Text(mark, 0, sharedMark, w.look.shared)
		}
		// A program out of reach keeps its last screen. The screen is faint, with a note in the top right corner.
		down := f.Link.State == mux.LinkStale || f.Link.State == mux.LinkStarting
		counterRow := 0
		if down {
			c.Restyle(0, 0, width, height, func(drawn cell.Cell) cell.Style { return drawn.Style.Faint(true) })
			note := w.linkNote(f.Link)
			c.Text(max(0, width-cell.Width(note)), 0, note, w.look.down)
			counterRow = 1
		}
		if f.Offset > 0 {
			note := "[" + strconv.Itoa(f.Offset) + "/" + strconv.Itoa(f.Screen.HistoryLen()) + "]"
			c.Text(max(0, width-len(note)), counterRow, note, w.look.note)
			return
		}
		if !down {
			w.cursor(c, f.Screen.Cursor(), pane.Active, 0)
		}
	})
}

// cursor marks the cursor of the pane in focus, moved down by some rows.
func (w *panes) cursor(c cell.Canvas, cursor vt.Cursor, active bool, top int) {
	if !active || !cursor.Visible || w.client.overlay() != "" {
		return
	}
	c.Restyle(cursor.X, top+cursor.Y, 1, 1, func(drawn cell.Cell) cell.Style {
		if cursor.Color.IsDefault() {
			return drawn.Style.Reverse(!drawn.Style.Has(cell.Reverse))
		}
		// A cursor the program coloured is a block of that colour. The text on it takes the cell's background.
		style := drawn.Style.Reverse(false)
		if style.Bg != (cell.Color{}) {
			style.Fg = style.Bg
		}
		style.Bg = colour(cursor.Color)
		return style
	})
}

// linkNote says which host a pane's program is on, and how long it has been out of reach.
func (w *panes) linkNote(link mux.LinkInfo) string {
	if link.State == mux.LinkStarting {
		return " " + link.Host + " · connecting "
	}
	note := " " + link.Host + " · out of reach " + elapsed(w.client.now().Sub(link.Since))
	if link.Message != "" {
		note += " · " + link.Message
	}
	return note + " "
}

// elapsed writes a duration the way a stopwatch does.
func elapsed(d time.Duration) string {
	s := max(0, int(d/time.Second))
	if h := s / 3600; h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// console draws the terminal of a host's connection in place of the pane: where ssh asks for a password or a key.
// Prints why it failed. Keys typed in the pane go there.
func (w *panes) console(c cell.Canvas, link mux.LinkInfo, active bool, width, height int) {
	title := " " + link.Host + " · " + link.Message + " "
	hint := "enter connects again"
	if link.Prompt {
		title, hint = " "+link.Host+" · sign in ", "what you type goes to the connection"
	}
	c.Text(0, 0, title, w.look.ask)
	rows := height - 2
	link.Console.Draw(func(f mux.Frame) {
		_, total := f.Screen.Size()
		cursor := f.Screen.Cursor()
		// The rows up to the cursor show. A pane shorter than the console loses the top ones.
		start := max(0, cursor.Y+1-rows)
		for y := 0; y < rows && start+y < total; y++ {
			// The console of a link is no pane, and shows no picture.
			w.row(c, f, 0, start+y, 1+y, width)
		}
		if link.Prompt {
			w.cursor(c, cursor, active, 1-start)
		}
	})
	if height > 1 {
		c.Text(0, height-1, hint, w.look.border)
	}
}

// row draws row src of a frame on row dst of the canvas.
func (w *panes) row(c cell.Canvas, f mux.Frame, pane, src, dst, width int) {
	cells := f.Row(src)
	textLine := f.Line(src)
	line := w.line[:0]
	var left vt.PictureCell
	for x := 0; x < len(cells) && x < width; x++ {
		src := cells[x]
		if src.Width == 0 {
			continue
		}
		if src.IsPicture() {
			// The cell shows a part of a picture, which the terminal draws in the placeholder.
			at, ok := f.Screen.PictureAt(src, left)
			left = at
			glyph := cell.Glyph{Text: " ", Width: 1}
			if ok {
				glyph = w.client.pictureGlyph(pane, at)
			}
			line = append(line, glyph)
			continue
		}
		left = vt.PictureCell{}
		style := w.style(f.Screen, src.Style)
		if f.InSelection(x, textLine) {
			style = style.Reverse(!style.Has(cell.Reverse))
		}
		text := w.text(f.Screen, src)
		if src.Style.Attrs&vt.Invisible != 0 {
			text = " "
		}
		line = append(line, cell.Glyph{Text: text, Width: int(src.Width), Style: style})
	}
	w.line = line
	c.Line(0, dst, line, cell.Style{})
}

// text is a cell's grapheme as a string, without allocating for a rune already seen.
func (w *panes) text(screen *vt.Screen, src vt.Cell) string {
	text := screen.Text(src)
	if len(text) <= 1 {
		return text
	}
	r := src.Rune()
	if string(r) != text {
		// A cluster of several runes is the screen's own interned string.
		return text
	}
	if known, ok := w.texts[r]; ok {
		return known
	}
	if len(w.texts) > maxTexts {
		clear(w.texts)
	}
	w.texts[r] = text
	return text
}

// maxTexts and maxStyles bound the caches. A program that cycles through colours must not grow them forever.
const (
	maxTexts  = 4096
	maxStyles = 4096
)

// style is a terminal style as a canvas style.
func (w *panes) style(screen *vt.Screen, src vt.Style) cell.Style {
	recoloured := screen.Recoloured()
	if recoloured {
		// The program gave its terminal colours of its own. They are this pane's, so they are drawn as they are.
		src.Fg, src.Bg = screen.Shown(src.Fg, false), screen.Shown(src.Bg, true)
	}
	if src == (vt.Style{}) {
		return cell.Style{}
	}
	if src.Extended() {
		// The colour of an underline and the target of a link belong to one screen, so no other may find them.
		style := w.plain(src).Hyperlink(screen.Link(src))
		if src.Attrs&vt.Underline != 0 {
			stroke := screen.StrokeColor(src)
			if recoloured && !stroke.IsDefault() {
				stroke = screen.Shown(stroke, false)
			}
			style = style.Underlined(cell.Stroke(src.Attrs.Stroke()), colour(stroke))
		}
		return style
	}
	if known, ok := w.styles[src]; ok {
		return known
	}
	style := w.plain(src)
	if len(w.styles) > maxStyles {
		clear(w.styles)
	}
	w.styles[src] = style
	return style
}

// plain is a terminal style as a canvas style, without what the style keeps in its screen.
func (w *panes) plain(src vt.Style) cell.Style {
	style := cell.Style{Fg: colour(src.Fg), Bg: colour(src.Bg)}
	for _, pair := range attrPairs {
		if src.Attrs&pair.from != 0 {
			style = style.With(pair.to, true)
		}
	}
	if src.Attrs&vt.Underline != 0 {
		style = style.Underlined(cell.Stroke(src.Attrs.Stroke()), cell.Color{})
	}
	return style
}

// attrPairs maps each terminal attribute to the canvas attribute that draws it.
var attrPairs = []struct {
	from vt.Attr
	to   cell.Attr
}{
	{vt.Bold, cell.Bold}, {vt.Faint, cell.Faint}, {vt.Italic, cell.Italic}, {vt.Underline, cell.Underline},
	{vt.Blink, cell.Blink}, {vt.Reverse, cell.Reverse}, {vt.Strikethrough, cell.Strikethrough},
	{vt.Overline, cell.Overline},
}

func colour(src vt.Color) cell.Color {
	if index, ok := src.Index(); ok {
		return cell.Indexed(index)
	}
	if r, g, b, ok := src.RGB(); ok {
		return cell.RGB(r, g, b)
	}
	return cell.Color{}
}
