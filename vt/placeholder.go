// placeholder.go holds the cells that stand for a picture. This covers the character a program prints for one,
// and the marks that number its row and its column.
package vt

import (
	"strconv"
	"strings"
)

// Placeholder is the character that stands for one cell of a picture.
const Placeholder rune = 0x10EEEE

// placed is the character of a cell the screen itself gave to a picture.
const placed rune = 0x10EEED

// MaxPictureCells is how many rows or columns of cells a picture takes at most: the marks number no more.
const MaxPictureCells = 297

// rowColumnMarks are the marks of the graphics protocol that number a row or a column, in order.
const rowColumnMarks = "0305 030D 030E 0310 0312 033D 033E 033F 0346 034A 034B 034C 0350 0351 0352 0357 035B 0363 0364 0365 " +
	"0366 0367 0368 0369 036A 036B 036C 036D 036E 036F 0483 0484 0485 0486 0487 0592 0593 0594 0595 0597 " +
	"0598 0599 059C 059D 059E 059F 05A0 05A1 05A8 05A9 05AB 05AC 05AF 05C4 0610 0611 0612 0613 0614 0615 " +
	"0616 0617 0657 0658 0659 065A 065B 065D 065E 06D6 06D7 06D8 06D9 06DA 06DB 06DC 06DF 06E0 06E1 06E2 " +
	"06E4 06E7 06E8 06EB 06EC 0730 0732 0733 0735 0736 073A 073D 073F 0740 0741 0743 0745 0747 0749 074A " +
	"07EB 07EC 07ED 07EE 07EF 07F0 07F1 07F3 0816 0817 0818 0819 081B 081C 081D 081E 081F 0820 0821 0822 " +
	"0823 0825 0826 0827 0829 082A 082B 082C 082D 0951 0953 0954 0F82 0F83 0F86 0F87 135D 135E 135F 17DD " +
	"193A 1A17 1A75 1A76 1A77 1A78 1A79 1A7A 1A7B 1A7C 1B6B 1B6D 1B6E 1B6F 1B70 1B71 1B72 1B73 1CD0 1CD1 " +
	"1CD2 1CDA 1CDB 1CE0 1DC0 1DC1 1DC3 1DC4 1DC5 1DC6 1DC7 1DC8 1DC9 1DCB 1DCC 1DD1 1DD2 1DD3 1DD4 1DD5 " +
	"1DD6 1DD7 1DD8 1DD9 1DDA 1DDB 1DDC 1DDD 1DDE 1DDF 1DE0 1DE1 1DE2 1DE3 1DE4 1DE5 1DE6 1DFE 20D0 20D1 " +
	"20D4 20D5 20D6 20D7 20DB 20DC 20E1 20E7 20E9 20F0 2CEF 2CF0 2CF1 2DE0 2DE1 2DE2 2DE3 2DE4 2DE5 2DE6 " +
	"2DE7 2DE8 2DE9 2DEA 2DEB 2DEC 2DED 2DEE 2DEF 2DF0 2DF1 2DF2 2DF3 2DF4 2DF5 2DF6 2DF7 2DF8 2DF9 2DFA " +
	"2DFB 2DFC 2DFD 2DFE 2DFF A66F A67C A67D A6F0 A6F1 A8E0 A8E1 A8E2 A8E3 A8E4 A8E5 A8E6 A8E7 A8E8 A8E9 " +
	"A8EA A8EB A8EC A8ED A8EE A8EF A8F0 A8F1 AAB0 AAB2 AAB3 AAB7 AAB8 AABE AABF AAC1 FE20 FE21 FE22 FE23 " +
	"FE24 FE25 FE26 10A0F 10A38 1D185 1D186 1D187 1D188 1D189 1D1AA 1D1AB 1D1AC 1D1AD 1D242 1D243 1D244"

// marks is the mark of each number, and markIndex the number of each mark.
var marks, markIndex = func() ([]rune, map[rune]int) {
	fields := strings.Fields(rowColumnMarks)
	list, index := make([]rune, len(fields)), make(map[rune]int, len(fields))
	for i, field := range fields {
		code, err := strconv.ParseUint(field, 16, 32)
		if err != nil {
			panic(err)
		}
		list[i], index[rune(code)] = rune(code), i
	}
	return list, index
}()

// PlaceholderText is the text of the cell that shows row and col of a picture: the placeholder and its marks.
func PlaceholderText(row, col int) string {
	if row < 0 || row >= len(marks) || col < 0 || col >= len(marks) {
		return string(Placeholder)
	}
	return string([]rune{Placeholder, marks[row], marks[col]})
}

// PictureCell is the part of a picture that one cell shows.
type PictureCell struct {
	// Key names the picture on its screen. Zero is no picture.
	Key      uint32
	Row, Col int
	// id and place are the picture and the placement a program named with the cell's colours.
	id, place uint32
}

// colourNumber is the number a colour stands for in a placeholder: a palette index, or the bits of a true colour.
func colourNumber(c Color) uint32 {
	if i, ok := c.Index(); ok {
		return uint32(i)
	}
	if r, g, b, ok := c.RGB(); ok {
		return uint32(r)<<16 | uint32(g)<<8 | uint32(b)
	}
	return 0
}

// IsPicture reports whether a cell stands for a part of a picture. It is cheap, for a caller that draws every cell.
func (c Cell) IsPicture() bool { return c.r == Placeholder || c.r == placed }

// PictureAt says which part of which picture a cell shows. left is the answer for the cell before it on its row:
// a placeholder that numbers no place of its own goes on from there. ok is false for a cell that shows none, and
// for one whose picture is gone.
func (s *Screen) PictureAt(c Cell, left PictureCell) (at PictureCell, ok bool) {
	switch c.r {
	case placed:
		at.Key = colourNumber(c.Style.Fg)
		place := colourNumber(c.Style.Bg)
		at.Row, at.Col = int(place>>12), int(place&0xfff)
		_, ok = s.gfx.pictures[at.Key]
		return at, ok
	case Placeholder:
	default:
		return at, false
	}
	at.id, at.place = colourNumber(c.Style.Fg), colourNumber(s.StrokeColor(c.Style))
	numbers := [3]int{-1, -1, -1}
	if c.g != 0 {
		n := 0
		for i, r := range s.Text(c) {
			if i == 0 {
				continue
			}
			index, known := markIndex[r]
			if !known || n == len(numbers) {
				break
			}
			numbers[n] = index
			n++
		}
	}
	if numbers[2] >= 0 {
		at.id |= uint32(numbers[2]) << 24
	}
	follows := left.id == at.id && left.place == at.place && left.id != 0
	switch {
	case numbers[0] >= 0 && numbers[1] >= 0:
		at.Row, at.Col = numbers[0], numbers[1]
	case numbers[0] >= 0 && follows && left.Row == numbers[0]:
		at.Row, at.Col = numbers[0], left.Col+1
	case numbers[0] >= 0:
		at.Row = numbers[0]
	case follows:
		at.Row, at.Col = left.Row, left.Col+1
	}
	at.Key, ok = s.gfx.virtualKey(at.id, at.place)
	return at, ok
}
