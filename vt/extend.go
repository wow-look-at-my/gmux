// extend.go holds what a style keeps outside its cells: the colour of an underline and the target of a link.
package vt

// styleExt is the part of a style that few cells have.
type styleExt struct {
	stroke Color
	link   string
}

// maxExts is the size limit of the table of extras: a style holds its index in several bits.
const maxExts = 1<<16 - 1

func (s *Screen) ext(st Style) styleExt {
	if st.ext == 0 || int(st.ext) > len(s.exts) {
		return styleExt{}
	}
	return s.exts[st.ext-1]
}

// StrokeColor returns the colour of a style's underline, or the default colour for one drawn in the text colour.
func (s *Screen) StrokeColor(st Style) Color { return s.ext(st).stroke }

// Link returns the target of a style's hyperlink, or "" for none.
func (s *Screen) Link(st Style) string { return s.ext(st).link }

// Extended reports whether a style has extras, which belong to the screen that made it.
func (st Style) Extended() bool { return st.ext != 0 }

// internExt returns the table reference for e, or zero when e is empty or the table stays full.
func (s *Screen) internExt(e styleExt) uint16 {
	if e == (styleExt{}) {
		return 0
	}
	if ref, ok := s.extIndex[e]; ok {
		return ref
	}
	if len(s.exts) >= maxExts {
		s.compactExts()
		if len(s.exts) >= maxExts {
			return 0
		}
	}
	if s.extIndex == nil {
		s.extIndex = make(map[styleExt]uint16)
	}
	s.exts = append(s.exts, e)
	ref := uint16(len(s.exts))
	s.extIndex[e] = ref
	return ref
}

// compactExts drops the extras no cell uses and renumbers the rest.
func (s *Screen) compactExts() {
	renumber := make(map[uint16]uint16)
	var kept []styleExt
	index := make(map[styleExt]uint16)
	move := func(st *Style) {
		if st.ext == 0 {
			return
		}
		ref, ok := renumber[st.ext]
		if !ok {
			kept = append(kept, s.ext(*st))
			ref = uint16(len(kept))
			renumber[st.ext] = ref
			index[kept[ref-1]] = ref
		}
		st.ext = ref
	}
	rows := func(rows [][]Cell) {
		for _, row := range rows {
			for i := range row {
				move(&row[i].Style)
			}
		}
	}
	rows(s.pri.rows)
	rows(s.alt.rows)
	rows(s.hist.lines)
	move(&s.style)
	for i := range s.saved {
		move(&s.saved[i].style)
	}
	s.exts, s.extIndex = kept, index
}

func (s *Screen) setStrokeColor(c Color) {
	e := s.ext(s.style)
	e.stroke = c
	s.style.ext = s.internExt(e)
}

// setLink starts a hyperlink at the cursor, or ends one when the target is empty.
func (s *Screen) setLink(target string) {
	e := s.ext(s.style)
	e.link = target
	s.style.ext = s.internExt(e)
}

// resetStyle puts the style back to the default. A link is no part of SGR, so it stays.
func (s *Screen) resetStyle() {
	link := s.ext(s.style).link
	s.style = Style{}
	if link != "" {
		s.setLink(link)
	}
}
