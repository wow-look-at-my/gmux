package ui

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/cell"
	"github.com/wow-look-at-my/tml/input"
)

// written is what a program wrote to its terminal, read while the program still writes.
type written struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *written) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *written) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// live is a client whose program runs: the test is the terminal, which types into one end and reads the other.
type live struct {
	t       *testing.T
	mux     *mux.Mux
	session *mux.Session
	client  *Client
	typed   *io.PipeWriter
	out     *written
	dir     string
}

func newLive(t *testing.T, fixed bool) *live {
	t.Helper()
	l := &live{t: t, out: &written{}, dir: t.TempDir()}
	l.mux = mux.New(mux.Config{Shell: "/bin/sh", Scrollback: 500})
	t.Cleanup(l.mux.Close)
	var err error
	l.session, err = l.mux.NewSession(mux.SessionOptions{
		Name: "main", Env: append(os.Environ(), "PS1=$ ", "ENV="), Spawn: mux.Spawn{Dir: l.dir},
	})
	require.NoError(t, err)
	l.client, err = New(Options{Mux: l.mux, Session: l.session, ID: 1, FixedTheme: fixed})
	require.NoError(t, err)

	reader, writer := io.Pipe()
	l.typed = writer
	opts := ProgramOptions()
	opts.Input, opts.Output, opts.Width, opts.Height = reader, l.out, 80, 12
	// The output is no terminal, and the colours are what a test of the theme reads.
	opts.Env = func(name string) string {
		return map[string]string{"CLICOLOR_FORCE": "1", "COLORTERM": "truecolor"}[name]
	}
	program, err := tml.NewProgram(l.client.View(), l.client, opts)
	require.NoError(t, err)
	stop := l.client.Start(program)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = program.Run()
	}()
	t.Cleanup(func() {
		stop()
		program.Quit()
		_ = writer.Close()
		<-done
	})
	return l
}

// wrote waits until the program has written a sequence to its terminal.
func (l *live) wrote(want, why string) {
	l.t.Helper()
	require.Eventually(l.t, func() bool { return strings.Contains(l.out.String(), want) },
		wait, 5*time.Millisecond, "%s: %q is not in %q", why, want, l.out.String())
}

func (l *live) types(seq string) {
	l.t.Helper()
	_, err := l.typed.Write([]byte(seq))
	require.NoError(l.t, err)
}

// run has the pane's shell run a line.
func (l *live) run(line string) { l.mux.ActivePane(l.session).Input([]byte(line + "\n")) }

func (l *live) shows(text string) {
	l.t.Helper()
	require.Eventually(l.t, func() bool { return strings.Contains(l.mux.ActivePane(l.session).Capture(), text) },
		wait, 5*time.Millisecond, "the pane never showed %q: %q", text, l.mux.ActivePane(l.session).Capture())
}

func TestTheTerminalHearsOfThePaneInFocus(t *testing.T) {
	l := newLive(t, false)
	l.wrote("\x1b[>1u\x1b[?u\x1b[?2027$p\x1b[?996n\x1b[c", "the program opens the conversation")
	l.wrote("\x1b]10;?\x1b\\\x1b]11;?\x1b\\\x1b]12;?\x1b\\\x1b]4;0;?\x1b\\", "it asks for the colours a pane can ask for")
	l.wrote("\x1b]4;255;?\x1b\\\x1b[c", "the whole palette")
	l.wrote("\x1b[22;0t\x1b]2;sh — main\x07", "the window is named after the pane and the session, and its old name saved")
	l.wrote("\x1b]7;file://"+host+l.dir+"\x1b\\", "the terminal learns the pane's directory")

	l.run(`printf '\033]2;editing\007'`)
	l.wrote("\x1b]2;editing — main\x07", "a title the program set comes first")
	l.run(`printf '\033]9;4;1;25\007'`)
	l.wrote("\x1b]9;4;1;25\x1b\\", "the pane's progress shows on the terminal")
	l.run(`printf '\033]9;4;0\007'`)
	l.wrote("\x1b]9;4;0;0\x1b\\", "and goes when the pane clears it")
	l.run(`printf '\033]9;done\007'`)
	l.wrote("\x1b]777;notify;main: sh;done\x1b\\", "a notification with no title is named after where it came from")
	l.run(`printf '\033]777;notify;make;built\007'`)
	l.wrote("\x1b]777;notify;make;built\x1b\\", "a title the program gave stays")

	before := strings.Count(l.out.String(), "\x07")
	l.run(`printf '\007'`)
	require.Eventually(t, func() bool { return strings.Count(l.out.String(), "\x07") > before },
		wait, 5*time.Millisecond, "the bell of a pane rings the terminal")

	l.run(`printf '\033[>11u'`)
	l.wrote("\x1b[=27;1u", "the terminal is asked for the key reports the program reads, and for the text of each key")
	l.run(`printf '\033[<u'`)
	l.wrote("\x1b[=1;1u", "and for the plain ones again when the program is done")
}

func TestThePaneHearsOfTheTerminalsFocus(t *testing.T) {
	l := newLive(t, false)
	// The terminal is raw, so the program reads each byte as it comes.
	l.run(`printf '\033[?1004h'; stty raw -echo; echo reader-is-"up"; cat -v`)
	l.shows("reader-is-up")
	l.types("\x1b[O")
	l.shows("^[[O")
	l.types("\x1b[I")
	l.shows("^[[O^[[I")

	// The focus follows the pane that has it.
	first := l.mux.ActivePane(l.session)
	t.Logf("before the split: %q", first.Capture())
	require.NoError(t, l.mux.Split(l.session, 0, mux.Spawn{}))
	require.Eventually(t, func() bool { return strings.Contains(first.Capture(), "^[[O^[[I^[[O") },
		wait, 5*time.Millisecond, "the pane that lost the focus hears of it: %q", first.Capture())
	l.mux.StepPane(l.session, 1)
	l.shows("^[[O^[[I^[[O^[[I")
}

func TestTheBarsFollowTheTerminalsColourScheme(t *testing.T) {
	const light, dark = "48;2;230;233;239", "48;2;31;35;53"
	l := newLive(t, false)
	l.wrote(dark, "the bars start dark")
	assert.NotContains(t, l.out.String(), light)
	l.types("\x1b]11;rgb:ffff/ffff/ffff\x07\x1b]4;1;rgb:ff/00/00\x07\x1b[?2027;0$y\x1b[?62c")
	l.wrote(light, "a light background brings the light bars")
	require.Eventually(t, func() bool { return !l.mux.ActivePane(l.session).Modes().Clusters },
		wait, 5*time.Millisecond, "a terminal that measures by code point makes every pane do the same")

	// A program in a pane now gets the terminal's own answers.
	l.run(`stty raw -echo; printf '\033[?2031h\033]11;?\007\033]4;1;?\007\033[?996n'; cat -v`)
	l.shows("^[]11;rgb:ffff/ffff/ffff^G^[]4;1;rgb:ffff/0000/0000^G^[[?997;2n")

	asked := strings.Count(l.out.String(), "\x1b]4;255;?")
	l.types("\x1b[?997;1n")
	require.Eventually(t, func() bool { return strings.Count(l.out.String(), "\x1b]4;255;?") > asked },
		wait, 5*time.Millisecond, "a new scheme is a new palette to ask for")
	require.Eventually(t, func() bool { return strings.Count(l.out.String(), dark) > 1 },
		wait, 5*time.Millisecond, "and the dark bars come back")
	l.shows("^[[?997;2n^[[?997;1n")

	fixed := newLive(t, true)
	fixed.wrote(dark, "the first frame")
	fixed.types("\x1b]11;rgb:ffff/ffff/ffff\x07\x1b[?997;2n")
	fixed.run("echo still-here")
	fixed.wrote("still-here", "a later frame")
	assert.NotContains(t, fixed.out.String(), light, "a theme the user fixed stays")
}

func TestTheSuperKeysNeedNoPrefix(t *testing.T) {
	r := newRig(t, 100, 20)
	r.keys("meta+t")
	assert.Equal(t, "sh [sh]", r.windows())
	r.keys("meta+1")
	assert.Equal(t, "[sh] sh", r.windows())
	r.keys("shift+meta+right")
	assert.Equal(t, "sh [sh]", r.windows())
	r.keys("shift+meta+left")
	assert.Equal(t, "[sh] sh", r.windows())

	r.keys("meta+d", "shift+meta+d")
	view := r.mux.View(r.session)
	require.Len(t, view.Panes, 3)
	active := r.mux.ActivePane(r.session)
	r.keys("meta+[")
	assert.NotSame(t, active, r.mux.ActivePane(r.session))
	r.keys("meta+]")
	assert.Same(t, active, r.mux.ActivePane(r.session))
	r.keys("alt+meta+up")
	assert.NotSame(t, active, r.mux.ActivePane(r.session))
	r.keys("shift+meta+enter")
	assert.True(t, r.mux.View(r.session).Zoomed)
	r.keys("shift+meta+enter", "ctrl+meta+left", "ctrl+meta+=", "meta+up")
	_, info := r.bars()
	assert.Contains(t, info, "the shell marks no prompt")

	r.keys("meta+w")
	r.eventually(func() bool { return len(r.mux.View(r.session).Panes) == 2 }, "the pane never closed")

	// A super key with no action goes to the program, as any other key does.
	assert.Empty(t, directAction(input.ParseKey("meta+z")))
	assert.Empty(t, directAction(tml.Key{Code: 't', Mod: input.Meta, Action: input.Release}), "a key that comes up runs nothing")

	listed := DirectKeys()
	require.Len(t, listed, len(direct))
	assert.Equal(t, DirectKey{Key: "meta+t", Sequence: "\x1b[116;9u", Help: "new window"}, listed[0])
	assert.Equal(t, "focus the pane on that side", listed[9].Help, "a key with no help of its own takes the help before it")
	assert.Equal(t, "\x1b[1;11C", listed[9].Sequence)
}

func TestAKeyThatTypesNothingGoesToTheProgramAlone(t *testing.T) {
	r := newRig(t, 80, 12)
	r.reader(`printf '\033[>11u'; stty raw;`)
	release := tml.Key{Code: 'a', Text: "a", Action: input.Release}
	r.send(tml.Key{Code: 57441, Mod: input.Shift})
	r.send(release)
	r.shows("^[[57441;2u^[[97;1:3u")

	// With the prefix down, or a menu open, such a key is nobody's.
	r.keys("ctrl+b")
	r.send(release)
	_, info := r.bars()
	assert.Contains(t, info, "PREFIX", "a key that comes up does not use the prefix up")
	r.keys("?")
	r.send(release)
	assert.Equal(t, "help", r.client.overlay(), "and does not close the help")
	r.keys("esc")
	assert.Equal(t, 1, strings.Count(strings.Join(r.window(), ""), "^[[97;1:3u"))
}

func TestTheBarShowsHowTheLastCommandEnded(t *testing.T) {
	r := newRig(t, 100, 12)
	_, info := r.bars()
	assert.NotContains(t, info, "✓")
	r.typeLine(`printf '\033]133;D;0\007'`)
	r.eventually(func() bool { _, info := r.bars(); return strings.Contains(info, "sh ✓") }, "the mark of a command that worked")
	r.typeLine(`printf '\033]133;D;127\007'`)
	r.eventually(func() bool { _, info := r.bars(); return strings.Contains(info, "sh ✗ 127") }, "the status of one that failed")
	r.typeLine(`printf '\033]133;C\007'`)
	r.eventually(func() bool { _, info := r.bars(); return !strings.Contains(info, "✗") }, "no mark while a command runs")
}

func TestPromptsAndOutputFromTheKeysAndTheMenu(t *testing.T) {
	r := newRig(t, 80, 10)
	r.keys("ctrl+b", "y")
	_, info := r.bars()
	assert.Contains(t, info, "no command output to copy")

	// The quotes keep the words out of the line as the terminal echoes it, so the wait is for the output.
	r.typeLine(`clear; printf '\033]133;A\007'; echo prompt-"one"; printf '\033]133;C\007'; seq 1 30; printf '\033]133;D;0\007\033]133;A\007'; echo prompt-"two"`)
	r.shows("prompt-two")
	r.keys("ctrl+b", "y")
	lines := strings.Split(r.client.clip, "\n")
	assert.Equal(t, "1", lines[0])
	assert.Equal(t, "30", lines[len(lines)-1])
	_, info = r.bars()
	assert.Contains(t, info, "copied the last output")

	r.keys("ctrl+b", "shift+up")
	assert.Contains(t, r.window()[0], "prompt-one", "the prompt before the top of the view comes to the top")
	r.keys("shift+down")
	assert.Contains(t, strings.Join(r.window(), "\n"), "prompt-two", "the key repeats with no prefix")

	// The menu of the window row runs both, for a program that keeps the pointer.
	r.client.clip = ""
	r.clickOn(idMainMenu)
	labels := make([]string, 0, len(r.client.menu.items))
	for _, item := range r.client.menu.items {
		labels = append(labels, item.label)
	}
	assert.Contains(t, labels, "Previous prompt")
	// The menu is taller than this screen, so the item is picked by its place and not by a click.
	for n, label := range labels {
		if label == "Copy last output" {
			r.client.pick(r.program, n)
		}
	}
	assert.NotEmpty(t, r.client.clip)
}

func TestAPaneDrawsLinksAndTheShapeOfAnUnderline(t *testing.T) {
	r := newRig(t, 60, 8)
	r.typeLine(`clear; printf '\033[4:3;58:2::255:0:0mwavy\033[m \033]8;;https://example.com\007link\033]8;;\007 \033[4mplain\033[m\n'`)
	row := -1
	r.eventually(func() bool {
		for y, line := range r.lines() {
			if strings.HasPrefix(line, "wavy link plain") {
				row = y
			}
		}
		return row >= 0
	}, "the line never showed")
	frame := r.frame()
	wavy := frame.At(0, row).Style
	assert.Equal(t, cell.StrokeCurly, wavy.Stroke)
	assert.Equal(t, cell.RGB(255, 0, 0), wavy.StrokeColor)
	assert.Equal(t, "https://example.com", frame.At(5, row).Style.Link)
	assert.Empty(t, frame.At(4, row).Style.Link)
	plain := frame.At(10, row).Style
	assert.True(t, plain.Has(cell.Underline))
	assert.Equal(t, cell.StrokeDefault, plain.Stroke)
	assert.Equal(t, cell.Style{}.Underline(true), plain, "a plain underline is the style it always was")
}
