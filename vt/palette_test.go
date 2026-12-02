package vt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAProgramGivesItsTerminalColours(t *testing.T) {
	s := New(20, 3, Options{})
	var replies []string
	s.OnReply(func(b []byte) { replies = append(replies, string(b)) })
	s.OnColor(func(slot int) (r, g, b uint8, ok bool) { return 1, 2, 3, slot != 7 })
	assert.False(t, s.Recoloured())
	assert.Equal(t, Indexed(1), s.Shown(Indexed(1), false), "a colour nobody set draws as itself")

	s.Write([]byte("\x1b]4;1;rgb:ff/80/00;2;#0f0;300;#fff;3;no colour\x07"))
	s.Write([]byte("\x1b]10;#102030;rgb:f/0/8\x1b\\\x1b]12;#aabbccddeeff\x07"))
	assert.True(t, s.Recoloured())
	assert.Equal(t, RGB(0xff, 0x80, 0), s.Shown(Indexed(1), false))
	assert.Equal(t, RGB(0, 0xff, 0), s.Shown(Indexed(2), true), "a palette entry is the same colour behind the text")
	assert.Equal(t, Indexed(3), s.Shown(Indexed(3), false), "a colour in no form is not set")
	assert.Equal(t, RGB(0x10, 0x20, 0x30), s.Shown(Color(0), false), "the text with no colour of its own")
	assert.Equal(t, RGB(0xff, 0, 0x88), s.Shown(Color(0), true), "a second colour is for the background")
	assert.Equal(t, RGB(9, 9, 9), s.Shown(RGB(9, 9, 9), false), "a true colour is nobody's to change")
	assert.Equal(t, RGB(0xaa, 0xcc, 0xee), s.Cursor().Color)

	// A question is answered with what the program set, and with the terminal's own for the rest.
	s.Write([]byte("\x1b]4;1;?;7;?;9;?\x07\x1b]11;?\x1b\\\x1b]12;?\x07"))
	assert.Equal(t, []string{
		"\x1b]4;1;rgb:ffff/8080/0000\x07",
		"\x1b]4;9;rgb:0101/0202/0303\x07",
		"\x1b]11;rgb:ffff/0000/8888\x1b\\",
		"\x1b]12;rgb:aaaa/cccc/eeee\x07",
	}, replies)

	// Each colour goes back alone, the palette by entry or whole.
	s.Write([]byte("\x1b]104;1\x07\x1b]110\x07"))
	assert.Equal(t, Indexed(1), s.Shown(Indexed(1), false))
	assert.Equal(t, Color(0), s.Shown(Color(0), false))
	assert.True(t, s.Recoloured())
	s.Write([]byte("\x1b]104\x07\x1b]111\x07\x1b]112\x07"))
	assert.False(t, s.Recoloured())
	assert.Equal(t, Color(0), s.Cursor().Color)

	s.Write([]byte("\x1b]11;#000\x07\x1bc"))
	assert.False(t, s.Recoloured(), "a reset of the terminal gives every colour back")
}

func TestTheColoursOfAProgramOutliveItsScreen(t *testing.T) {
	s := New(20, 3, Options{})
	s.Write([]byte("\x1b]4;5;#123456\x07\x1b]11;#000001\x07text"))

	// A replay says what the colours are, so the screen that reads it has them.
	replay := string(s.Replay())
	assert.Contains(t, replay, "\x1b]4;5;rgb:12/34/56\x07")
	assert.Contains(t, replay, "\x1b]11;rgb:00/00/01\x07")
	copied := New(20, 3, Options{})
	copied.Write([]byte(replay))
	assert.Equal(t, RGB(0x12, 0x34, 0x56), copied.Shown(Indexed(5), false))
	assert.Equal(t, RGB(0, 0, 1), copied.Shown(Color(0), true))
	assert.Equal(t, strings.TrimRight(s.String(), "\n"), strings.TrimRight(copied.String(), "\n"))

	// A screen built from captures heard of no colour, and takes them from the screen it replaces.
	captured := New(20, 3, Options{})
	captured.Write([]byte("text"))
	captured.AdoptColors(s)
	assert.Equal(t, RGB(0x12, 0x34, 0x56), captured.Shown(Indexed(5), false))
	assert.Equal(t, RGB(0, 0, 1), captured.Shown(Color(0), true))

	// A screen that was told the colours keeps what it was told.
	plain := New(20, 3, Options{})
	told := New(20, 3, Options{})
	told.Write(plain.Replay())
	told.AdoptColors(s)
	assert.False(t, told.Recoloured())
}
