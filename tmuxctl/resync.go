// resync.go holds the resync: the commands that read a pane's whole screen, and the bytes that draw it again.

package tmuxctl

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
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
	"mouse_standard_flag", "mouse_button_flag", "mouse_any_flag", "mouse_sgr_flag",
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

// Resync is the commands that read a pane's whole screen. They pause the pane's output, read its state and its
// text, and let its output go on from that moment. Sent as one line, they run with nothing from the pane between
// them, so the screen they read and the output after them join exactly.
//
// An old tmux cannot pause a pane: see Pauses. It gets a command that does nothing in the place of the pause and
// of the continue. The line still runs whole, and the output after its answer is the output after the screen.
func Resync(pane string, pauses bool) []Cmd {
	pause, resume := Cmd{"refresh-client", "-A", pane + ":pause"}, Cmd{"refresh-client", "-A", pane + ":continue"}
	if !pauses {
		pause, resume = Cmd{"display-message", "-p", ""}, Cmd{"display-message", "-p", ""}
	}
	return []Cmd{
		pause,
		{"display-message", "-p", "-t", pane, stateFormat},
		{"capture-pane", "-p", "-e", "-J", "-t", pane, "-S", "-", "-E", "-1"},
		{"capture-pane", "-p", "-e", "-J", "-t", pane, "-S", "0", "-E", "-"},
		resume,
		{"capture-pane", "-p", "-e", "-J", "-a", "-t", pane, "-S", "0", "-E", "-"},
	}
}

// Pauses reports whether a tmux version pauses a pane for one client and
// takes client flags. An older tmux has neither.
func Pauses(version string) bool {
	major, minor, ok := Version(version)
	return !ok || major > 3 || (major == 3 && minor >= 2)
}

// Version reads the numbers of a tmux version such as 3.2a or next-3.5. ok is false for a version with no number,
// such as master.
func Version(version string) (major, minor int, ok bool) {
	version = strings.TrimPrefix(version, "next-")
	first, rest, _ := strings.Cut(version, ".")
	digits := rest
	for i, r := range rest {
		if r < '0' || r > '9' {
			digits = rest[:i]
			break
		}
	}
	major, err := strconv.Atoi(first)
	if err != nil {
		return 0, 0, false
	}
	minor, _ = strconv.Atoi(digits)
	return major, minor, true
}

// The answers of a resync, by place.
const (
	answerPause = iota
	answerState
	answerHistory
	answerScreen
	answerContinue
	answerAside
)

// steps names each answer of a resync, by place, so an error says which tmux refused.
var steps = []string{"the pause", "the state", "the history", "the screen", "the continue", "the primary screen"}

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
	mouseAny            bool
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
		mouseStandard: flag(12), mouseButton: flag(13), mouseAny: flag(14), mouseSGR: flag(15),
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
	if len(results) != len(steps) {
		return Screen{}, errors.New("a resync has the wrong number of answers")
	}
	for _, i := range []int{answerPause, answerState, answerHistory, answerScreen, answerContinue} {
		if results[i].Err {
			return Screen{}, fmt.Errorf("tmux refused %s: %s", steps[i], results[i].Error())
		}
	}
	s, err := parseState(results[answerState].Lines)
	if err != nil {
		return Screen{}, err
	}
	primary, alternate := results[answerScreen].Lines, []string(nil)
	if s.alternate {
		// While a program uses the alternate screen, -a reads the primary screen tmux keeps aside.
		if results[answerAside].Err {
			return Screen{}, fmt.Errorf("tmux refused %s: %s", steps[answerAside], results[answerAside].Error())
		}
		primary, alternate = results[answerAside].Lines, results[answerScreen].Lines
	}

	var b bytes.Buffer
	if s.history > 0 {
		// Each line of history is a whole line, joined where it wrapped. The terminal wraps it again at its width.
		for _, line := range results[answerHistory].Lines {
			b.WriteString(line)
			b.WriteString("\x1b[0m\r\n")
		}
	}
	rows(&b, primary)
	if s.alternate {
		if s.savedX >= 0 && s.savedY >= 0 {
			fmt.Fprintf(&b, "\x1b[%d;%dH", s.savedY+1, s.savedX+1)
		}
		b.WriteString("\x1b[?1049h\x1b[H")
		rows(&b, alternate)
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
		// The widest mouse mode goes first: tmux also sets the narrower flag, and the last write wins.
		{s.mouseAny, "\x1b[?1003h"},
		{s.mouseButton, "\x1b[?1002h"},
		{s.mouseStandard, "\x1b[?1000h"},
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

// rows writes whole lines where the cursor is, a line break between each, so a wrapped line stays one line.
func rows(b *bytes.Buffer, screen []string) {
	for i, line := range screen {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(line)
		b.WriteString("\x1b[0m")
	}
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
