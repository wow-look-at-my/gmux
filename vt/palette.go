// palette.go holds the colours a program gives its terminal in place of the terminal's own. It entries of
// the palette, the text, the background and the cursor.

package vt

import (
	"strconv"
	"strings"
)

// colours are the colours a program set. A zero colour is the terminal's own.
type colours struct {
	index map[uint8]Color
	// named holds the text, the background and the cursor, in the order of their OSC codes.
	named [3]Color
	// touched is whether a program set or reset any colour here.
	touched bool
}

// slot is where the colour of a slot is kept, or nil for a palette entry.
func (c *colours) slot(slot int) *Color {
	if slot >= SlotCursor && slot <= SlotForeground {
		return &c.named[SlotForeground-slot]
	}
	return nil
}

// get is the colour a program set for a slot, or the zero colour.
func (c *colours) get(slot int) Color {
	if named := c.slot(slot); named != nil {
		return *named
	}
	return c.index[uint8(slot)]
}

func (c *colours) any() bool {
	return len(c.index) > 0 || c.named != [3]Color{}
}

// Recoloured reports whether the program set a colour of its terminal.
func (s *Screen) Recoloured() bool { return s.colours.any() }

// Shown is the colour a cell's colour draws in. That is what the program set for the palette entry, for the text
// or for the background. With none set it is the colour itself.
func (s *Screen) Shown(c Color, background bool) Color {
	slot := SlotForeground
	if background {
		slot = SlotBackground
	}
	if i, ok := c.Index(); ok {
		slot = int(i)
	} else if !c.IsDefault() {
		return c
	}
	if set := s.colours.get(slot); !set.IsDefault() {
		return set
	}
	return c
}

// AdoptColors takes the colours a program set on another screen, unless this screen heard of colours itself.
func (s *Screen) AdoptColors(from *Screen) {
	if s.colours.touched || from == s {
		return
	}
	s.colours.named = from.colours.named
	s.colours.index = nil
	for i, c := range from.colours.index {
		s.setColor(int(i), c)
	}
	s.colours.touched = false
}

// setColor gives a slot a colour. The zero colour gives the terminal's own back.
func (s *Screen) setColor(slot int, c Color) {
	s.colours.touched = true
	s.dirty = true
	if named := s.colours.slot(slot); named != nil {
		*named = c
		return
	}
	if slot < 0 || slot > 255 {
		return
	}
	if c.IsDefault() {
		delete(s.colours.index, uint8(slot))
		return
	}
	if s.colours.index == nil {
		s.colours.index = map[uint8]Color{}
	}
	s.colours.index[uint8(slot)] = c
}

// colorSet runs one colour of an OSC: a question gets an answer under prefix, and a colour is set.
func (s *Screen) colorSet(prefix string, slot int, spec string) {
	if spec == "?" {
		s.colorAnswer(prefix, slot)
		return
	}
	if c, ok := parseColor(spec); ok {
		s.setColor(slot, c)
	}
}

// dynamicColor sets or reports the text, the background and the cursor. A second colour is for the code after.
func (s *Screen) dynamicColor(code int, data string) {
	for i, spec := range strings.Split(data, ";") {
		if code+i > 12 {
			return
		}
		s.colorSet(strconv.Itoa(code+i), 9-code-i, spec)
	}
}

// paletteColor sets or reports each entry in a list of index and colour pairs.
func (s *Screen) paletteColor(data string) {
	fields := strings.Split(data, ";")
	for i := 0; i+1 < len(fields); i += 2 {
		index, err := strconv.Atoi(fields[i])
		if err != nil || index < 0 || index > 255 {
			continue
		}
		s.colorSet("4;"+fields[i], index, fields[i+1])
	}
}

// resetPalette gives the terminal's own colour back to the entries a list names, or to all with no list.
func (s *Screen) resetPalette(data string) {
	s.colours.touched = true
	s.dirty = true
	if data == "" {
		s.colours.index = nil
		return
	}
	for _, field := range strings.Split(data, ";") {
		if index, err := strconv.Atoi(field); err == nil {
			s.setColor(index, 0)
		}
	}
}

// parseColor reads a colour as X11 writes one: rgb:R/G/B with up to hex digits. A part, or # and the parts
// with the same count of digits each.
func parseColor(spec string) (Color, bool) {
	var parts []string
	if rest, ok := strings.CutPrefix(spec, "rgb:"); ok {
		parts = strings.Split(rest, "/")
	} else if rest, ok := strings.CutPrefix(spec, "#"); ok && len(rest)%3 == 0 {
		n := len(rest) / 3
		parts = []string{rest[:n], rest[n : 2*n], rest[2*n:]}
	}
	if len(parts) != 3 {
		return 0, false
	}
	var out [3]uint8
	for i, part := range parts {
		v, err := strconv.ParseUint(part, 16, 16)
		if err != nil || len(part) == 0 || len(part) > 4 {
			return 0, false
		}
		// The digits are a part of the largest value they can spell.
		out[i] = uint8(v * 255 / (1<<(4*len(part)) - 1))
	}
	return RGB(out[0], out[1], out[2]), true
}

// replayColors writes the colours the program set. It first gives every colour back, so the screen that reads it
// knows it was told.
func (s *Screen) replayColors(b *strings.Builder) {
	b.WriteString("\x1b]104\x07\x1b]110\x07\x1b]111\x07\x1b]112\x07")
	spec := func(c Color) string {
		r, g, bl, _ := c.RGB()
		hex := func(v uint8) string { return strconv.FormatUint(uint64(v)|0x100, 16)[1:] }
		return "rgb:" + hex(r) + "/" + hex(g) + "/" + hex(bl)
	}
	for i := range 256 {
		if c := s.colours.index[uint8(i)]; !c.IsDefault() {
			b.WriteString("\x1b]4;" + strconv.Itoa(i) + ";" + spec(c) + "\x07")
		}
	}
	for i, c := range s.colours.named {
		if !c.IsDefault() {
			b.WriteString("\x1b]" + strconv.Itoa(10+i) + ";" + spec(c) + "\x07")
		}
	}
}
