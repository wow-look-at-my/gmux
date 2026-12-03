// Package ttytest gives a test a terminal to hand to a client, and reads back what was drawn on it.
package ttytest

import (
	"encoding/base64"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// Wait is how long a test waits for the screen to show something.
const Wait = 15 * time.Second

// Screen is a terminal as a test sees it: the far end of the terminal a client hands over, drawn by the emulator.
type Screen struct {
	t      testing.TB
	// alike is pairs of texts that Shows, Gone and Find read as one: the first of a pair reads as the second.
	alike *strings.Replacer
	master *os.File
	// TTY is the end a client uses as its terminal.
	TTY *os.File

	mu sync.Mutex
	vt *vt.Screen
	// clipboard is what the terminal's clipboard holds, and shared is whether it tells a program that asks.
	clipboard string
	shared    bool
}

// Open opens a terminal of the given size and starts reading what is drawn on it.
func Open(t testing.TB, cols, rows int) *Screen {
	t.Helper()
	master, slave, err := pty.Open(cols, rows)
	require.NoError(t, err)
	s := &Screen{t: t, master: master, TTY: slave, vt: vt.New(cols, rows, vt.Options{})}
	// The terminal answers what the program on it asks, as a real one does.
	s.vt.OnReply(func(b []byte) { _, _ = master.Write(b) })
	s.vt.OnClipboard(func(data []byte) { s.clipboard = string(data) })
	s.vt.OnClipboardAsk(func(selection, end string) {
		if s.shared {
			held := base64.StdEncoding.EncodeToString([]byte(s.clipboard))
			_, _ = master.Write([]byte("\x1b]52;" + selection + ";" + held + end))
		}
	})
	t.Cleanup(func() {
		master.Close()
		slave.Close()
	})
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				s.Feed(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	return s
}

// Hangup takes the terminal away, the way a closed window does. The client's end stays open and stops working.
func (s *Screen) Hangup() {
	_ = s.master.Close()
}

// Feed draws bytes on the screen, as if the program on the terminal had written them.
func (s *Screen) Feed(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vt.Write(b)
}

// SetClipboard puts a text in the terminal's clipboard.
func (s *Screen) SetClipboard(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clipboard, s.shared = text, true
}

// Clipboard is what the terminal's clipboard holds.
func (s *Screen) Clipboard() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clipboard
}

// Text is what the screen shows.
func (s *Screen) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vt.String()
}

// Modes is the terminal modes the program on the terminal has set.
func (s *Screen) Modes() vt.Modes {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vt.Modes()
}

// Title is the name the program on the terminal gave its window.
func (s *Screen) Title() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vt.Title()
}

// Pictures are the pictures the screen shows: the ones a cell on it stands
// for, each time.
func (s *Screen) Pictures() []vt.Picture {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []vt.Picture
	seen := set.New[uint32]()
	_, rows := s.vt.Size()
	for y := range rows {
		var left vt.PictureCell
		for _, c := range s.vt.Row(y) {
			at, ok := s.vt.PictureAt(c, left)
			left = at
			if !ok || seen.Contains(at.Key) {
				continue
			}
			seen.Add(at.Key)
			if picture, ok := s.vt.Picture(at.Key); ok {
				found = append(found, picture)
			}
		}
	}
	return found
}

// CursorVisible reports whether the cursor shows.
func (s *Screen) CursorVisible() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vt.Cursor().Visible
}

// Alike makes Shows, Gone and Find read each first text of some pairs as the second. A test uses it for a mark
// that comes and goes by the timing of a program, and that the test is not about.
func (s *Screen) Alike(pairs ...string) { s.alike = strings.NewReplacer(pairs...) }

// read is the text of the screen as Shows, Gone and Find match it.
func (s *Screen) read() string {
	if s.alike == nil {
		return s.Text()
	}
	return s.alike.Replace(s.Text())
}

// Shows waits until the screen holds text.
func (s *Screen) Shows(text string) {
	s.t.Helper()
	if !assert.Eventually(s.t, func() bool { return strings.Contains(s.read(), text) }, Wait, 10*time.Millisecond) {
		s.t.Fatalf("the terminal never showed %q. It shows:\n%s", text, s.Text())
	}
}

// Gone waits until the screen no longer holds text.
func (s *Screen) Gone(text string) {
	s.t.Helper()
	require.Eventually(s.t, func() bool { return !strings.Contains(s.read(), text) }, Wait, 10*time.Millisecond,
		"the terminal kept showing %q", text)
}

// Send types input on the terminal.
func (s *Screen) Send(input string) {
	s.t.Helper()
	_, err := s.master.WriteString(input)
	require.NoError(s.t, err)
}

// Find is the cell where text starts on the screen.
func (s *Screen) Find(text string) (x, y int) {
	s.t.Helper()
	for row, line := range strings.Split(s.read(), "\n") {
		if at := strings.Index(line, text); at >= 0 {
			return len([]rune(line[:at])), row
		}
	}
	require.Fail(s.t, "not on screen", "%q", text)
	return 0, 0
}

// Click presses and releases the left button on a cell, the way a terminal reports it.
func (s *Screen) Click(x, y int) {
	s.t.Helper()
	at := strconv.Itoa(x+1) + ";" + strconv.Itoa(y+1)
	s.Send("\x1b[<0;" + at + "M\x1b[<0;" + at + "m")
}

// Move puts the pointer on a cell with no button held, the way a terminal reports it.
func (s *Screen) Move(x, y int) {
	s.t.Helper()
	s.Send("\x1b[<35;" + strconv.Itoa(x+1) + ";" + strconv.Itoa(y+1) + "M")
}

// Style is how a cell of the screen is drawn.
func (s *Screen) Style(x, y int) vt.Style {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vt.Row(y)[x].Style
}

// Resize changes the terminal's size and tells this process, the way a terminal tells its foreground program.
func (s *Screen) Resize(cols, rows int) {
	s.t.Helper()
	s.mu.Lock()
	s.vt.Resize(cols, rows)
	s.mu.Unlock()
	require.NoError(s.t, pty.SetSize(s.master, cols, rows))
	require.NoError(s.t, syscall.Kill(os.Getpid(), syscall.SIGWINCH))
}
