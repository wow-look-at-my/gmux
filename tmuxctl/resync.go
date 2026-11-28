// resync.go holds the resync: the commands that read a pane's whole screen, and the bytes that draw it again.

package tmuxctl

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/vt"
)

// Screen is a pane's screen as bytes that a fresh terminal of its size reads.
type Screen struct {
	Cols, Rows int
	Bytes      []byte
}

// stateFields is what a resync reads about a pane. The title goes last, because it may hold any text.
var stateFields = []string{
	"pane_width", "pane_height", "history_size", "alternate_on",
	"cursor_x", "cursor_y", "cursor_flag", "insert_flag",
	"keypad_cursor_flag", "keypad_flag", "wrap_flag", "origin_flag",
	"mouse_standard_flag", "mouse_button_flag", "mouse_all_flag", "mouse_sgr_flag",
	"scroll_region_upper", "scroll_region_lower", "alternate_saved_x", "alternate_saved_y",
	"pane_title",
}

// stateFormat reads every field of stateFields on one line, a tab between each.
var stateFormat = func() string {
	parts := make([]string, len(stateFields))
	for i, field := range stateFields {
		parts[i] = "#{" + field + "}"
	}
	return strings.Join(parts, "\t")
}()

// Resync reads a pane's whole screen on one line, so the screen and the output after it join exactly.
func Resync(pane string) []Cmd {
	return []Cmd{
		// Paused, never switched off: switching off a printing pane's output ends the tmux server.
		{"refresh-client", "-A", pane + ":pause"},
		{"display-message", "-p", "-t", pane, stateFormat},
		{"capture-pane", "-p", "-e", "-J", "-t", pane, "-S", "-", "-E", "-1"},
		{"capture-pane", "-p", "-e", "-N", "-t", pane, "-S", "0", "-E", "-"},
		{"capture-pane", "-p", "-J", "-N", "-t", pane, "-S", "0", "-E", "-"},
		{"refresh-client", "-A", pane + ":continue"},
		// The screen tmux keeps aside: it fails when there is none, so it comes last, where it skips nothing.
		{"capture-pane", "-p", "-e", "-N", "-a", "-t", pane, "-S", "0", "-E", "-"},
	}
}

// The answers of a resync, by place.
const (
	answerPause = iota
	answerState
	answerHistory
	answerScreen
	answerJoined
	answerContinue
	answerAside
)

// paneState is what display-message reported.
type paneState struct {
	cols, rows, history int
	alternate           bool
	x, y                int
	cursor, insert      bool
	appCursor, keypad   bool
	wrap, origin        bool
	mouseStandard       bool
	mouseButton         bool
	mouseAll            bool
	mouseSGR            bool
	top, bottom         int
	savedX, savedY      int
	title               string
}

func parseState(lines []string) (paneState, error) {
	line := strings.Join(lines, " ")
	fields := strings.SplitN(line, "\t", len(stateFields))
	if len(fields) != len(stateFields) {
		return paneState{}, fmt.Errorf("tmux reported %d of the pane's fields", len(fields))
	}
	num := func(i int) int {
		v, err := strconv.ParseInt(fields[i], 10, 64)
		if err != nil || v > 1<<31 {
			// tmux writes an unset position as the largest unsigned number.
			return -1
		}
		return int(v)
	}
	flag := func(i int) bool { return fields[i] == "1" }
	s := paneState{
		cols: num(0), rows: num(1), history: num(2), alternate: flag(3),
		x: num(4), y: num(5), cursor: flag(6), insert: flag(7),
		appCursor: flag(8), keypad: flag(9), wrap: flag(10), origin: flag(11),
		mouseStandard: flag(12), mouseButton: flag(13), mouseAll: flag(14), mouseSGR: flag(15),
		top: num(16), bottom: num(17), savedX: num(18), savedY: num(19),
		title: fields[20],
	}
	if s.cols < 1 || s.rows < 1 {
		return paneState{}, fmt.Errorf("tmux reported a pane of %q by %q", fields[0], fields[1])
	}
	return s, nil
}

// ParseResync turns the answers to Resync into a screen.
func ParseResync(results []Result) (Screen, error) {
	if len(results) != len(Resync("")) {
		return Screen{}, errors.New("a resync has the wrong number of answers")
	}
	for _, i := range []int{answerPause, answerState, answerHistory, answerScreen, answerJoined, answerContinue} {
		if results[i].Err {
			return Screen{}, fmt.Errorf("tmux could not read the pane: %s", results[i].Error())
		}
	}
	s, err := parseState(results[answerState].Lines)
	if err != nil {
		return Screen{}, err
	}
	primary, alternate := results[answerScreen].Lines, []string(nil)
	marks := wrapped(primary, results[answerJoined].Lines, s.cols)
	if s.alternate {
		// While a program uses the alternate screen, -a reads the primary screen tmux keeps aside.
		if results[answerAside].Err {
			return Screen{}, fmt.Errorf("tmux could not read the primary screen: %s", results[answerAside].Error())
		}
		primary, alternate = results[answerAside].Lines, results[answerScreen].Lines
		marks = nil
	}

	var b bytes.Buffer
	if s.history > 0 {
		// Each line of history is a whole line, joined where it wrapped. The terminal wraps it again at its width.
		for _, line := range results[answerHistory].Lines {
			b.WriteString(line)
			b.WriteString("\x1b[0m\r\n")
		}
	}
	rows(&b, primary, marks, s.rows)
	if s.alternate {
		if s.savedX >= 0 && s.savedY >= 0 {
			fmt.Fprintf(&b, "\x1b[%d;%dH", s.savedY+1, s.savedX+1)
		}
		b.WriteString("\x1b[?1049h\x1b[H")
		rows(&b, alternate, nil, s.rows)
	}
	if s.top >= 0 && s.bottom >= 0 && (s.top != 0 || s.bottom != s.rows-1) {
		fmt.Fprintf(&b, "\x1b[%d;%dr", s.top+1, s.bottom+1)
	}
	y := s.y
	if s.origin {
		b.WriteString("\x1b[?6h")
		y -= max(0, s.top)
	}
	fmt.Fprintf(&b, "\x1b[%d;%dH", y+1, s.x+1)
	for _, mode := range []struct {
		on  bool
		seq string
	}{
		{s.insert, "\x1b[4h"},
		{s.appCursor, "\x1b[?1h"},
		{s.keypad, "\x1b="},
		{s.mouseStandard, "\x1b[?1000h"},
		{s.mouseButton, "\x1b[?1002h"},
		{s.mouseAll, "\x1b[?1003h"},
		{s.mouseSGR, "\x1b[?1006h"},
		{!s.wrap, "\x1b[?7l"},
		{!s.cursor, "\x1b[?25l"},
	} {
		if mode.on {
			b.WriteString(mode.seq)
		}
	}
	if title := printableText(s.title); title != "" {
		b.WriteString("\x1b]2;" + title + "\x07")
	}
	return Screen{Cols: s.cols, Rows: s.rows, Bytes: b.Bytes()}, nil
}

// rows writes the rows of a screen where the cursor is, a line break between
// each, so the last row scrolls nothing. After the history, they push the
// history off the screen.
func rows(b *bytes.Buffer, lines []string, marks []bool, n int) {
	for i := range n {
		if i > 0 && !(i-1 < len(marks) && marks[i-1]) {
			b.WriteString("\r\n")
		}
		if i < len(lines) {
			b.WriteString(lines[i])
		}
		b.WriteString("\x1b[0m")
	}
}

// wrapped marks the rows of a screen that wrap into the next. joined is the same screen with each wrapped row
// joined to the next. A row is marked only where this terminal measures it as wide as the screen, so it wraps
// exactly where tmux's did.
func wrapped(rows, joined []string, cols int) []bool {
	marks := make([]bool, len(rows))
	i := 0
	for _, line := range joined {
		for i < len(rows) {
			row := plainText(rows[i])
			if len(line) > len(row) && strings.HasPrefix(line, row) && vt.TextWidth(row) == cols {
				marks[i] = true
				line = line[len(row):]
				i++
				continue
			}
			i++
			break
		}
	}
	return marks
}

// plainText drops the escape sequences of captured text.
func plainText(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i >= len(s) {
			break
		}
		switch s[i] {
		case '[':
			for i++; i < len(s) && (s[i] < 0x40 || s[i] > 0x7e); i++ {
			}
		case ']':
			for i++; i < len(s); i++ {
				if s[i] == 0x07 {
					break
				}
				if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
					i++
					break
				}
			}
		}
	}
	return b.String()
}

// printableText drops the control characters of a title.
func printableText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
}
