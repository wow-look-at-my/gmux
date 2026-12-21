package client

import (
	"encoding/base64"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/server"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// TestMain lets the test binary stand in for the program a client starts as its server.
func TestMain(m *testing.M) {
	if len(os.Args) == 5 && os.Args[1] == "server" && os.Args[2] == "run" && os.Args[3] == "--socket" {
		srv := server.New(server.Options{Socket: os.Args[4], NoStats: true, NoPRs: true, Mux: mux.Config{Shell: "/bin/sh"}})
		if err := srv.Listen(); err != nil {
			os.Exit(1)
		}
		_ = srv.Serve()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func env() []string { return append(os.Environ(), "PS1=$ ", "ENV=", "TERM=xterm-256color") }

// serve runs a server in this process.
func serve(t *testing.T) (*server.Server, string) {
	t.Helper()
	socket := filepath.Join(socketDir(t), "s.sock")
	srv := server.New(server.Options{Socket: socket, NoStats: true, NoPRs: true, Mux: mux.Config{Shell: "/bin/sh"}})
	require.NoError(t, srv.Listen())
	go srv.Serve()
	t.Cleanup(srv.Close)
	return srv, socket
}

type result struct {
	resp server.Response
	err  error
}

func attach(socket string, req server.Request, s *ttytest.Screen) chan result {
	done := make(chan result, 1)
	go func() {
		resp, err := Attach(socket, req, Terminal{In: s.TTY, Out: s.TTY})
		done <- result{resp, err}
	}()
	return done
}

func await(t *testing.T, done chan result) result {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(ttytest.Wait):
		t.Fatal("the attach never ended")
		return result{}
	}
}

func TestAttachDrawsTheSessionOnTheTerminalAndDetachGivesItBack(t *testing.T) {
	srv, socket := serve(t)
	term := ttytest.Open(t, 100, 24)
	done := attach(socket, server.Request{Create: true, Name: "e2e", Env: env()}, term)
	term.Shows(" local ")
	term.Shows("sh ×")
	term.Shows("99×21")

	term.Send("echo attached-$((2+3))\r")
	term.Shows("attached-5")

	// A shell behind a tab draws its prompt again when its size changes, and that marks its tab.
	term.Alike("#×", " ×")

	// A second tab in the pane gives the pane a row of tabs.
	term.Send("\x02C")
	term.Shows(" sh ×  sh ×  +")
	term.Gone("attached-5")
	term.Send("echo second-$((1+1))\r")
	term.Shows("second-2")
	// The row starts at one cell for as long as the pane is there, so the test reads that cell one time.
	x, y := term.Find(" sh ×  sh ×  +")
	x++
	term.Click(x, y)
	term.Shows("attached-5")
	term.Click(x+len([]rune("sh ×  sh ×  +"))-1, y)
	term.Shows("sh ×  sh ×  sh ×  +")
	term.Gone("attached-5")
	// The shell behind the new tab draws its prompt before the tab goes behind another, so it marks no tab later.
	term.Send("echo third-$((1+2))\r")
	term.Shows("third-3")
	term.Click(x, y)
	term.Shows("attached-5")

	// The close cell at the end of a tab closes that tab. The pane alone again has no row of tabs.
	term.Click(x+len([]rune("sh ×  sh ×"))-1, y)
	term.Gone("sh ×  sh ×  sh ×")
	term.Shows(" sh ×  sh ×  +")
	term.Click(x+len([]rune("sh ×  sh ×"))-1, y)
	term.Gone(" sh ×  sh ×")
	term.Gone(" sh ×  +")
	term.Shows("attached-5")

	// A second window has a tab on the row over the window, and a click on a tab there shows its window.
	term.Send("\x02c")
	term.Shows("2:sh")
	term.Gone("attached-5")
	x, y = term.Find("1:sh")
	term.Click(x, y)
	term.Shows("attached-5")

	term.Resize(70, 20)
	term.Shows("69×17")

	term.Send("\x02d")
	r := await(t, done)
	require.NoError(t, r.err)
	assert.Equal(t, server.ExitDetached, r.resp.Exit)
	assert.Equal(t, "e2e", r.resp.Session)
	require.Eventually(t, func() bool {
		modes := term.Modes()
		return !modes.AltScreen && modes.Mouse == vt.MouseOff && term.CursorVisible()
	}, ttytest.Wait, 10*time.Millisecond, "the terminal was not given back as it was")

	// The session kept running, and a second terminal picks it up where it was.
	second := ttytest.Open(t, 90, 20)
	done = attach(socket, server.Request{Target: "e2e"}, second)
	second.Shows("attached-5")
	second.Send("exit\r")
	second.Gone("2:sh")
	second.Send("exit\r")
	r = await(t, done)
	require.NoError(t, r.err)
	assert.Equal(t, server.ExitExited, r.resp.Exit)
	select {
	case <-srv.Done():
	case <-time.After(ttytest.Wait):
		t.Fatal("the server outlived its last session")
	}
}

// The client and the terminal talk past the frame: the key reports, the focus, and the name of the window. A
// program in a pane prints a picture, and the terminal the client is attached to ends up holding it. This covers
// the whole way from the pane's screen through the client's program to the terminal.
func TestAPictureInAPaneReachesTheTerminal(t *testing.T) {
	_, socket := serve(t)
	term := ttytest.Open(t, 100, 24)
	attach(socket, server.Request{Create: true, Name: "pictures", Env: append(env(), mux.PicturesEnv+"=1")}, term)
	term.Shows("sh ×")
	assert.Empty(t, term.Pictures())

	head := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	head = binary.BigEndian.AppendUint32(head, 30)
	file := append(binary.BigEndian.AppendUint32(head, 40), "pixels"...)
	term.Send(`printf '\033_Ga=T,f=100,i=4,c=3,r=2,q=2;` + base64.StdEncoding.EncodeToString(file) + `\033\\'` + "\r")

	var shown []vt.Picture
	assert.Eventually(t, func() bool {
		shown = term.Pictures()
		return len(shown) == 1
	}, ttytest.Wait, 10*time.Millisecond)
	// The screen is read after the wait, so a failure shows what the terminal held at its end.
	require.Len(t, shown, 1, "the terminal never held the picture; it shows:\n%q", term.Text())

	assert.Equal(t, vt.Picture{Key: shown[0].Key, Format: 100, Width: 30, Height: 40, Data: file, Cols: 3, Rows: 2}, shown[0])
}

// A program in a pane asks what the clipboard holds, and reads what the terminal around the client holds.
func TestAProgramInAPaneReadsTheTerminalsClipboard(t *testing.T) {
	_, socket := serve(t)
	term := ttytest.Open(t, 100, 24)
	attach(socket, server.Request{Create: true, Name: "clip", Env: env()}, term)
	term.Shows("sh ×")

	// What a program puts in the clipboard reaches the terminal.
	term.Send(`printf '\033]52;c;` + base64.StdEncoding.EncodeToString([]byte("from the pane")) + `\007'` + "\r")
	require.Eventually(t, func() bool { return term.Clipboard() == "from the pane" }, ttytest.Wait, 10*time.Millisecond)

	// A terminal that keeps its clipboard to itself answers nothing.
	term.Send(`printf '\033]52;c;?\007'; echo asked-on""ce` + "\r")
	term.Shows("asked-once")
	term.Send(`echo and-wait""ed` + "\r")
	term.Shows("and-waited")

	// The answer ends with no line end, so the program reads its terminal byte by byte.
	term.SetClipboard("from the terminal")
	term.Send(`stty raw -echo; printf '\033]52;c;?\007'; cat -v` + "\r")
	term.Shows("^[]52;c;" + base64.StdEncoding.EncodeToString([]byte("from the terminal")) + "^G")
	assert.Equal(t, 1, strings.Count(term.Text(), "^[]52;"), "the terminal answered one time, and the program read one answer")
}

func TestAttachTalksToTheTerminal(t *testing.T) {
	_, socket := serve(t)
	term := ttytest.Open(t, 100, 24)
	done := attach(socket, server.Request{Create: true, Name: "talk", Env: env()}, term)
	term.Shows(" local ")
	require.Eventually(t, func() bool {
		modes := term.Modes()
		return modes.Keyboard == vt.KeysDisambiguate && modes.FocusEvents && modes.SchemeEvents
	}, ttytest.Wait, 10*time.Millisecond, "the client asks for plain key reports, the focus and the colour scheme")
	require.Eventually(t, func() bool { return strings.HasSuffix(term.Title(), " — talk") },
		ttytest.Wait, 10*time.Millisecond, "the window is named after the session: %q", term.Title())

	// A program that asks for more gets it from the terminal, and reads a key the form cannot say.
	term.Send("printf '\\033[>3u'; stty raw -echo; echo reader-is-\"up\"; cat -v\r")
	term.Shows("reader-is-up")
	require.Eventually(t, func() bool { return term.Modes().Keyboard == vt.KeysDisambiguate|vt.KeysEvents },
		ttytest.Wait, 10*time.Millisecond, "the terminal is asked for what the program reads")
	term.Send("\x1b[13;2u\x1b[97;5:3u\x1b[O")
	term.Shows("^[[13;2u^[[97;5:3u")

	term.Send("\x02d")
	r := await(t, done)
	require.NoError(t, r.err)
	require.Eventually(t, func() bool {
		modes := term.Modes()
		return modes.Keyboard == 0 && !modes.FocusEvents && !modes.SchemeEvents
	}, ttytest.Wait, 10*time.Millisecond, "the terminal gets its keys back")
}

func TestATerminalThatGoesAwayStopsCountingForTheSize(t *testing.T) {
	_, socket := serve(t)
	small := ttytest.Open(t, 80, 24)
	attach(socket, server.Request{Create: true, Name: "shared", Env: env()}, small)
	small.Shows("79×21")

	big := ttytest.Open(t, 120, 40)
	attach(socket, server.Request{Target: "shared"}, big)
	big.Shows("79×21")

	small.Hangup()
	big.Shows("119×37")
}

func TestTheMarkOfAMenuFollowsThePointerAtOnce(t *testing.T) {
	_, socket := serve(t)
	term := ttytest.Open(t, 80, 24)
	attach(socket, server.Request{Create: true, Env: env()}, term)
	term.Shows("≡")
	x, y := term.Find("≡")
	term.Click(x, y)
	term.Shows("Keyboard shortcuts")

	// The clock paints a frame each second. A mark that waits for the clock is late on most of these moves.
	const soon = 250 * time.Millisecond
	for range 4 {
		for _, item := range []string{"Session", "Keyboard shortcuts"} {
			x, y := term.Find(item)
			plain := term.Style(x, y)
			term.Move(x, y)
			require.Eventually(t, func() bool { return term.Style(x, y) != plain }, soon, 5*time.Millisecond,
				"the mark did not reach %q", item)
		}
	}

	// The pointer on a line with a submenu opens it beside the line, with no click.
	x, y = term.Find("Pane")
	term.Move(x, y)
	term.Shows("Close pane")
	sx, sy := term.Find("Split right")
	assert.Equal(t, y, sy, "the first line of the submenu is on the row of the line that opened it")
	assert.Greater(t, sx, x, "and the submenu is on its right")
}

func TestAttachEndsWhenTheServerCloses(t *testing.T) {
	srv, socket := serve(t)
	term := ttytest.Open(t, 80, 20)
	done := attach(socket, server.Request{Create: true, Env: env()}, term)
	term.Shows("sh ×")
	srv.Close()
	r := await(t, done)
	require.NoError(t, r.err)
	assert.Equal(t, server.ExitClosed, r.resp.Exit)
}

func TestAttachReportsWhatTheServerRefuses(t *testing.T) {
	_, socket := serve(t)
	term := ttytest.Open(t, 80, 20)
	_, err := Attach(socket, server.Request{Target: "nothing"}, Terminal{In: term.TTY, Out: term.TTY})
	require.ErrorContains(t, err, "no sessions")
}

func TestAttachNeedsATerminalAndAServer(t *testing.T) {
	notTerminal, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer notTerminal.Close()
	_, err = Attach("/nonexistent/s.sock", server.Request{}, Terminal{In: notTerminal, Out: notTerminal})
	require.ErrorContains(t, err, "needs a terminal")

	term := ttytest.Open(t, 80, 20)
	_, err = Attach(filepath.Join(socketDir(t), "none.sock"), server.Request{}, Terminal{In: term.TTY, Out: term.TTY})
	require.ErrorContains(t, err, "no server is running")
}

func TestAttachPutsTheTerminalBackWhenTheServerIsLost(t *testing.T) {
	socket := filepath.Join(socketDir(t), "s.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		// A server that takes the request and dies.
		conn, err := ln.AcceptUnix()
		if err != nil {
			return
		}
		var req server.Request
		_ = server.NewReader(conn).Read(&req)
		conn.Close()
	}()

	term := ttytest.Open(t, 80, 20)
	term.Feed([]byte("\x1b[?1049h\x1b[?25l"))
	_, err = Attach(socket, server.Request{}, Terminal{In: term.TTY, Out: term.TTY})
	require.ErrorContains(t, err, "lost the server")
	require.Eventually(t, func() bool { return !term.Modes().AltScreen && term.CursorVisible() },
		ttytest.Wait, 10*time.Millisecond)
}

func TestStartRunsAServerThatOutlivesTheCall(t *testing.T) {
	socket := filepath.Join(socketDir(t), "started.sock")
	exe, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, Start(socket, exe))
	defer server.Ask(socket, server.Request{Op: server.OpKillServer})

	_, err = server.Ask(socket, server.Request{Op: server.OpNew, Env: env()})
	require.NoError(t, err)
	resp, err := server.Ask(socket, server.Request{Op: server.OpList})
	require.NoError(t, err)
	assert.Len(t, resp.Sessions, 1)

	// A server that already answers is left alone.
	require.NoError(t, Start(socket, "/nonexistent/program"))
}

// fakeSystemdRun puts a systemd-run with the given body first on the PATH. It writes its arguments to the file the
// test gets back.
func fakeSystemdRun(t *testing.T, body string) (said string) {
	t.Helper()
	dir := t.TempDir()
	said = filepath.Join(dir, "said")
	script := "#!/bin/sh\necho \"$*\" >>" + said + "\n" + body + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "systemd-run"), []byte(script), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return said
}

func TestStartAsksSystemdForAScopeOfTheServersOwn(t *testing.T) {
	t.Serial("the test sets PATH, which every test of this process starts programs by")
	said := fakeSystemdRun(t, `while [ "$1" != "--" ]; do shift; done; shift; exec "$@"`)
	socket := filepath.Join(socketDir(t), "scoped.sock")
	exe, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, Start(socket, exe))
	defer server.Ask(socket, server.Request{Op: server.OpKillServer})

	asked, err := os.ReadFile(said)
	require.NoError(t, err)
	assert.Equal(t, "--user --scope --quiet --collect -p Delegate=yes -- /bin/sh -c exec \"$0\" \"$@\" "+exe+" server run --socket "+socket+"\n",
		string(asked), "the server starts in a scope it may make control groups in")
}

func TestStartRunsTheServerAsItIsWhereSystemdGivesNoScope(t *testing.T) {
	t.Serial("the test sets PATH, which every test of this process starts programs by")
	said := fakeSystemdRun(t, `echo "Failed to connect to bus" >&2; exit 1`)
	socket := filepath.Join(socketDir(t), "plain.sock")
	exe, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, Start(socket, exe))
	defer server.Ask(socket, server.Request{Op: server.OpKillServer})

	asked, err := os.ReadFile(said)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(asked), "\n"), "systemd was asked one time")
	_, err = server.Ask(socket, server.Request{Op: server.OpList})
	require.NoError(t, err, "the server answers all the same")
}

func TestStartReportsAServerThatDoesNotCome(t *testing.T) {
	socket := filepath.Join(socketDir(t), "never.sock")
	err := Start(socket, "/bin/false")
	require.ErrorContains(t, err, "did not start")
	require.ErrorContains(t, err, socket+".log")
}
