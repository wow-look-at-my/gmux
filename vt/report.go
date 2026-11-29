// report.go holds what a program asks the terminal about itself: its key reports, its colours and its capabilities.
package vt

import (
	"encoding/hex"
	"strconv"
	"strings"
)

// The flags of the kitty keyboard protocol.
const (
	KeysDisambiguate = 1 << iota
	KeysEvents
	KeysAlternates
	KeysAll
	KeysText
	keysMask = 1<<iota - 1
)

// keyStack is the key report flags of one screen, and the flags a program pushed under them.
type keyStack struct {
	saved [8]uint8
	n     int
	flags uint8
}

func (k *keyStack) push(flags int) {
	if k.n == len(k.saved) {
		// The oldest entry leaves a full stack.
		copy(k.saved[:], k.saved[1:])
		k.n--
	}
	k.saved[k.n] = k.flags
	k.n++
	k.flags = uint8(flags & keysMask)
}

func (k *keyStack) pop(count int) {
	for ; count > 0; count-- {
		if k.n == 0 {
			k.flags = 0
			return
		}
		k.n--
		k.flags = k.saved[k.n]
	}
}

// set changes the flags the way mode says: replace them, add to them, or take from them.
func (k *keyStack) set(flags, mode int) {
	f := uint8(flags & keysMask)
	switch mode {
	case 1:
		k.flags = f
	case 2:
		k.flags |= f
	case 3:
		k.flags &^= f
	}
}

// keyboard runs a key report sequence: the private marker says which.
func (s *Screen) keyboard() {
	k := &s.keys[s.screenIndex()]
	switch s.priv {
	case '>':
		k.push(s.param(0, 0))
	case '<':
		k.pop(s.count(0))
	case '=':
		k.set(s.param(0, 0), s.param(1, 1))
	case '?':
		s.answer("\x1b[?" + strconv.Itoa(int(k.flags)) + "u")
	}
	s.modes.Keyboard = int(k.flags)
}

// The colours of the terminal that are not in its palette. A slot from zero up is a palette index.
const (
	SlotForeground = -1
	SlotBackground = -2
	SlotCursor     = -3
)

// OnColor sets the function that says what a colour of the terminal is.
func (s *Screen) OnColor(fn func(slot int) (r, g, b uint8, ok bool)) { s.onColor = fn }

// terminator is what ends an answer, which is what ended the question.
func (s *Screen) terminator() string {
	if s.oscBel {
		return "\x07"
	}
	return "\x1b\\"
}

// colorAnswer answers a query for one colour under the given OSC prefix.
func (s *Screen) colorAnswer(prefix string, slot int) {
	if s.onColor == nil {
		return
	}
	r, g, b, ok := s.onColor(slot)
	if !ok {
		return
	}
	wide := func(v uint8) string {
		text := strconv.FormatUint(uint64(v)*0x101, 16)
		return strings.Repeat("0", 4-len(text)) + text
	}
	s.answer("\x1b]" + prefix + ";rgb:" + wide(r) + "/" + wide(g) + "/" + wide(b) + s.terminator())
}

// dynamicColor answers a query for the text, background or cursor colour. A request to set one is not carried out.
func (s *Screen) dynamicColor(code int, data string) {
	if data == "?" {
		s.colorAnswer(strconv.Itoa(code), 9-code)
	}
}

// paletteColor answers each query in a list of index and colour pairs.
func (s *Screen) paletteColor(data string) {
	fields := strings.Split(data, ";")
	for i := 0; i+1 < len(fields); i += 2 {
		index, err := strconv.Atoi(fields[i])
		if err != nil || index < 0 || index > 255 || fields[i+1] != "?" {
			continue
		}
		s.colorAnswer("4;"+fields[i], index)
	}
}

// The colour schemes a terminal reports.
const (
	schemeUnknown = iota
	schemeDark
	schemeLight
)

// SetScheme tells the screen which colour scheme the terminal shows. A program that asked to hear of a change
// is told.
func (s *Screen) SetScheme(dark bool) {
	scheme := uint8(schemeLight)
	if dark {
		scheme = schemeDark
	}
	if scheme == s.scheme {
		return
	}
	s.scheme = scheme
	if s.modes.SchemeEvents {
		s.reportScheme()
	}
}

func (s *Screen) reportScheme() {
	if s.scheme != schemeUnknown {
		s.answer("\x1b[?997;" + strconv.Itoa(int(s.scheme)) + "n")
	}
}

// Name is the terminal type the emulator answers to. Every host has its entry.
const Name = "xterm-256color"

// DefaultIdentity is the name and version of the terminal that a screen gives when nobody set another.
const DefaultIdentity = "gmux"

// SetIdentity sets the name and version the screen gives a program that asks which terminal it runs on.
func (s *Screen) SetIdentity(name string) { s.identity = name }

// Identity is the name and version the screen gives.
func (s *Screen) Identity() string {
	if s.identity == "" {
		return DefaultIdentity
	}
	return s.identity
}

// capabilities are the terminfo entries a program can ask for by name. An empty value is a flag.
var capabilities = map[string]string{
	"TN": Name, "name": Name, "Co": "256", "colors": "256", "RGB": "8/8/8", "Tc": "", "Su": "",
	"Smulx":  "\x1b[4:%p1%dm",
	"Setulc": "\x1b[58:2::%p1%{65536}%/%d:%p1%{256}%/%{255}%&%d:%p1%{255}%&%dm",
	"Ms":     "\x1b]52;%p1%s;%p2%s\x07",
	"Ss":     "\x1b[%p1%d q",
	"Se":     "\x1b[2 q",
	"Sync":   "\x1b[?2026%?%p1%{1}%-%tl%eh%;",
	"XT":     "", "AX": "", "hs": "",
	"setrgbf": "\x1b[38:2:%p1%d:%p2%d:%p3%dm",
	"setrgbb": "\x1b[48:2:%p1%d:%p2%d:%p3%dm",
	"Smol":    "\x1b[53m",
	"Rmol":    "\x1b[55m",
	"Cs":      "\x1b]12;%p1%s\x07",
	"Cr":      "\x1b]112\x07",
	"BE":      "\x1b[?2004h",
	"BD":      "\x1b[?2004l",
	"PS":      "\x1b[200~",
	"PE":      "\x1b[201~",
	"fe":      "\x1b[?1004h",
	"fd":      "\x1b[?1004l",
	"kxIN":    "\x1b[I",
	"kxOUT":   "\x1b[O",
	"E3":      "\x1b[3J",
	"tsl":     "\x1b]2;",
	"fsl":     "\x07",
	"smxx":    "\x1b[9m",
	"rmxx":    "\x1b[29m",
}

// reportSetting answers a request for a setting: the text attributes, the cursor's shape, or the scroll region.
func (s *Screen) reportSetting(setting string) {
	var value string
	switch setting {
	case "m":
		value = s.styleParams(s.style) + "m"
	case " q":
		shape := 2*int(s.shape) + 2
		if s.blink {
			shape--
		}
		value = strconv.Itoa(shape) + " q"
	case "r":
		value = strconv.Itoa(s.top+1) + ";" + strconv.Itoa(s.bottom+1) + "r"
	default:
		s.answer("\x1bP0$r\x1b\\")
		return
	}
	s.answer("\x1bP1$r" + value + "\x1b\\")
}

// styleParams spells a style as the parameters that set it. A style that states nothing is a reset.
func (s *Screen) styleParams(st Style) string {
	var params []string
	for _, attr := range []struct {
		bit  Attr
		code string
	}{
		{Bold, "1"}, {Faint, "2"}, {Italic, "3"}, {Underline, "4"}, {Blink, "5"}, {Reverse, "7"}, {Invisible, "8"},
		{Strikethrough, "9"}, {Overline, "53"},
	} {
		switch {
		case st.Attrs&attr.bit == 0:
		case attr.bit == Underline && st.Attrs.Stroke() > StrokeSingle:
			params = append(params, "4:"+strconv.Itoa(int(st.Attrs.Stroke())))
		default:
			params = append(params, attr.code)
		}
	}
	colour := func(c Color, code string) {
		if index, ok := c.Index(); ok {
			params = append(params, code+":5:"+strconv.Itoa(int(index)))
		} else if r, g, b, ok := c.RGB(); ok {
			params = append(params, code+":2::"+strconv.Itoa(int(r))+":"+strconv.Itoa(int(g))+":"+strconv.Itoa(int(b)))
		}
	}
	colour(st.Fg, "38")
	colour(st.Bg, "48")
	colour(s.StrokeColor(st), "58")
	if len(params) == 0 {
		return "0"
	}
	return strings.Join(params, ";")
}

// dispatchDCS runs a complete device control string. A request for terminfo entries, a request for a setting,
// or what a multiplexer in the pane hands on unread.
func (s *Screen) dispatchDCS() {
	if s.passesThrough() {
		if s.nested < 2 {
			// The string is run as output of its own. The copy leaves the parser's buffer free for it.
			inner := append([]byte(nil), s.osc[len(passthrough):]...)
			s.nested++
			_, _ = s.Write(inner)
			s.nested--
			s.state = stGround
		}
		return
	}
	if setting, ok := strings.CutPrefix(string(s.osc), "$q"); ok {
		s.reportSetting(setting)
		return
	}
	names, ok := strings.CutPrefix(string(s.osc), "+q")
	if !ok {
		return
	}
	for _, encoded := range strings.Split(names, ";") {
		name, err := hex.DecodeString(encoded)
		value, known := capabilities[string(name)]
		switch {
		case err != nil || !known:
			s.answer("\x1bP0+r" + encoded + "\x1b\\")
		case value == "":
			s.answer("\x1bP1+r" + encoded + "\x1b\\")
		default:
			s.answer("\x1bP1+r" + encoded + "=" + hex.EncodeToString([]byte(value)) + "\x1b\\")
		}
	}
}
