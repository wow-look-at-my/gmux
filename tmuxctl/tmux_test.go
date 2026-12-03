package tmuxctl

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// version is the version of the test's tmux.
func (l *live) version() string {
	out, err := exec.Command(l.bin, "-V").Output()
	require.NoError(l.t, err, l.bin)
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "tmux ")
}

// pauses reports whether the test's tmux pauses a pane and takes client flags.
func (l *live) pauses() bool {
	return Pauses(l.version())
}

// flags sets flags on the test's client, on a tmux that has them.
func (l *live) flags(flags string) {
	if l.pauses() {
		l.one(Cmd{"refresh-client", "-f", flags})
	}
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

// script starts a script of testdata in a new window, and returns the window and its pane.
func (l *live) script(name string) (window, pane string) {
	l.t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", name))
	require.NoError(l.t, err)
	return l.window("exec sh " + path)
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
			"tab\there", "héllo wörld €", "#{pane_id} ## #", "-dash", "--", "%1:pause",
		} {
			// An option stores the word as tmux read it, and a format reads it back with nothing escaped.
			got := l.do(
				Cmd{"set-option", "-t", l.session, "@word", word},
				Cmd{"display-message", "-p", "#{@word}"},
			)
			require.False(t, got[0].Err, got[0].Error())
			stored := word
			if strings.HasPrefix(l.version(), "3.4") {
				stored = strings.ReplaceAll(word, "$H", `\$H`)
			}
			assert.Equal(t, []string{stored}, got[1].Lines, word)
			// A message prints the word with nothing between the parser and the answer.
			assert.Equal(t, word, l.one(Cmd{"display-message", "-p", "--", Literal(word)}), word)
		}
		assert.Equal(t, "-dash", l.one(Cmd{"display-message", "-p", "--", "-dash"}), "a word after the end of the flags")
		assert.Equal(t, "a # b", l.one(Cmd{"display-message", "-p", "--", Literal("a # b")}), "a hash sign in a format")
	})
}

// TestQuotedWordsReachAProgramUnchanged sends the same words as a program's arguments, which is where the words of
// a command end up.
func TestQuotedWordsReachAProgramUnchanged(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		for _, word := range []string{
			"plain", "a b", "it's", `double "quotes"`, "semi;colon ;", "$HOME and ~", "{braces}", `back\slash`,
			"tab\there", "héllo wörld €", "#{pane_id} ## #", "-dash", "--", "%if", "%3:pause",
		} {
			pane := l.one(Cmd{"new-window", "-d", "-t", l.session + ":", "-P", "-F", "#{pane_id}", "--",
				"sh", "-c", `printf '<%s>\n' "$1"; exec sleep 600`, "sh", word})
			want := "<" + word + ">\r\n"
			require.Eventually(t, func() bool { return strings.Contains(l.rec.out(paneNumber(t, pane)), want) },
				wait, 10*time.Millisecond, "%q reaches the program as one argument", word)
		}
	})
}

func TestAFailedCommandSkipsTheRestOfItsLine(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		first := make(chan []Result, 1)
		require.NoError(t, l.client.Send(func(r []Result) { first <- r },
			Cmd{"display-message", "-p", "a"}, Cmd{"kill-window", "-t", "@99"}, Cmd{"display-message", "-p", "b"}))
		second := l.do(Cmd{"display-message", "-p", "c"})
		r := <-first
		require.Len(t, r, 3)
		assert.Equal(t, []string{"a"}, r[0].Lines)
		assert.True(t, r[1].Err)
		assert.Equal(t, skipped, r[2], "tmux runs nothing after a failed command on its line")
		assert.Equal(t, []string{"c"}, second[0].Lines, "the next line's answer is its own")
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
