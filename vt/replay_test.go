package vt

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// same checks that a screen built from a replay is the screen it came from.
func same(t *testing.T, want *Screen) {
	t.Helper()
	cols, rows := want.Size()
	got := New(cols, rows, Options{Scrollback: 1000})
	_, err := got.Write(want.Replay())
	require.NoError(t, err)
	require.Equal(t, want.HistoryLen(), got.HistoryLen(), "history lines")
	describe := func(cells []Cell, s *Screen) string {
		var b strings.Builder
		for _, c := range cells {
			fmt.Fprintf(&b, "%s/%d/%v ", s.Text(c), c.Width, c.Style)
		}
		return b.String()
	}
	for i := range want.HistoryLen() {
		assert.Equal(t, describe(want.HistoryRow(i), want), describe(got.HistoryRow(i), got), "history line %d", i)
		assert.Equal(t, want.HistoryWrapped(i), got.HistoryWrapped(i), "history line %d wraps", i)
	}
	for y := range rows {
		assert.Equal(t, describe(want.Row(y), want), describe(got.Row(y), got), "row %d", y)
	}
	assert.Equal(t, want.Cursor(), got.Cursor())
	assert.Equal(t, want.Modes(), got.Modes())
	assert.Equal(t, want.Title(), got.Title())
	assert.Equal(t, want.Cwd(), got.Cwd())
	assert.Equal(t, want.style, got.style, "the pen")
	assert.Equal(t, [2]int{want.top, want.bottom}, [2]int{got.top, got.bottom}, "the scroll region")
	// What a program writes next lands the same way on both.
	next := "\x1b[Knext\r\n\x1b[1;31mred"
	want.Write([]byte(next))
	got.Write([]byte(next))
	assert.Equal(t, want.String(), got.String(), "the next output")
}

func TestAReplayRebuildsAShellScreen(t *testing.T) {
	s := New(20, 5, Options{Scrollback: 100})
	for i := range 12 {
		fmt.Fprintf(s, "\x1b[3%dmline %d\x1b[0m\r\n", i%8, i)
	}
	s.Write([]byte("a long line that wraps past the edge\r\n"))
	s.Write([]byte("wide: 日本語 \x1b[48;2;10;20;30mbg  \x1b[0m"))
	s.Write([]byte("\x1b]2;the title\x07\x1b]7;file://box/srv/work\x07\x1b[1;4m$ "))
	same(t, s)
}

func TestAReplayRebuildsAFullScreenProgram(t *testing.T) {
	s := New(30, 8, Options{Scrollback: 100})
	s.Write([]byte("history 1\r\nhistory 2\r\n$ vim\x1b7"))
	s.Write([]byte("\x1b[?1049h\x1b[?1h\x1b=\x1b[?2004h\x1b[?1002h\x1b[?1006h\x1b[?25l\x1b[5 q"))
	s.Write([]byte("\x1b[2;7r\x1b[?6h\x1b[3;4H\x1b[7minside\x1b[0m\x1b(0lqk"))
	same(t, s)
	assert.True(t, s.Modes().AltScreen)
}

func TestAReplayKeepsTheEmptyScreenEmpty(t *testing.T) {
	same(t, New(10, 3, Options{}))
}
