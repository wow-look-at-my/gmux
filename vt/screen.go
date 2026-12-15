// Package vt is a VT and xterm terminal emulator core. It consumes the bytes a
// program writes to a pty and keeps a grid of styled cells plus scrollback.
// A Screen is not safe for concurrent use; the caller locks.
package vt

import "strings"

// CursorShape is the shape the cursor is drawn with.
type CursorShape uint8

// The cursor shapes.
const (
	CursorBlock CursorShape = iota
	CursorUnderline
	CursorBar
)

// Cursor is the cursor position and appearance.
type Cursor struct {
	X, Y    int
	Visible bool
	Shape   CursorShape
	Blink   bool
	// Color is the colour the program gave the cursor, or the zero colour for the terminal's own.
	Color Color
}

// Options configures a Screen.
type Options struct {
	Scrollback int // lines of history for the primary screen; zero means the default, negative means none
	// Codepoints measures each code point alone, as a terminal without the grapheme cluster mode does.
	Codepoints bool
}

const defaultScrollback = 10000

// grid is the cells of one screen.
type grid struct {
	rows    [][]Cell
	wrapped []bool
}

// savedCursor is the state DECSC stores.
type savedCursor struct {
	x, y        int
	style       Style
	charsets    [2]charset
	gl          int
	origin      bool
	pendingWrap bool
}

// Screen is a terminal emulator.
type Screen struct {
	cols, rows int
	pri, alt   grid
	g          *grid
	hist       history

	x, y        int
	pendingWrap bool
	style       Style
	charsets    [2]charset
	gl          int
	saved       [2]savedCursor
	top, bottom int
	tabs        []bool
	modes       Modes
	cursorOn    bool
	shape       CursorShape
	blink       bool
	lastRune    rune
	lastWidth   int

	title, cwd string
	onReply    func([]byte)
	onBell     func()
	onTitle    func(string)
	onClip     func([]byte)
	onClipAsk  func(selection, end string)
	reply      []byte

	version uint64
	dirty   bool

	graphemes []string
	gindex    map[string]uint16
	exts      []styleExt
	extIndex  map[styleExt]uint16

	// keys holds the key report flags of the primary screen and of the alternate one.
	keys [2]keyStack
	// clusters is whether a reset turns the measure by grapheme cluster on.
	clusters bool
	scheme   uint8
	onColor  func(slot int) (r, g, b uint8, ok bool)
	colours  colours

	// mark waits for the next cell printed.
	mark       Mark
	exit       int
	exited     bool
	progress   Progress
	onProgress func(Progress)
	onNotify   func(title, body string)
	// statuses are the records of the program status protocol by id, and status is the one that stands for them.
	statuses map[string]Status
	status   Status
	onStatus func(Status)

	gfx      graphics
	identity string
	pointer  string

	parser
}

// New returns a Screen of the given size.
func New(cols, rows int, opts Options) *Screen {
	cols, rows = max(cols, 1), max(rows, 1)
	n := opts.Scrollback
	if n == 0 {
		n = defaultScrollback
	}
	s := &Screen{cols: cols, rows: rows, clusters: !opts.Codepoints}
	s.hist.max = max(n, 0)
	s.pri = newGrid(cols, rows)
	s.alt = newGrid(cols, rows)
	s.reset()
	return s
}

func newGrid(cols, rows int) grid {
	g := grid{rows: make([][]Cell, rows), wrapped: make([]bool, rows)}
	for i := range g.rows {
		g.rows[i] = make([]Cell, cols)
		fillBlank(g.rows[i], Style{})
	}
	return g
}

// reset puts every piece of state back to its power-on value except scrollback.
func (s *Screen) reset() {
	s.g = &s.pri
	clearGrid(&s.pri, Style{})
	clearGrid(&s.alt, Style{})
	s.x, s.y, s.pendingWrap = 0, 0, false
	s.style = Style{}
	s.charsets = [2]charset{}
	s.gl = 0
	s.saved = [2]savedCursor{}
	s.top, s.bottom = 0, s.rows-1
	s.modes = Modes{AutoWrap: true, Clusters: s.clusters}
	s.keys = [2]keyStack{}
	s.mark, s.exit, s.exited = 0, 0, false
	s.cursorOn, s.shape, s.blink = true, CursorBlock, false
	s.lastRune, s.lastWidth = 0, 0
	s.tabs = make([]bool, s.cols)
	for i := 0; i < s.cols; i += tabWidth {
		s.tabs[i] = true
	}
	s.parser = parser{osc: s.parser.osc[:0]}
	s.gfx.clear()
	s.pointer = ""
	s.colours = colours{}
}

func clearGrid(g *grid, st Style) {
	for i := range g.rows {
		fillBlank(g.rows[i], st)
		g.wrapped[i] = false
	}
}

// fillBlank sets every cell of row to a blank with the background of st.
// It doubles the filled prefix with copy, which is faster than a store per cell.
func fillBlank(row []Cell, st Style) {
	if len(row) == 0 {
		return
	}
	row[0] = Cell{Width: 1, Style: Style{Bg: st.Bg}}
	for i := 1; i < len(row); i *= 2 {
		copy(row[i:], row[:i])
	}
}

// Reset performs a full reset (RIS).
func (s *Screen) Reset() {
	s.reset()
	s.version++
}

// Size returns the screen size.
func (s *Screen) Size() (cols, rows int) { return s.cols, s.rows }

// Row returns row y of the screen now showing, or nil when y is out of range.
// The slice is a read-only view valid until the next Write or Resize.
func (s *Screen) Row(y int) []Cell {
	if y < 0 || y >= s.rows {
		return nil
	}
	return s.g.rows[y]
}

// RowWrapped reports whether row y continues onto the next row because of autowrap.
func (s *Screen) RowWrapped(y int) bool {
	if y < 0 || y >= s.rows {
		return false
	}
	return s.g.wrapped[y]
}

// HistoryLen returns the number of lines in scrollback.
func (s *Screen) HistoryLen() int { return s.hist.n }

// HistoryRow returns history line i; zero is the oldest line.
func (s *Screen) HistoryRow(i int) []Cell {
	if i < 0 || i >= s.hist.n {
		return nil
	}
	return s.hist.lines[s.hist.slot(i)]
}

// HistoryWrapped reports whether history line i continues onto the next line.
func (s *Screen) HistoryWrapped(i int) bool {
	if i < 0 || i >= s.hist.n {
		return false
	}
	return s.hist.wrapped[s.hist.slot(i)]
}

// Cursor returns the cursor state.
func (s *Screen) Cursor() Cursor {
	return Cursor{X: s.x, Y: s.y, Visible: s.cursorOn, Shape: s.shape, Blink: s.blink, Color: s.colours.get(SlotCursor)}
}

// Modes returns the terminal modes.
func (s *Screen) Modes() Modes { return s.modes }

// Title returns the window title.
func (s *Screen) Title() string { return s.title }

// Cwd returns the reported working directory, or "" when never reported.
func (s *Screen) Cwd() string { return s.cwd }

// OnReply sets the function that receives answers to queries. The slice is valid only during the call.
func (s *Screen) OnReply(fn func([]byte)) { s.onReply = fn }

// OnBell sets the function called on BEL.
func (s *Screen) OnBell(fn func()) { s.onBell = fn }

// OnTitle sets the function called when the title changes.
func (s *Screen) OnTitle(fn func(string)) { s.onTitle = fn }

// OnClipboard sets the function that receives decoded clipboard set requests.
func (s *Screen) OnClipboard(fn func(data []byte)) { s.onClip = fn }

// OnClipboardAsk sets the function called when a program asks what the clipboard holds.
func (s *Screen) OnClipboardAsk(fn func(selection, end string)) { s.onClipAsk = fn }

// SetClusters says whether the terminal that shows the screen measures text
// by grapheme cluster.
func (s *Screen) SetClusters(on bool) {
	s.clusters, s.modes.Clusters = on, on
}

// Version increases on every Write or Resize that changed visible state.
func (s *Screen) Version() uint64 { return s.version }

// String returns the visible screen as plain text with trailing blanks trimmed.
func (s *Screen) String() string {
	var b strings.Builder
	for y, row := range s.g.rows {
		if y > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(strings.TrimRight(s.rowText(row), " "))
	}
	return b.String()
}

func (s *Screen) rowText(row []Cell) string {
	var b strings.Builder
	for _, c := range row {
		b.WriteString(s.Text(c))
	}
	return b.String()
}

func (s *Screen) sendReply() {
	if s.onReply != nil {
		s.onReply(s.reply)
	}
}
