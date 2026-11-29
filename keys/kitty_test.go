package keys

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/wow-look-at-my/tml/input"
)

func TestTheKittyFormSaysWhatTheOldFormCannot(t *testing.T) {
	all := Disambiguate | Events | Alternates | AllKeys | Text
	cases := []struct {
		key   input.Key
		flags int
		want  string
	}{
		{input.ParseKey("a"), Disambiguate, "a"},
		{input.ParseKey("shift+a"), Disambiguate, "A"},
		{input.ParseKey("esc"), Disambiguate, "\x1b[27u"},
		{input.ParseKey("enter"), Disambiguate, "\r"},
		{input.ParseKey("tab"), Disambiguate, "\t"},
		{input.ParseKey("backspace"), Disambiguate, "\x7f"},
		{input.ParseKey("shift+enter"), Disambiguate, "\x1b[13;2u"},
		{input.ParseKey("ctrl+shift+a"), Disambiguate, "\x1b[97;6u"},
		{input.ParseKey("alt+a"), Disambiguate, "\x1b[97;3u"},
		{input.ParseKey("ctrl+i"), Disambiguate, "\x1b[105;5u"},
		{input.ParseKey("meta+t"), Disambiguate, "\x1b[116;9u"},
		{input.ParseKey("up"), Disambiguate, "\x1b[A"},
		{input.ParseKey("ctrl+up"), Disambiguate, "\x1b[1;5A"},
		{input.ParseKey("f1"), Disambiguate, "\x1b[P"},
		{input.ParseKey("f3"), Disambiguate, "\x1b[13~"},
		{input.ParseKey("shift+f3"), Disambiguate, "\x1b[13;2~"},
		{input.ParseKey("delete"), Disambiguate, "\x1b[3~"},
		{input.ParseKey("alt+pgup"), Disambiguate, "\x1b[5;3~"},
		{input.Key{Code: 'a', Text: "a", Action: input.Release}, Disambiguate, ""},
		{input.Key{Code: 57441}, Disambiguate, ""},

		{input.Key{Code: 'a', Text: "a", Action: input.Release}, Disambiguate | Events, ""},
		{input.Key{Code: 'a', Text: "a", Action: input.Repeat}, Disambiguate | Events, "a"},
		{input.Key{Code: 'a', Mod: input.Ctrl, Action: input.Release}, Disambiguate | Events, "\x1b[97;5:3u"},
		{input.Key{Code: 'a', Mod: input.Ctrl, Action: input.Repeat}, Disambiguate | Events, "\x1b[97;5:2u"},
		{input.Key{Code: 'a', Mod: input.Ctrl, Action: input.Repeat}, Disambiguate, "\x1b[97;5u"},
		{input.Key{Code: input.KeyEnter, Action: input.Release}, Disambiguate | Events, ""},
		{input.Key{Code: input.KeyUp, Action: input.Release}, Disambiguate | Events, "\x1b[1;1:3A"},
		{input.Key{Code: input.KeyDelete, Action: input.Release}, Disambiguate | Events, "\x1b[3;1:3~"},
		{input.Key{Code: input.KeyEscape, Action: input.Release}, Disambiguate | Events, "\x1b[27;1:3u"},

		{input.ParseKey("a"), AllKeys, "\x1b[97u"},
		{input.ParseKey("enter"), AllKeys, "\x1b[13u"},
		{input.Key{Code: 57441, Mod: input.Shift}, AllKeys, "\x1b[57441;2u"},
		{input.Key{Code: input.KeyEnter, Action: input.Release}, AllKeys | Events, "\x1b[13;1:3u"},
		{input.ParseKey("a"), AllKeys | Text, "\x1b[97;;97u"},
		{input.ParseKey("shift+a"), AllKeys | Text, "\x1b[97;2;65u"},
		{input.Key{Text: "äb"}, AllKeys | Text, "\x1b[0;;228:98u"},
		{input.Key{Code: 'a', Text: "a", Action: input.Release}, all, "\x1b[97;1:3u"},
		{input.Key{Code: 'a', Mod: input.Shift, Text: "A", Shifted: 'A', Base: 'q'}, all, "\x1b[97:65:113;2;65u"},
		{input.Key{Code: 'ц', Mod: input.Ctrl, Base: 'c'}, all, "\x1b[1094::99;5u"},
		{input.Key{Code: 'a', Text: "a", Shifted: 'A'}, all, "\x1b[97;;97u"},
		{input.Key{Code: 'a', Mod: input.Ctrl, Base: 'c'}, Disambiguate, "\x1b[97;5u"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, string(Encode(c.key, Modes{Keyboard: c.flags, AppCursor: true})), "%+v with flags %d", c.key, c.flags)
	}
}

func TestTheOldFormDropsWhatItCannotSay(t *testing.T) {
	for _, key := range []input.Key{
		{Code: 'a', Text: "a", Action: input.Release},
		{Code: 57441, Mod: input.Shift},
		{Code: 57376},
	} {
		assert.Empty(t, Encode(key, Modes{}), "%+v", key)
	}
	assert.Equal(t, "a", string(Encode(input.Key{Code: 'a', Text: "a", Action: input.Repeat}, Modes{})))
}

func TestTheOuterTerminalIsAskedForWhatThePaneReads(t *testing.T) {
	assert.Equal(t, Disambiguate, Outer(0))
	assert.Equal(t, Disambiguate|Events, Outer(Events))
	assert.Equal(t, Disambiguate|AllKeys|Text, Outer(AllKeys))
}
