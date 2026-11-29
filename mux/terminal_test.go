package mux

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/keys"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/vt"
	"github.com/wow-look-at-my/tml/input"
)

// catSession is a session whose one pane runs cat on a terminal that does not echo. The pane shows exactly
// what a test sends it.
func catSession(t *testing.T, m *Mux) (*Session, *Pane) {
	t.Helper()
	s := newSession(t, m, SessionOptions{Spawn: Spawn{Command: []string{"/bin/sh", "-c", "stty raw -echo; echo ready; exec cat -v"}}})
	shows(t, m, s, "ready")
	return s, m.ActivePane(s)
}

// write feeds bytes to the pane's screen as its program would print them.
func write(p *Pane, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.screen.Write([]byte(text))
}

// record keeps every event the multiplexer sends.
func record(m *Mux) func() []Event {
	var mu sync.Mutex
	var got []Event
	m.Watch(func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, e)
	})
	return func() []Event {
		mu.Lock()
		defer mu.Unlock()
		return append([]Event(nil), got...)
	}
}

func kinds(all []Event, kind EventKind) []Event {
	var out []Event
	for _, e := range all {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func TestAPaneSignalsOutward(t *testing.T) {
	m := newMux(t)
	s, pane := catSession(t, m)
	seen := record(m)

	write(pane, "\x07\x1b]9;build done\x07\x1b]777;notify;make;ok\x07\x1b]9;4;1;40\x07")
	assert.Len(t, kinds(seen(), Bell), 1)
	notes := kinds(seen(), Notify)
	require.Len(t, notes, 2)
	assert.Equal(t, Event{Kind: Notify, Session: s, Pane: pane, Text: "build done"}, notes[0])
	assert.Equal(t, "make", notes[1].Title)
	assert.Equal(t, vt.Progress{State: vt.ProgressRunning, Percent: 40}, m.Progress(s))

	session, window, ok := m.Locate(pane)
	assert.True(t, ok)
	assert.Equal(t, s.Name, session)
	assert.Equal(t, "sh", window)

	// A second pane takes the focus and reports nothing, so the session still shows the first one's progress.
	require.NoError(t, m.Split(s, layout.Columns, Spawn{}))
	assert.Equal(t, 40, m.Progress(s).Percent)
	write(m.ActivePane(s), "\x1b]9;4;2;90\x07")
	assert.Equal(t, vt.Progress{State: vt.ProgressError, Percent: 90}, m.Progress(s), "the pane in focus comes first")

	// A window nobody looks at is marked by a notification, as by a bell.
	require.NoError(t, m.NewWindow(s, Spawn{}))
	write(pane, "\x1b]9;hidden\x07")
	info, _ := m.Info(s)
	assert.True(t, info.Windows[0].Bell)

	m.KillSession(s)
	_, _, ok = m.Locate(pane)
	assert.False(t, ok)
}

func TestPanesLearnWhatTheTerminalIsLike(t *testing.T) {
	m := newMux(t)
	_, pane := catSession(t, m)
	write(pane, "\x1b[?2031h\x1b]11;?\x07")
	m.SetColor(vt.SlotBackground, 0x10, 0x20, 0x30)
	m.SetScheme(true)
	m.SetScheme(true)
	write(pane, "\x1b]11;?\x07\x1b]4;7;?\x07")
	// cat -v spells the escape as ^[ and the bell as ^G.
	require.Eventually(t, func() bool {
		return strings.Contains(strings.ReplaceAll(pane.Capture(), "\n", ""), "^[[?997;1n^[]11;rgb:1010/2020/3030^G")
	}, wait, 5*time.Millisecond, "the program hears of the scheme one time, and gets the colour that is known: %q", pane.Capture())

	assert.True(t, pane.Modes().Clusters)
	m.SetClusters(false)
	m.SetClusters(false)
	assert.False(t, pane.Modes().Clusters)
	s := newSession(t, m, SessionOptions{Name: "later"})
	later := m.ActivePane(s)
	assert.False(t, later.Modes().Clusters, "a pane started later measures the same way")
}

func TestAProgramHearsOfTheFocusOnlyWhenItChanges(t *testing.T) {
	m := newMux(t)
	_, pane := catSession(t, m)
	pane.Focus(1, true)
	write(pane, "\x1b[?1004h")
	pane.Focus(2, true)
	pane.Focus(1, false)
	pane.Focus(2, false)
	pane.Focus(2, false)
	pane.Focus(3, true)
	require.Eventually(t, func() bool { return strings.Contains(pane.Capture(), "^[[O^[[I") },
		wait, 5*time.Millisecond, "one loss when the last client left, and one gain: %q", pane.Capture())
	assert.NotContains(t, pane.Capture(), "^[[I^[[O")
}

func TestAPaneJumpsBetweenPromptsAndGivesACommandsOutput(t *testing.T) {
	m := newMux(t)
	_, pane := catSession(t, m)
	assert.False(t, pane.Marked())
	assert.False(t, pane.JumpPrompt(-1), "a shell that marks nothing gives nowhere to go")
	assert.Empty(t, pane.LastOutput())

	write(pane, "\x1b[2J\x1b[H")
	for _, command := range []string{"one", "two"} {
		write(pane, "\x1b]133;A\x07$ "+command+"\r\n\x1b]133;C\x07")
		for line := range 30 {
			write(pane, command+" line "+string(rune('a'+line%26))+"\r\n")
		}
		write(pane, "\x1b]133;D;0\x07")
	}
	write(pane, "\x1b]133;A\x07$ ")
	assert.True(t, pane.Marked())
	info := pane.Info()
	assert.True(t, info.Exited)
	assert.Zero(t, info.Exit)

	out := pane.LastOutput()
	assert.True(t, strings.HasPrefix(out, "two line a\ntwo line b"), "%q", out)
	assert.True(t, strings.HasSuffix(out, "two line d"), "the output ends before the next prompt: %q", out)
	assert.Equal(t, 30, strings.Count(out, "\n")+1)

	top := func() string {
		var line string
		pane.Draw(func(f Frame) { line = strings.TrimRight(rowText(f, 0), " ") })
		return line
	}
	require.True(t, pane.JumpPrompt(-1))
	assert.Equal(t, "$ two", top())
	require.True(t, pane.JumpPrompt(-1))
	assert.Equal(t, "$ one", top())
	assert.False(t, pane.JumpPrompt(-1), "there is no prompt before the first")
	require.True(t, pane.JumpPrompt(1))
	assert.Equal(t, "$ two", top())
	require.True(t, pane.JumpPrompt(1))
	assert.Zero(t, pane.Info().Offset, "past the last prompt is the live screen")
	assert.False(t, pane.JumpPrompt(1))

	write(pane, "\x1b]133;C\x07")
	assert.False(t, pane.Info().Exited, "a command runs")
	write(pane, "\x1b]133;D;3\x07\x1b]133;A\x07$ ")
	assert.Empty(t, pane.LastOutput(), "a command that printed nothing has no output")
	assert.Equal(t, 3, pane.Info().Exit)
}

func rowText(f Frame, y int) string {
	var b strings.Builder
	for _, c := range f.Row(y) {
		b.WriteString(f.Screen.Text(c))
	}
	return b.String()
}

func TestAPaneSendsKeysInTheFormItsProgramAskedFor(t *testing.T) {
	m := newMux(t)
	_, pane := catSession(t, m)
	pane.Key(input.ParseKey("shift+enter"))
	pane.Key(input.Key{Code: 'a', Mod: input.Ctrl, Action: input.Release})
	write(pane, "\x1b[>3u")
	assert.Equal(t, keys.Disambiguate|keys.Events, pane.Info().Keyboard)
	pane.Scroll(1)
	assert.False(t, pane.Key(input.Key{Code: 'a', Mod: input.Ctrl, Action: input.Release}), "a release moves no view")
	pane.Key(input.ParseKey("shift+enter"))
	// The enter before the flags is a carriage return, which cat -v shows as ^M.
	require.Eventually(t, func() bool { return strings.Contains(pane.Capture(), "^M^[[97;5:3u^[[13;2u") },
		wait, 5*time.Millisecond, "%q", pane.Capture())
}
