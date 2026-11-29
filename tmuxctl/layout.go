// layout.go holds tmux's layout strings: how a window's panes are placed, written as text with a checksum.

package tmuxctl

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/layout"
)

// ParseLayout reads a layout string such as tmux's window_layout. A pane's ID is tmux's number for it.
func ParseLayout(s string) (layout.Cell, error) {
	sum, body, ok := strings.Cut(s, ",")
	if !ok || len(sum) != 4 {
		return layout.Cell{}, fmt.Errorf("a layout has no checksum: %q", s)
	}
	want, err := strconv.ParseUint(sum, 16, 16)
	if err != nil {
		return layout.Cell{}, fmt.Errorf("a layout has a malformed checksum: %q", s)
	}
	if got := checksum(body); uint64(got) != want {
		return layout.Cell{}, fmt.Errorf("a layout's checksum is %04x, not %s", got, sum)
	}
	p := &layoutParser{s: body}
	c, err := p.cell()
	if err != nil {
		return layout.Cell{}, err
	}
	if p.i != len(p.s) {
		return layout.Cell{}, fmt.Errorf("a layout has text after its end: %q", p.s[p.i:])
	}
	return c, nil
}

// FormatLayout writes a layout as tmux reads it in select-layout.
func FormatLayout(c layout.Cell) string {
	var b strings.Builder
	writeCell(&b, c)
	body := b.String()
	return fmt.Sprintf("%04x,%s", checksum(body), body)
}

func writeCell(b *strings.Builder, c layout.Cell) {
	fmt.Fprintf(b, "%dx%d,%d,%d", c.W, c.H, c.X, c.Y)
	if len(c.Kids) == 0 {
		fmt.Fprintf(b, ",%d", c.ID)
		return
	}
	open, end := byte('{'), byte('}')
	if c.Dir == layout.Rows {
		open, end = '[', ']'
	}
	b.WriteByte(open)
	for i, kid := range c.Kids {
		if i > 0 {
			b.WriteByte(',')
		}
		writeCell(b, kid)
	}
	b.WriteByte(end)
}

// checksum is tmux's checksum of a layout's body.
func checksum(body string) uint16 {
	var sum uint16
	for i := 0; i < len(body); i++ {
		sum = (sum >> 1) | ((sum & 1) << 15)
		sum += uint16(body[i])
	}
	return sum
}

type layoutParser struct {
	s string
	i int
}

func (p *layoutParser) number() (int, error) {
	start := p.i
	for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
		p.i++
	}
	if start == p.i {
		return 0, fmt.Errorf("a layout lacks a number at %q", p.s[start:])
	}
	return strconv.Atoi(p.s[start:p.i])
}

func (p *layoutParser) expect(b byte) error {
	if p.i >= len(p.s) || p.s[p.i] != b {
		return fmt.Errorf("a layout lacks %q at %q", b, p.s[min(p.i, len(p.s)):])
	}
	p.i++
	return nil
}

// cell reads one cell: its size and place, then a pane number or a list of cells in braces or brackets.
func (p *layoutParser) cell() (layout.Cell, error) {
	var c layout.Cell
	var err error
	if c.W, err = p.number(); err != nil {
		return c, err
	}
	if err = p.expect('x'); err != nil {
		return c, err
	}
	if c.H, err = p.number(); err != nil {
		return c, err
	}
	if err = p.expect(','); err != nil {
		return c, err
	}
	if c.X, err = p.number(); err != nil {
		return c, err
	}
	if err = p.expect(','); err != nil {
		return c, err
	}
	if c.Y, err = p.number(); err != nil {
		return c, err
	}
	if p.i >= len(p.s) {
		return c, fmt.Errorf("a layout ends inside a cell")
	}
	switch p.s[p.i] {
	case ',':
		p.i++
		id, err := p.number()
		if err != nil {
			return c, err
		}
		c.ID = layout.ID(id)
		return c, nil
	case '{', '[':
		c.Dir = layout.Columns
		end := byte('}')
		if p.s[p.i] == '[' {
			c.Dir, end = layout.Rows, ']'
		}
		p.i++
		for {
			kid, err := p.cell()
			if err != nil {
				return c, err
			}
			c.Kids = append(c.Kids, kid)
			if p.i < len(p.s) && p.s[p.i] == ',' {
				p.i++
				continue
			}
			if err := p.expect(end); err != nil {
				return c, err
			}
			return c, nil
		}
	}
	return c, fmt.Errorf("a layout has %q where a pane or a split belongs", p.s[p.i])
}
