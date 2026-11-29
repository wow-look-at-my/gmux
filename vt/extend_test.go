package vt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// replies collects what the screen answers.
func replies(s *Screen) *[]string {
	var out []string
	s.OnReply(func(b []byte) { out = append(out, string(b)) })
	return &out
}

func TestUnderlinesKeepTheirShapeAndColour(t *testing.T) {
	s := feed(20, 1, "\x1b[4:3;58:2::255:0:0ma\x1b[59mb\x1b[4:0mc\x1b[21md\x1b[24;4me\x1b[4:9;58;5;4mf\x1b[mg")
	row := s.Row(0)
	assert.Equal(t, StrokeCurly, row[0].Style.Attrs.Stroke())
	assert.Equal(t, RGB(255, 0, 0), s.StrokeColor(row[0].Style))
	assert.True(t, row[0].Style.Extended())

	assert.Equal(t, StrokeCurly, row[1].Style.Attrs.Stroke(), "the colour goes and the shape stays")
	assert.True(t, s.StrokeColor(row[1].Style).IsDefault())
	assert.False(t, row[1].Style.Extended())

	assert.Zero(t, row[2].Style.Attrs&Underline)
	assert.Equal(t, StrokeDouble, row[3].Style.Attrs.Stroke())
	assert.Equal(t, StrokeDefault, row[4].Style.Attrs.Stroke(), "a plain underline names no shape")
	assert.NotZero(t, row[4].Style.Attrs&Underline)
	assert.Equal(t, StrokeDashed, row[5].Style.Attrs.Stroke(), "a shape past the last is the last")
	assert.Equal(t, Indexed(4), s.StrokeColor(row[5].Style))
	assert.Equal(t, Style{}, row[6].Style)
}

func TestALinkOutlivesAStyleReset(t *testing.T) {
	s := feed(20, 1, "\x1b]8;id=1;http://a.example\x07a\x1b[1mb\x1b[0mc\x1b]8;;\x1b\\d\x1b]8;x\x07e")
	row := s.Row(0)
	for x := range 3 {
		assert.Equal(t, "http://a.example", s.Link(row[x].Style), "cell %d", x)
	}
	assert.NotZero(t, row[1].Style.Attrs&Bold)
	assert.Zero(t, row[2].Style.Attrs&Bold)
	assert.Empty(t, s.Link(row[3].Style))
	assert.Empty(t, s.Link(row[4].Style), "a link with no parameter field is no link")
	assert.Empty(t, s.Link(Style{ext: 999}), "a reference past the table names nothing")
}

func TestTheTableOfExtrasDropsWhatNoCellUses(t *testing.T) {
	s := New(4, 2, Options{Scrollback: 4})
	s.Write([]byte("\x1b]8;;keep\x07k\x1b]8;;\x07\x1b7"))
	s.exts = append(s.exts, make([]styleExt, maxExts-len(s.exts))...)
	s.Write([]byte("\x1b]8;;new\x07n"))
	row := s.Row(0)
	assert.Equal(t, "keep", s.Link(row[0].Style))
	assert.Equal(t, "new", s.Link(row[1].Style))
	assert.Len(t, s.exts, 2, "the unused entries are gone")

	// A table whose every entry is in use takes no more.
	full := New(1, 1, Options{})
	full.exts = make([]styleExt, maxExts)
	full.compactExts()
	assert.Empty(t, full.exts)
	full.style.ext = 0
	for i := range maxExts {
		full.exts = append(full.exts, styleExt{stroke: Color(i + 1)})
	}
	full.hist.lines = [][]Cell{make([]Cell, maxExts)}
	for i := range full.hist.lines[0] {
		full.hist.lines[0][i].Style.ext = uint16(i + 1)
	}
	assert.Zero(t, full.internExt(styleExt{link: "one too many"}))
}

func TestTheKeyboardFlagsAreAStackPerScreen(t *testing.T) {
	s := New(10, 2, Options{})
	got := replies(s)
	s.Write([]byte("\x1b[?u\x1b[>1u\x1b[?u\x1b[>5u\x1b[=8;2u\x1b[?u\x1b[=4;3u\x1b[?u\x1b[=31u\x1b[?u\x1b[=99;9u"))
	assert.Equal(t, []string{"\x1b[?0u", "\x1b[?1u", "\x1b[?13u", "\x1b[?9u", "\x1b[?31u"}, *got)
	assert.Equal(t, 31, s.Modes().Keyboard)

	s.Write([]byte("\x1b[?1049h"))
	assert.Zero(t, s.Modes().Keyboard, "the alternate screen has flags of its own")
	s.Write([]byte("\x1b[>2u\x1b[?1049l"))
	assert.Equal(t, 31, s.Modes().Keyboard)

	s.Write([]byte("\x1b[<u"))
	assert.Equal(t, 1, s.Modes().Keyboard)
	s.Write([]byte("\x1b[<9u"))
	assert.Zero(t, s.Modes().Keyboard, "a pop past the bottom leaves no flag")

	for range 12 {
		s.Write([]byte("\x1b[>3u"))
	}
	s.Write([]byte("\x1b[<8u"))
	assert.Equal(t, 3, s.Modes().Keyboard, "a full stack loses its oldest entry, not its newest")
	s.Write([]byte("\x1bc"))
	assert.Zero(t, s.Modes().Keyboard)
}

func TestAProgramLearnsTheTerminalsColours(t *testing.T) {
	s := New(10, 1, Options{})
	got := replies(s)
	s.Write([]byte("\x1b]11;?\x07"))
	assert.Empty(t, *got, "a screen that was told no colour answers nothing")

	s.OnColor(func(slot int) (r, g, b uint8, ok bool) {
		switch slot {
		case SlotForeground:
			return 0xff, 0xff, 0xff, true
		case SlotBackground:
			return 0x1e, 0x00, 0x2e, true
		case 9:
			return 0xff, 0x01, 0x02, true
		}
		return 0, 0, 0, false
	})
	s.Write([]byte("\x1b]10;?\x07\x1b]11;?\x1b\\\x1b]12;?\x07\x1b]4;9;?;300;?;8;?;9;red\x07\x1b]11;#000\x07"))
	assert.Equal(t, []string{
		"\x1b]10;rgb:ffff/ffff/ffff\x07",
		"\x1b]11;rgb:1e1e/0000/2e2e\x1b\\",
		"\x1b]4;9;rgb:ffff/0101/0202\x07",
	}, *got, "an answer ends the way its question did")
}

func TestAProgramLearnsTheColourScheme(t *testing.T) {
	s := New(10, 1, Options{})
	got := replies(s)
	s.Write([]byte("\x1b[?996n"))
	assert.Empty(t, *got, "nobody said which scheme it is")
	s.SetScheme(true)
	assert.Empty(t, *got, "the program did not ask to hear")
	s.Write([]byte("\x1b[?996n\x1b[?2031h\x1b[?2031$p\x1b[996n"))
	s.SetScheme(true)
	s.SetScheme(false)
	s.Write([]byte("\x1b[?2031l"))
	s.SetScheme(true)
	assert.Equal(t, []string{"\x1b[?997;1n", "\x1b[?2031;1$y", "\x1b[?997;2n"}, *got)
}

func TestAProgramAsksWhatTheTerminalCanDo(t *testing.T) {
	s := New(10, 1, Options{})
	got := replies(s)
	// The names are Smulx, Tc and one no terminal has, in hex.
	s.Write([]byte("\x1bP+q536d756c78;5463;6e6f7065;zz\x1b\\\x1bP$qm\x1b\\\x1b_ignored\x1b\\\x1b[>q\x1b[>1q"))
	assert.Equal(t, []string{
		"\x1bP1+r536d756c78=1b5b343a2570312564" + "6d\x1b\\",
		"\x1bP1+r5463\x1b\\",
		"\x1bP0+r6e6f7065\x1b\\",
		"\x1bP0+rzz\x1b\\",
		"\x1bP1$r0m\x1b\\",
		"\x1bP>|gmux\x1b\\",
	}, *got)
	s.SetIdentity("ghostty 1.2.3")
	*got = nil
	s.Write([]byte("\x1b[>q"))
	assert.Equal(t, []string{"\x1bP>|ghostty 1.2.3\x1b\\"}, *got, "a program picks what it can do by the terminal's name")
	s.Write([]byte("\x1bP+q" + strings.Repeat("00", maxControl) + "\x1b\\ok"))
	assert.Equal(t, "ok", s.String(), "a string past the limit is cut, and the text after it prints")
}

func TestAShellMarksItsPromptsAndReportsHowACommandEnded(t *testing.T) {
	s := New(10, 4, Options{})
	_, ok := s.Exit()
	assert.False(t, ok)
	s.Write([]byte("\x1b]133;A\x07$ \x1b]133;B\x07ls\r\n\x1b]133;C\x07out\r\n\x1b]133;D;2\x07\x1b]133;A;k=v\x07$ "))
	assert.Equal(t, MarkPrompt, s.Row(0)[0].Mark())
	assert.Zero(t, s.Row(0)[1].Mark())
	assert.Equal(t, MarkOutput, s.Row(1)[0].Mark())
	assert.Equal(t, MarkEnd|MarkPrompt, s.Row(2)[0].Mark())
	code, ok := s.Exit()
	assert.True(t, ok)
	assert.Equal(t, 2, code)

	s.Write([]byte("\x1b]133;C\x07"))
	_, ok = s.Exit()
	assert.False(t, ok, "a command runs")
	s.Write([]byte("世\x1b]133;D\x07"))
	assert.Equal(t, MarkOutput, s.Row(2)[2].Mark(), "a wide glyph takes a mark as any other does")
	_, ok = s.Exit()
	assert.False(t, ok, "a shell that gives no status reports none")
	s.Write([]byte("\x1bc"))
	assert.Zero(t, s.mark)
}

func TestNotificationsAndProgress(t *testing.T) {
	s := New(10, 1, Options{})
	s.Write([]byte("\x1b]9;nobody listens\x07\x1b]9;4;1;50\x07"))
	assert.Equal(t, Progress{State: ProgressRunning, Percent: 50}, s.Progress())

	var notes [][2]string
	var steps []Progress
	s.OnNotify(func(title, body string) { notes = append(notes, [2]string{title, body}) })
	s.OnProgress(func(p Progress) { steps = append(steps, p) })
	s.Write([]byte("\x1b]9;build done\x07\x1b]9;42\x07\x1b]777;notify;make;all; done\x1b\\\x1b]777;notify;only\x07" +
		"\x1b]777;other;x\x07\x1b]777;notify\x07\x1b]9;\x07\x1b]9;1;2\x07\x1b]9;" + strings.Repeat("é", maxNote) + "\x07"))
	require.Len(t, notes, 5)
	assert.Equal(t, [2]string{"", "build done"}, notes[0])
	assert.Equal(t, [2]string{"", "42"}, notes[1], "a number alone is a message")
	assert.Equal(t, [2]string{"make", "all; done"}, notes[2])
	assert.Equal(t, [2]string{"only", ""}, notes[3])
	assert.Equal(t, strings.Repeat("é", maxNote/2), notes[4][1], "a long message is cut at a whole character")

	s.Write([]byte("\x1b]9;4;1;50\x07\x1b]9;4;1;150\x07\x1b]9;4;3\x07\x1b]9;4;2;\x07\x1b]9;4;9;1\x07\x1b]9;4;0;77\x07"))
	assert.Equal(t, []Progress{
		{State: ProgressRunning, Percent: 100},
		{State: ProgressUnknown, Percent: 100},
		{State: ProgressError, Percent: 100},
		{},
	}, steps, "a report that changes nothing is not passed on, and a state nobody knows is dropped")
}

func TestTextIsMeasuredTheWayTheTerminalMeasuresIt(t *testing.T) {
	family := "\U0001F468‍\U0001F469‍\U0001F467"
	heart := "❤️"
	flag := "\U0001F1FA\U0001F1F8"

	clustered := feed(20, 1, family+"a"+heart+"b"+flag+"c\x1b[?2027$p")
	assert.Equal(t, family, clustered.Text(clustered.Row(0)[0]))
	assert.Equal(t, "a", clustered.Text(clustered.Row(0)[2]), "a joined family is one glyph of two cells")
	assert.Equal(t, uint8(2), clustered.Row(0)[3].Width, "a variation selector makes the symbol before it wide")
	assert.Equal(t, "b", clustered.Text(clustered.Row(0)[5]))
	assert.Equal(t, flag, clustered.Text(clustered.Row(0)[6]))
	assert.Equal(t, "c", clustered.Text(clustered.Row(0)[8]))

	alone := New(20, 1, Options{Codepoints: true})
	got := replies(alone)
	alone.Write([]byte(family + "a" + heart + "b\x1b[?2027$p"))
	assert.Equal(t, "a", alone.Text(alone.Row(0)[6]), "each of the three takes its own two cells")
	assert.Equal(t, uint8(1), alone.Row(0)[7].Width)
	assert.Equal(t, "b", alone.Text(alone.Row(0)[8]))
	assert.Equal(t, []string{"\x1b[?2027;2$y"}, *got)

	alone.Write([]byte("\x1b[2J\x1b[H\x1b[?2027h" + heart + "x"))
	assert.Equal(t, "x", alone.Text(alone.Row(0)[2]), "a program can ask for the measure by cluster")
	alone.SetClusters(false)
	assert.False(t, alone.Modes().Clusters)
	alone.Write([]byte("\x1bc"))
	assert.False(t, alone.Modes().Clusters, "a reset goes back to what the terminal does")

	edge := feed(2, 2, "a"+heart)
	assert.Equal(t, uint8(1), edge.Row(0)[1].Width, "a glyph at the edge has no second cell to take")
	full := feed(3, 1, "a"+heart)
	assert.Equal(t, uint8(2), full.Row(0)[1].Width)
	assert.Equal(t, 2, full.Cursor().X, "the cursor waits at the edge to wrap")
}
