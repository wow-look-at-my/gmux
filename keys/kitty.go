// kitty.go holds the key encoding of the kitty keyboard protocol.

package keys

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/tml/input"
)

// The numbers the protocol gives what a key did.
const (
	pressed  = 1
	repeated = 2
	released = 3
)

// f3 is the number of the function key the protocol moved, away from the final byte of a cursor report.
const f3 = 13

// kitty is the bytes a key event sends to a program that asked for the given flags.
func kitty(key input.Key, flags int) []byte {
	all, events := flags&AllKeys != 0, flags&Events != 0
	action := pressed
	switch {
	case key.Action == input.Release && !events, key.Modifier() && !all:
		return nil
	case key.Action == input.Release:
		action = released
	case key.Action == input.Repeat && events:
		action = repeated
	}
	mods := modifier(key.Mod)
	switch final, named := finals[key.Code]; {
	case key.Code == input.KeyF3:
		return function(f3, mods, action, '~')
	case named:
		return function(1, mods, action, final)
	}
	if number, ok := tildes[key.Code]; ok {
		return function(number, mods, action, '~')
	}
	if !all {
		switch {
		case key.Code == input.KeyEnter || key.Code == input.KeyTab || key.Code == input.KeyBackspace:
			// These keep their old bytes while nothing is held with them, and then have no release.
			if key.Mod == 0 {
				return when(action != released, plain(key))
			}
		case key.Code != input.KeyEscape && key.Mod&^input.Shift == 0 && key.Text != "":
			return when(action != released, key.Text)
		}
	}
	seq := csi + unicode(key, flags, action != released)
	typed := text(key, flags, action)
	switch {
	case typed != "" && mods == 1 && action == pressed:
		seq += ";;" + typed
	case typed != "":
		seq += ";" + field(mods, action) + ";" + typed
	case mods != 1 || action != pressed:
		seq += ";" + field(mods, action)
	}
	return []byte(seq + "u")
}

// when is the bytes of s when on is set, and nothing otherwise.
func when(on bool, s string) []byte {
	if !on {
		return nil
	}
	return []byte(s)
}

// function encodes a key the protocol names by a number and a final byte. A key with nothing to say about its
// modifiers leaves them out, and the number one with them.
func function(number, mods, action int, final byte) []byte {
	switch {
	case mods != 1 || action != pressed:
		return []byte(csi + strconv.Itoa(number) + ";" + field(mods, action) + string(final))
	case number == 1:
		return []byte(csi + string(final))
	}
	return []byte(csi + strconv.Itoa(number) + string(final))
}

// field is the modifiers, and what the key did when that is not a press.
func field(mods, action int) string {
	if action == pressed {
		return strconv.Itoa(mods)
	}
	return strconv.Itoa(mods) + ":" + strconv.Itoa(action)
}

// unicode is the key's code, and the codes of the same key shifted and on a US layout for a program that asked.
func unicode(key input.Key, flags int, down bool) string {
	code := strconv.Itoa(int(key.Code))
	if flags&Alternates == 0 || !down {
		return code
	}
	shifted, base := "", ""
	if key.Shifted != 0 && key.Mod&input.Shift != 0 {
		shifted = strconv.Itoa(int(key.Shifted))
	}
	if key.Base != 0 {
		base = ":" + strconv.Itoa(int(key.Base))
	}
	if shifted == "" && base == "" {
		return code
	}
	return code + ":" + shifted + base
}

// text is the field for what the key types, for a program that asked for every key as a sequence with its text.
func text(key input.Key, flags, action int) string {
	if flags&AllKeys == 0 || flags&Text == 0 || key.Text == "" || action == released {
		return ""
	}
	points := make([]string, 0, len(key.Text))
	for _, r := range key.Text {
		points = append(points, strconv.Itoa(int(r)))
	}
	return strings.Join(points, ":")
}
