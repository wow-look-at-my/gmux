// osc.go holds operating system commands: title, working directory and clipboard.
package vt

import (
	"bytes"
	"encoding/base64"
	"net/url"
	"strconv"
)

// oscByte collects one byte of an OSC payload; BEL ends the string.
func (s *Screen) oscByte(b byte) {
	switch {
	case b == 0x07:
		s.oscBel = true
		s.dispatchOSC()
		s.oscBel = false
		s.state = stGround
	case b < 0x20:
	case len(s.osc) >= maxOSC:
		s.oscBad = true
	default:
		s.osc = append(s.osc, b)
	}
}

// dispatchOSC runs a complete OSC.
func (s *Screen) dispatchOSC() {
	if s.oscBad {
		return
	}
	code, data, _ := bytes.Cut(s.osc, []byte{';'})
	n, err := strconv.Atoi(string(code))
	if err != nil {
		return
	}
	switch n {
	case 0, 2:
		s.setTitle(string(data))
	case 4:
		s.paletteColor(string(data))
	case 7:
		s.setCwd(string(data))
	case 8:
		// The target follows the link's own parameters.
		if _, target, ok := bytes.Cut(data, []byte{';'}); ok {
			s.setLink(string(target))
		}
	case 9:
		s.conemu(string(data))
	case 10, 11, 12:
		s.dynamicColor(n, string(data))
	case 22:
		s.setPointer(string(data))
	case 52:
		s.clipboard(data)
	case 104:
		s.resetPalette(string(data))
	case 110, 111, 112:
		s.setColor(109-n, 0)
	case 133:
		s.shellMark(string(data))
	case 777:
		s.desktopNotify(string(data))
	case statusCode:
		s.programStatus(string(data))
	}
}

// setPointer keeps the shape a program asks the mouse pointer to take over it, by its CSS name. A name that is
// no such word asks for the terminal's own shape.
func (s *Screen) setPointer(shape string) {
	if len(shape) > 32 {
		shape = ""
	}
	for _, r := range shape {
		if r != '-' && (r < 'a' || r > 'z') {
			shape = ""
			break
		}
	}
	s.pointer = shape
	s.dirty = true
}

// Pointer is the shape the program asked the mouse pointer to take, or "" for the terminal's own.
func (s *Screen) Pointer() string { return s.pointer }

func (s *Screen) setTitle(t string) {
	s.title = t
	s.dirty = true
	if s.onTitle != nil {
		s.onTitle(t)
	}
}

// setCwd reads a file URL, or a bare path, and keeps the decoded path.
func (s *Screen) setCwd(v string) {
	u, err := url.Parse(v)
	if err != nil {
		return
	}
	if u.Scheme != "" && u.Scheme != "file" {
		return
	}
	s.cwd = u.Path
}

// clipboard decodes a request of the form selection;base64 that sets the clipboard, and hands on a question
// about what it holds.
func (s *Screen) clipboard(data []byte) {
	selection, payload, ok := bytes.Cut(data, []byte{';'})
	if !ok {
		return
	}
	if string(payload) == "?" {
		// The answer names the selection, so only the letters of one go back to the program.
		named := len(bytes.Trim(selection, "cpqs01234567")) == 0 && len(selection) <= 8
		if s.onClipAsk != nil && named {
			s.onClipAsk(string(selection), s.terminator())
		}
		return
	}
	if s.onClip == nil {
		return
	}
	dec, err := base64.StdEncoding.DecodeString(string(payload))
	if err != nil {
		dec, err = base64.RawStdEncoding.DecodeString(string(payload))
		if err != nil {
			return
		}
	}
	s.onClip(dec)
}
