package tmuxctl

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// binaries is every tmux the tests drive: the one on PATH, then each
// GMUX_TEST_TMUX lists. A machine with no tmux fails the tests.
func binaries(t *testing.T) []string {
	path, err := exec.LookPath("tmux")
	require.NoError(t, err, "these tests drive a real tmux, and none is on PATH")
	bins := []string{path}
	for _, extra := range filepath.SplitList(os.Getenv("GMUX_TEST_TMUX")) {
		if extra != "" {
			bins = append(bins, extra)
		}
	}
	return bins
}

// eachTmux runs a test once for every tmux.
func eachTmux(t *testing.T, test func(t *testing.T, bin string)) {
	for _, bin := range binaries(t) {
		out, err := exec.Command(bin, "-V").Output()
		require.NoError(t, err, bin)
		t.Run(strings.TrimSpace(string(out)), func(t *testing.T) { test(t, bin) })
	}
}

// live is a control client on a tmux server of the test's own.
type live struct {
	t       *testing.T
	bin     string
	sock    string
	session string
	client  *Client
	rec     *recorder
}

func environ() []string {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "TMUX=") && !strings.HasPrefix(entry, "TMUX_PANE=") {
			env = append(env, entry)
		}
	}
	return env
}

func start(t *testing.T, bin string) *live {
	// A socket path has a small limit, so the directory is short rather than the test's own.
	dir, err := os.MkdirTemp("", "tm")
	require.NoError(t, err)
	sock := filepath.Join(dir, "s")
	cmd := exec.Command(bin, "-S", sock, "-f", "/dev/null", "-u", "-C",
		"new-session", "-A", "-s", "gmux", "-x", "80", "-y", "24", bin, "-S", sock, "wait-for", "gmux-anchor")
	cmd.Env = environ()
	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	outR, outW, err := os.Pipe()
	require.NoError(t, err)
	cmd.Stdin, cmd.Stdout = inR, outW
	require.NoError(t, cmd.Start())
	inR.Close()
	outW.Close()

	l := &live{t: t, bin: bin, sock: sock, rec: newRecorder()}
	l.client = New(l.rec)
	up := make(chan struct{})
	var once sync.Once
	ended := make(chan error, 1)
	go func() {
		ended <- l.client.Run(context.Background(), outR, inW, func() { once.Do(func() { close(up) }) })
	}()
	t.Cleanup(func() {
		_ = exec.Command(bin, "-S", sock, "kill-server").Run()
		inW.Close()
		select {
		case <-ended:
		case <-time.After(wait):
			t.Error("the control client did not end")
		}
		_ = cmd.Wait()
		outR.Close()
		os.RemoveAll(dir)
	})
	select {
	case <-up:
	case <-time.After(wait):
		t.Fatal("tmux did not answer")
	}
	l.session = l.one(Cmd{"display-message", "-p", "#{session_id}"})
	return l
}

// do sends one line of commands and waits for their answers.
func (l *live) do(cmds ...Cmd) []Result {
	l.t.Helper()
	ch := make(chan []Result, 1)
	require.NoError(l.t, l.client.Send(func(r []Result) { ch <- r }, cmds...))
	select {
	case r := <-ch:
		return r
	case <-time.After(wait):
		l.t.Fatalf("tmux did not answer %v", cmds)
		return nil
	}
}

// one sends one command that must work, and returns the first line of its answer.
func (l *live) one(cmd Cmd) string {
	l.t.Helper()
	r := l.do(cmd)[0]
	require.False(l.t, r.Err, "%v: %s", cmd, r.Error())
	if len(r.Lines) == 0 {
		return ""
	}
	return r.Lines[0]
}

// direct runs a tmux command beside the control client, for a second view of the server.
func (l *live) direct(args ...string) string {
	l.t.Helper()
	cmd := exec.Command(l.bin, append([]string{"-S", l.sock}, args...)...)
	cmd.Env = environ()
	out, err := cmd.Output()
	require.NoError(l.t, err, "%v", args)
	return string(out)
}

// window starts a program in a new window that nobody shows, and returns the window and its pane.
func (l *live) window(script string) (window, pane string) {
	l.t.Helper()
	ids := strings.Fields(l.one(Cmd{"new-window", "-d", "-t", l.session + ":", "-P", "-F", "#{window_id} #{pane_id}",
		"--", "sh", "-c", script}))
	require.Len(l.t, ids, 2)
	return ids[0], ids[1]
}

// state reads one format of a pane.
func (l *live) state(pane, format string) string {
	return strings.TrimSpace(l.direct("display-message", "-p", "-t", pane, format))
}

func TestQuotedWordsReachTmuxUnchanged(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		for _, word := range []string{
			"plain", "a b", "it's", `double "quotes"`, "semi;colon ;", "$HOME and ~", "{braces}", `back\slash`,
			"tab\there", "héllo wörld €", "#{pane_id} ## #", "-dash",
		} {
			assert.Equal(t, word, l.one(Cmd{"display-message", "-p", Literal(word)}), word)
		}
	})
}

func TestKeysReachTheProgramByteForByte(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		file := filepath.Join(t.TempDir(), "typed")
		_, pane := l.window("stty raw -echo -iexten; echo ready; exec cat > " + file)
		require.Eventually(t, func() bool { return strings.Contains(l.rec.out(paneNumber(t, pane)), "ready") }, wait, 10*time.Millisecond)

		// Text, controls, escape sequences and UTF-8, as a keyboard and a paste send them.
		var typed []byte
		for b := 0; b < 0x80; b++ {
			typed = append(typed, byte(b))
		}
		typed = append(typed, "héllo wörld € \x1b[A\x1b[1;5C 😀"...)
		cmds := Keys(pane, typed)
		for len(cmds) > 0 {
			n := min(len(cmds), 8)
			for _, r := range l.do(cmds[:n]...) {
				require.False(t, r.Err, r.Error())
			}
			cmds = cmds[n:]
		}
		require.Eventually(t, func() bool {
			data, _ := os.ReadFile(file)
			return len(data) >= len(typed)
		}, wait, 10*time.Millisecond)
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Equal(t, typed, data)
	})
}

func paneNumber(t *testing.T, pane string) int {
	n, ok := PaneID(pane)
	require.True(t, ok, pane)
	return n
}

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
		_, pane := l.window(`printf '\033[31mred line\033[0m\n'
i=0; while [ $i -lt 40 ]; do echo "history $i"; i=$((i+1)); done
printf 'a long line that wraps: %s\n' "$(printf 'x%.0s' $(seq 1 120))"
printf '\033[1;32mgreen bold\033[0m\n'
printf '\033[?1h\033=\033[?1002h\033[?1006h\033[4h\033[5;20r\033[8;3Hcursor here'
exec sleep 600`)
		require.Eventually(t, func() bool { return strings.Contains(l.direct("capture-pane", "-p", "-t", pane), "cursor here") },
			wait, 10*time.Millisecond)

		screen, err := ParseResync(l.do(Resync(pane)...))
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
		_, pane := l.window(`printf 'primary one\nprimary two\n'
printf '\033[?1049h\033[2J\033[3;5Halternate text\033[10;1Hbottom'
exec sleep 600`)
		require.Eventually(t, func() bool { return l.state(pane, "#{alternate_on}") == "1" }, wait, 10*time.Millisecond)
		require.Eventually(t, func() bool { return strings.Contains(l.direct("capture-pane", "-p", "-t", pane), "bottom") },
			wait, 10*time.Millisecond)

		screen, err := ParseResync(l.do(Resync(pane)...))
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

// follow keeps a terminal of a pane from its output, and rebuilds it from each resync.
type follow struct {
	mu     sync.Mutex
	screen *vt.Screen
	pane   int
	block  chan struct{}
	resync int
}

func (f *follow) output(pane int, data []byte) {
	if pane != f.pane {
		return
	}
	if f.block != nil {
		// The first output waits, so the reader falls behind.
		<-f.block
		f.block = nil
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

func TestAResyncJoinsTheLiveOutputExactly(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		l.one(Cmd{"refresh-client", "-f", "ignore-size,pause-after=5"})
		l.one(Cmd{"set-option", "-t", l.session, "history-limit", "100000"})
		f := &follow{screen: vt.New(80, 24, vt.Options{Scrollback: 100000}), pane: -1}
		l.rec.mu.Lock()
		l.rec.onOut = f.output
		l.rec.mu.Unlock()
		_, pane := l.window("sleep 0.3; " + flood)
		f.mu.Lock()
		f.pane = paneNumber(t, pane)
		f.mu.Unlock()
		require.Eventually(t, func() bool { return len(f.lines()) > 2000 }, wait, 5*time.Millisecond)

		done := make(chan struct{})
		require.NoError(t, l.client.Send(func(r []Result) {
			f.replace(t, r)
			close(done)
		}, Resync(pane)...))
		<-done
		assert.Equal(t, 1, f.resync)
		checkFlood(t, f)
	})
}

func TestAPausedPaneComesBackThroughAResync(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		l.one(Cmd{"refresh-client", "-f", "ignore-size,pause-after=1"})
		l.one(Cmd{"set-option", "-t", l.session, "history-limit", "100000"})
		release := make(chan struct{})
		f := &follow{screen: vt.New(80, 24, vt.Options{Scrollback: 100000}), pane: -1, block: release}
		l.rec.mu.Lock()
		l.rec.onOut = f.output
		l.rec.mu.Unlock()
		_, pane := l.window("sleep 0.3; " + flood)
		f.mu.Lock()
		f.pane = paneNumber(t, pane)
		f.mu.Unlock()

		// The reader holds still for longer than pause-after, so tmux stops sending the pane's output.
		time.Sleep(2500 * time.Millisecond)
		close(release)
		paused := "pause " + pane
		require.Eventually(t, func() bool {
			for _, note := range l.rec.noted() {
				if note == paused {
					return true
				}
			}
			return false
		}, wait, 10*time.Millisecond, "tmux pauses the pane of a reader that fell behind")

		done := make(chan struct{})
		require.NoError(t, l.client.Send(func(r []Result) {
			f.replace(t, r)
			close(done)
		}, Resync(pane)...))
		<-done
		checkFlood(t, f)
	})
}

func TestLayoutsOfARealWindow(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		window, first := l.window("exec sleep 600")
		second := l.one(Cmd{"split-window", "-d", "-h", "-t", first, "-P", "-F", "#{pane_id}", "--", "sleep", "600"})
		l.one(Cmd{"split-window", "-d", "-v", "-t", second, "--", "sleep", "600"})

		text := l.state(window, "#{window_layout}")
		c, err := ParseLayout(text)
		require.NoError(t, err)
		assert.Equal(t, text, FormatLayout(c))
		tr, err := layout.Build(c)
		require.NoError(t, err)
		placed := map[layout.ID]layout.Rect{}
		for _, p := range tr.Layout(c.Rect()).Panes {
			placed[p.ID] = p.Rect
		}
		panes := splitLines(l.direct("list-panes", "-t", window, "-F", "#{pane_id} #{pane_left} #{pane_top} #{pane_width} #{pane_height}"))
		require.Len(t, panes, 3)
		for _, line := range panes {
			var id string
			var r layout.Rect
			_, err := fmt.Sscanf(line, "%s %d %d %d %d", &id, &r.X, &r.Y, &r.W, &r.H)
			require.NoError(t, err)
			assert.Equal(t, r, placed[layout.ID(paneNumber(t, id))], "pane %s", id)
		}

		// A layout gmux writes, with a divider moved, is one tmux takes as it is.
		divider := tr.Layout(c.Rect()).Dividers[0]
		require.True(t, tr.Drag(divider.Ref, 30, 0, c.Rect()))
		mine := FormatLayout(tr.Cells(c.Rect()))
		require.NotEqual(t, text, mine)
		l.one(Cmd{"select-layout", "-t", window, mine})
		assert.Equal(t, mine, l.state(window, "#{window_layout}"))
	})
}

func TestTheKeeperCommandsOfAWindow(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		ids := strings.Fields(l.one(Cmd{"new-window", "-d", "-t", l.session + ":", "-n", "a label", "-P", "-F",
			"#{window_id} #{pane_id}", "-c", "/tmp", "-e", "COLORTERM=truecolor", "-e", "GMUX_HOST=box", "--",
			"sh", "-c", "echo $COLORTERM $GMUX_HOST; pwd; exec sleep 600"}))
		require.Len(t, ids, 2)
		window, pane := ids[0], ids[1]
		for _, r := range l.do(
			Cmd{"set-option", "-w", "-t", window, "@gmux", "owner/key"},
			Cmd{"resize-window", "-t", window, "-x", "57", "-y", "13"},
		) {
			require.False(t, r.Err, r.Error())
		}
		assert.Equal(t, "owner/key 57x13 manual", l.state(window, "#{@gmux} #{window_width}x#{window_height} #{window-size}"))
		require.Eventually(t, func() bool { return strings.Contains(l.rec.out(paneNumber(t, pane)), "/tmp") }, wait, 10*time.Millisecond)
		assert.Contains(t, l.rec.out(paneNumber(t, pane)), "truecolor box")

		l.one(Cmd{"kill-window", "-t", window})
		require.Eventually(t, func() bool {
			for _, note := range l.rec.noted() {
				if note == "unlinked-window-close "+window || note == "window-close "+window {
					return true
				}
			}
			return false
		}, wait, 10*time.Millisecond, "tmux reports the window closed")
	})
}
