package tmuxctl

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// replay draws a screen on a fresh terminal.
func replay(t *testing.T, s Screen, scrollback int) *vt.Screen {
	screen := vt.New(s.Cols, s.Rows, vt.Options{Scrollback: scrollback})
	_, err := screen.Write(s.Bytes)
	require.NoError(t, err)
	return screen
}

// logical is a terminal's history and screen as whole lines. A wrapped row joins the next, and trailing spaces
// and blank lines at the end go.
func logical(s *vt.Screen) []string {
	var lines []string
	var cur strings.Builder
	add := func(row []vt.Cell, wrapped bool) {
		for _, c := range row {
			cur.WriteString(s.Text(c))
		}
		if !wrapped {
			lines = append(lines, strings.TrimRight(cur.String(), " "))
			cur.Reset()
		}
	}
	for i := range s.HistoryLen() {
		add(s.HistoryRow(i), s.HistoryWrapped(i))
	}
	_, rows := s.Size()
	for y := range rows {
		add(s.Row(y), y < rows-1 && s.RowWrapped(y))
	}
	return trimBlank(lines)
}

func trimBlank(lines []string) []string {
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func splitLines(text string) []string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return trimBlank(lines)
}

func TestResyncDrawsThePaneAgain(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		_, pane := l.script("test-resync-draws-the-pane-again.sh")
		require.Eventually(t, func() bool { return strings.Contains(l.direct("capture-pane", "-p", "-t", pane), "cursor here") },
			wait, 10*time.Millisecond)

		screen, err := ParseResync(l.do(Resync(pane, l.pauses())...))
		require.NoError(t, err)
		assert.Equal(t, 80, screen.Cols)
		assert.Equal(t, 24, screen.Rows)
		local := replay(t, screen, 1000)

		assert.Equal(t, splitLines(l.direct("capture-pane", "-p", "-t", pane)), splitLines(local.String()), "the screen")
		assert.Equal(t, splitLines(l.direct("capture-pane", "-p", "-J", "-t", pane, "-S", "-", "-E", "-")), logical(local),
			"the history and the screen, as whole lines")

		x, _ := strconv.Atoi(l.state(pane, "#{cursor_x}"))
		y, _ := strconv.Atoi(l.state(pane, "#{cursor_y}"))
		cursor := local.Cursor()
		assert.Equal(t, [2]int{x, y}, [2]int{cursor.X, cursor.Y}, "the cursor")
		assert.True(t, cursor.Visible)

		modes := local.Modes()
		assert.True(t, modes.AppCursor)
		assert.True(t, modes.AppKeypad)
		assert.Equal(t, vt.MouseButton, modes.Mouse)
		assert.True(t, modes.MouseSGR)
		assert.True(t, modes.Insert)
		assert.True(t, modes.AutoWrap)

		_, rows := local.Size()
		found := false
		for y := range rows {
			row := local.Row(y)
			text := ""
			for _, c := range row {
				text += local.Text(c)
			}
			if i := strings.Index(text, "green bold"); i >= 0 {
				found = true
				assert.Equal(t, vt.Indexed(2), row[i].Style.Fg)
				assert.NotZero(t, row[i].Style.Attrs&vt.Bold)
			}
		}
		assert.True(t, found, "the green line is on the screen")
	})
}

func TestResyncReadsTheAlternateScreen(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		_, pane := l.script("test-resync-reads-the-alternate-screen.sh")
		require.Eventually(t, func() bool { return l.state(pane, "#{alternate_on}") == "1" }, wait, 10*time.Millisecond)
		require.Eventually(t, func() bool { return strings.Contains(l.direct("capture-pane", "-p", "-t", pane), "bottom") },
			wait, 10*time.Millisecond)

		screen, err := ParseResync(l.do(Resync(pane, l.pauses())...))
		require.NoError(t, err)
		local := replay(t, screen, 1000)
		assert.True(t, local.Modes().AltScreen)
		assert.Equal(t, splitLines(l.direct("capture-pane", "-p", "-t", pane)), splitLines(local.String()), "the alternate screen")
		cursor := local.Cursor()
		assert.Equal(t, [2]int{6, 9}, [2]int{cursor.X, cursor.Y})

		_, err = local.Write([]byte("\x1b[?1049l"))
		require.NoError(t, err)
		assert.Equal(t, splitLines(l.direct("capture-pane", "-p", "-a", "-t", pane)), splitLines(local.String()),
			"the primary screen, once the program leaves the alternate one")
		assert.Equal(t, 2, local.Cursor().Y, "the cursor of the primary screen comes back")
	})
}

// TestTheLinesAResyncSendsAreOnesTmuxTakes sends the resync in growing prefixes of its commands. It also sends the
// pieces of its longest command on their own. A line tmux will not take is then named instead of lost in the whole
// resync.
func TestTheLinesAResyncSendsAreOnesTmuxTakes(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		_, pane := l.script("test-resync-draws-the-pane-again.sh")
		require.Eventually(t, func() bool { return strings.Contains(l.direct("capture-pane", "-p", "-t", pane), "cursor here") },
			wait, 10*time.Millisecond)

		var refused []string
		refuse := func(cmds ...Cmd) {
			for i, r := range l.do(cmds...) {
				if r.Err {
					refused = append(refused, fmt.Sprintf("%v (answer %d): %s", cmds[i], i, r.Error()))
				}
			}
		}
		// The aside reads the primary screen of a pane on the alternate screen, so it is not a prefix here.
		cmds := Resync(pane, l.pauses())[:answerAside]
		for n := 1; n <= len(cmds); n++ {
			refuse(cmds[:n]...)
		}
		for _, cmd := range []Cmd{
			{"display-message", "-p", "-t", pane, "#{pane_width}"},
			{"display-message", "-p", "-t", pane, stateFormat},
			{"capture-pane", "-p", "-t", pane, "-S", "-"},
			{"capture-pane", "-p", "-t", pane, "-E", "-"},
			{"capture-pane", "-p", "-t", pane, "-S", "0", "-E", "-"},
		} {
			refuse(cmd)
		}
		// The flags this tmux gives refresh-client, so the one that pauses a pane is named either way.
		usage := "no usage"
		if r := l.do(Cmd{"list-commands", "refresh-client"})[0]; !r.Err {
			usage = strings.Join(r.Lines, " ")
		}
		require.Empty(t, refused, "lines tmux refused; refresh-client takes %s", usage)
	})
}

// follow keeps a terminal of a pane from its output, and rebuilds it from each resync.
type follow struct {
	mu     sync.Mutex
	screen *vt.Screen
	pane   int
	block  chan struct{}
	resync int
}

func (f *follow) output(pane int, data []byte) {
	f.mu.Lock()
	mine, block := pane == f.pane, f.block
	if mine {
		f.block = nil
	}
	f.mu.Unlock()
	if !mine {
		return
	}
	if block != nil {
		// The first output waits, so the reader falls behind.
		<-block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = f.screen.Write(data)
}

func (f *follow) replace(t *testing.T, results []Result) {
	s, err := ParseResync(results)
	if !assert.NoError(t, err) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screen = vt.New(s.Cols, s.Rows, vt.Options{Scrollback: 100000})
	_, _ = f.screen.Write(s.Bytes)
	f.resync++
}

func (f *follow) lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return logical(f.screen)
}

const floodLines = 20000

var flood = fmt.Sprintf(`i=0; while [ $i -lt %d ]; do echo L$i; i=$((i+1)); done; exec sleep 600`, floodLines)

// checkFlood waits for the whole flood, then compares the terminal with every line the program printed.
func checkFlood(t *testing.T, f *follow) {
	last := fmt.Sprintf("L%d", floodLines-1)
	require.Eventually(t, func() bool {
		lines := f.lines()
		return len(lines) > 0 && lines[len(lines)-1] == last
	}, 3*wait, 20*time.Millisecond)
	lines := f.lines()
	want := make([]string, floodLines)
	for i := range want {
		want[i] = fmt.Sprintf("L%d", i)
	}
	require.Equal(t, len(want), len(lines), "no line is lost or doubled")
	assert.Equal(t, want, lines)
}

// floodPane starts the flood in a pane whose output feeds f.
func floodPane(t *testing.T, l *live, f *follow) string {
	l.one(Cmd{"set-option", "-t", l.session, "history-limit", "100000"})
	l.rec.mu.Lock()
	l.rec.onOut = f.output
	l.rec.mu.Unlock()
	_, pane := l.window("sleep 0.3; " + flood)
	f.mu.Lock()
	f.pane = paneNumber(t, pane)
	f.mu.Unlock()
	return pane
}

// resync reads a pane again and rebuilds f from it.
func resync(t *testing.T, l *live, f *follow, pane string) {
	done := make(chan struct{})
	require.NoError(t, l.client.Send(func(r []Result) {
		f.replace(t, r)
		close(done)
	}, Resync(pane, l.pauses())...))
	select {
	case <-done:
	case <-time.After(wait):
		t.Fatal("the resync got no answer")
	}
}

func TestAResyncJoinsTheLiveOutputExactly(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		l.flags("ignore-size,pause-after=5")
		f := &follow{screen: vt.New(80, 24, vt.Options{Scrollback: 100000}), pane: -1}
		pane := floodPane(t, l, f)
		require.Eventually(t, func() bool { return len(f.lines()) > 2000 }, wait, 5*time.Millisecond)
		resync(t, l, f, pane)
		assert.Equal(t, 1, f.resync)
		checkFlood(t, f)
	})
}

func TestAPausedPaneComesBackThroughAResync(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		if !l.pauses() {
			t.Skip("this tmux pauses no pane")
		}
		l.one(Cmd{"refresh-client", "-f", "ignore-size,pause-after=1"})
		release := make(chan struct{})
		f := &follow{screen: vt.New(80, 24, vt.Options{Scrollback: 100000}), pane: -1, block: release}
		pane := floodPane(t, l, f)

		// The reader holds still for longer than pause-after, so tmux stops sending the pane's output. tmux reads the pane on only for a second client.
		tmuxtest.On(t, bin, l.sock).Watch("gmux")
		time.Sleep(2500 * time.Millisecond)
		close(release)
		paused := "pause " + pane
		require.Eventually(t, func() bool {
			// tmux can keep the notice, and an answer it queued behind the output, until a later command arrives.
			require.NoError(t, l.client.Send(func([]Result) {}, Cmd{"display-message", "-p", "beat"}))
			for _, note := range l.rec.noted() {
				if note == paused {
					return true
				}
			}
			return false
		}, wait, 100*time.Millisecond, "tmux pauses the pane of a reader that fell behind")
		resync(t, l, f, pane)
		checkFlood(t, f)
	})
}
