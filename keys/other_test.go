package keys

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/wow-look-at-my/tml/input"
)

func TestKeysHeldWithAModifierInXtermsForm(t *testing.T) {
	ctrlC := input.Key{Code: 'c', Mod: input.Ctrl}
	ctrlShiftA := input.Key{Code: 'a', Mod: input.Ctrl | input.Shift, Shifted: 'A'}
	ctrlEnter := input.Key{Code: input.KeyEnter, Mod: input.Ctrl}
	ctrlComma := input.Key{Code: ',', Mod: input.Ctrl}
	altX := input.Key{Code: 'x', Mod: input.Alt}
	shiftTab := input.Key{Code: input.KeyTab, Mod: input.Shift}
	shiftEnter := input.Key{Code: input.KeyEnter, Mod: input.Shift}
	plain := input.Key{Code: 'A', Mod: input.Shift, Text: "A"}

	for _, c := range []struct {
		name            string
		key             input.Key
		off, some, each string
	}{
		{"ctrl and a letter", ctrlC, "\x03", "\x03", "\x1b[27;5;99~"},
		{"ctrl, shift and a letter", ctrlShiftA, "\x01", "\x1b[27;6;65~", "\x1b[27;6;65~"},
		{"ctrl and enter", ctrlEnter, "\r", "\x1b[27;5;13~", "\x1b[27;5;13~"},
		{"ctrl and a key with no control character", ctrlComma, "", "\x1b[27;5;44~", "\x1b[27;5;44~"},
		{"alt and a letter", altX, "\x1bx", "\x1bx", "\x1b[27;3;120~"},
		{"the shifted tab", shiftTab, "\x1b[Z", "\x1b[Z", "\x1b[27;2;9~"},
		{"shift and enter", shiftEnter, "\r", "\x1b[27;2;13~", "\x1b[27;2;13~"},
		{"a capital letter", plain, "A", "A", "A"},
		{"an arrow", input.Key{Code: input.KeyUp, Mod: input.Ctrl}, "\x1b[1;5A", "\x1b[1;5A", "\x1b[1;5A"},
	} {
		assert.Equal(t, c.off, string(Encode(c.key, Modes{})), "%s, with the form off", c.name)
		assert.Equal(t, c.some, string(Encode(c.key, Modes{OtherKeys: 1})), "%s, where the plain form has no word", c.name)
		assert.Equal(t, c.each, string(Encode(c.key, Modes{OtherKeys: 2})), "%s, for every key", c.name)
	}
	// A program that asked for the kitty reports gets those.
	assert.Equal(t, string(Encode(ctrlEnter, Modes{Keyboard: Disambiguate})),
		string(Encode(ctrlEnter, Modes{Keyboard: Disambiguate, OtherKeys: 2})))
}

func TestMouseInPixels(t *testing.T) {
	pixels := Modes{MousePixels: true, CellWidth: 10, CellHeight: 20}
	press := input.Mouse{Button: input.ButtonLeft, Action: input.Press}
	assert.Equal(t, "\x1b[<0;36;111M", string(Mouse(press, 3, 5, pixels)), "the middle of the cell under the pointer")
	release := input.Mouse{Button: input.ButtonLeft, Action: input.Release}
	assert.Equal(t, "\x1b[<0;6;11m", string(Mouse(release, 0, 0, pixels)))

	// A terminal that never said how large a cell is reports the cell.
	assert.Equal(t, "\x1b[<0;4;6M", string(Mouse(press, 3, 5, Modes{MousePixels: true})))
}
