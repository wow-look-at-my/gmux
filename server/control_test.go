package server

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
	"github.com/wow-look-at-my/go-tmux/vt"
)

const tick = 10 * time.Millisecond

// heard keeps what a control session wrote outside its answers.
type heard struct {
	mu     sync.Mutex
	output map[int][]byte
	notes  []string
}

func (h *heard) Output(pane int, data []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.output[pane] = append(h.output[pane], data...)
}

func (h *heard) Notify(name, rest string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.notes = append(h.notes, name+" "+rest)
}

func (h *heard) of(pane int) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return string(h.output[pane])
}

func (h *heard) noted(text string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, note := range h.notes {
		if note == text {
			return true
		}
	}
	return false
}

// controlClient is the keeper's side of a control session with a test server.
func controlClient(t *testing.T, path string) (*tmuxctl.Client, *heard) {
	return controlClientOf(t, path, "")
}

// controlClientOf is a control session that mirrors a session of the server, or keeps programs with no target.
func controlClientOf(t *testing.T, path, target string) (*tmuxctl.Client, *heard) {
	conn, err := Dial(path)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	require.NoError(t, WriteMessage(conn, Request{Op: OpControl, Target: target}))
	h := &heard{output: map[int][]byte{}}
	c := tmuxctl.New(h)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	up := make(chan struct{})
	go func() { _ = c.Run(ctx, conn, conn, func() { close(up) }) }()
	select {
	case <-up:
	case <-time.After(wait):
		t.Fatal("the control session never answered")
	}
	return c, h
}

// ask sends one line of commands and waits for the answers.
func ask(t *testing.T, c *tmuxctl.Client, cmds ...tmuxctl.Cmd) []tmuxctl.Result {
	t.Helper()
	done := make(chan []tmuxctl.Result, 1)
	require.NoError(t, c.Send(func(r []tmuxctl.Result) { done <- r }, cmds...))
	select {
	case r := <-done:
		return r
	case <-time.After(wait):
		t.Fatalf("no answer to %v", cmds)
		return nil
	}
}

func TestAControlSessionKeepsProgramsTheWayTmuxDoes(t *testing.T) {
	srv, path := startServer(t)
	c, h := controlClient(t, path)

	r := ask(t, c, tmuxctl.Cmd{"display-message", "-p", "#{version}\t#{session_id}"})
	assert.Equal(t, []string{"gmux\t$0"}, r[0].Lines)

	r = ask(t, c,
		tmuxctl.Cmd{"set-option", "-t", "$0", "default-size", "70x15"},
		tmuxctl.Cmd{"new-window", "-d", "-t", "$0:", "-P", "-F", "#{window_id}\t#{pane_id}", "-c", tmuxctl.Literal(t.TempDir()),
			"-e", "COLORTERM=truecolor", "-e", "MARK=marked", "--", "sh", "-c", "stty -echo; echo up $MARK; exec cat"},
	)
	require.False(t, r[1].Err, r[1].Error())
	window, pane, ok := strings.Cut(r[1].Lines[0], "\t")
	require.True(t, ok)
	number, ok := tmuxctl.PaneID(pane)
	require.True(t, ok)
	require.Eventually(t, func() bool { return strings.Contains(h.of(number), "up marked") }, wait, tick,
		"the program's output never came as %%output")

	r = ask(t, c,
		tmuxctl.Cmd{"set-option", "-w", "-t", window, "@gmux", "me/key1"},
		tmuxctl.Cmd{"set-option", "-w", "-t", window, "remain-on-exit", "off"},
		tmuxctl.Cmd{"list-windows", "-t", "$0", "-F", "#{window_id}\t#{pane_id}\t#{@gmux}\t#{window_width}\t#{window_height}"},
	)
	assert.Equal(t, []string{window + "\t" + pane + "\tme/key1\t70\t15"}, r[2].Lines)

	for _, cmd := range tmuxctl.Keys(pane, []byte("typed \x01\r")) {
		ask(t, c, cmd)
	}
	require.Eventually(t, func() bool { return strings.Contains(h.of(number), "typed") }, wait, tick)

	r = ask(t, c, tmuxctl.Cmd{"list-panes", "-s", "-t", "$0", "-F", "#{pane_id}\t#{pane_current_command}\t#{pane_dead}"})
	require.Len(t, r[0].Lines, 1)
	assert.True(t, strings.HasPrefix(r[0].Lines[0], pane+"\t"), r[0].Lines[0])

	// A replay rebuilds the pane, and the output after it carries on from it.
	screen, err := tmuxctl.ParseReplay(ask(t, c, tmuxctl.Replay(pane)...))
	require.NoError(t, err)
	assert.Equal(t, [2]int{70, 15}, [2]int{screen.Cols, screen.Rows})
	got := vt.New(screen.Cols, screen.Rows, vt.Options{})
	_, err = got.Write(screen.Bytes)
	require.NoError(t, err)
	assert.Contains(t, got.String(), "up marked")
	assert.Contains(t, got.String(), "typed")

	// A program a user here can see, as a session of this server.
	assert.Len(t, srv.Mux().List(), 1)

	r = ask(t, c, tmuxctl.Cmd{"no-such-command"}, tmuxctl.Cmd{"display-message", "-p", "skipped"})
	assert.True(t, r[0].Err)
	assert.Contains(t, r[0].Error(), "unknown command")
	assert.True(t, r[1].Err, "a failed command ends its line")

	r = ask(t, c, tmuxctl.Cmd{"resize-window", "-t", window, "-x", "50", "-y", "10"})
	require.False(t, r[0].Err)
	r = ask(t, c, tmuxctl.Cmd{"kill-window", "-t", window})
	require.False(t, r[0].Err)
	require.Eventually(t, func() bool { return h.noted("window-close " + window) }, wait, tick)
	assert.True(t, srv.Mux().Empty())

	// The connection keeps the server: the next program starts on it.
	r = ask(t, c, tmuxctl.Cmd{"display-message", "-p", "still here"})
	assert.Equal(t, []string{"still here"}, r[0].Lines)
}

func TestAControlSessionCompressesWhatItSendsWhenAsked(t *testing.T) {
	_, path := startServer(t)
	c, h := controlClient(t, path)

	packed := make(chan bool, 1)
	require.NoError(t, c.Pack(func(ok bool) { packed <- ok }))
	require.True(t, <-packed)
	r := ask(t, c, tmuxctl.PackCmd())
	assert.True(t, r[0].Err, "a stream is compressed one time")

	r = ask(t, c,
		tmuxctl.Cmd{"set-option", "-t", "$0", "default-size", "70x15"},
		tmuxctl.Cmd{"new-window", "-d", "-t", "$0:", "-P", "-F", "#{pane_id}", "-c", tmuxctl.Literal(t.TempDir()),
			"--", "sh", "-c", `printf 'one\\two\nthree\n'; exec cat`},
	)
	require.False(t, r[1].Err, r[1].Error())
	pane := r[1].Lines[0]
	number, ok := tmuxctl.PaneID(pane)
	require.True(t, ok)
	// The first output can come as a replay, so the bytes between the words differ. The backslash and the line
	// breaks are still the bytes themselves.
	require.Eventually(t, func() bool {
		got := h.of(number)
		return strings.Contains(got, "one\\two") && strings.Contains(got, "three") && strings.Contains(got, "\r\n")
	}, wait, tick, "the output came changed: %q", h.of(number))

	screen, err := tmuxctl.ParseReplay(ask(t, c, tmuxctl.Replay(pane)...))
	require.NoError(t, err)
	got := vt.New(screen.Cols, screen.Rows, vt.Options{})
	_, err = got.Write(screen.Bytes)
	require.NoError(t, err)
	assert.Contains(t, got.String(), "one\\two")
	assert.Contains(t, got.String(), "three")

	r = ask(t, c, tmuxctl.Cmd{"display-message", "-p", "still here"})
	assert.Equal(t, []string{"still here"}, r[0].Lines)
}

func TestANewProgramsOutputComesAfterTheAnswerThatNamesItsPane(t *testing.T) {
	srv, path := startServer(t)
	c, h := controlClient(t, path)
	// The client learns a pane from the answer, and drops the output of a pane it does not know.
	for range 20 {
		type answer struct {
			pane   int
			before string
		}
		answered := make(chan answer, 1)
		require.NoError(t, c.Send(func(r []tmuxctl.Result) {
			number, _ := tmuxctl.PaneID(r[0].Lines[0])
			answered <- answer{number, h.of(number)}
		}, tmuxctl.Cmd{"new-window", "-d", "-t", "$0:", "-P", "-F", "#{pane_id}", "--", "sh", "-c", "echo early; read line"}))
		var got answer
		select {
		case got = <-answered:
		case <-time.After(wait):
			t.Fatal("no answer to new-window")
		}
		assert.Empty(t, got.before, "output came before the answer")
		require.Eventually(t, func() bool { return strings.Contains(h.of(got.pane), "early") }, wait, tick,
			"the output from before the answer never came")
		// The program ends, so the test holds one terminal at a time.
		for _, cmd := range tmuxctl.Keys("%"+strconv.Itoa(got.pane), []byte("\r")) {
			ask(t, c, cmd)
		}
		require.Eventually(t, srv.Mux().Empty, wait, tick)
	}
}

// A connection that a network dropped never says that it ends. Its client on this host would stay for good.
func TestAControlClientThatSendsNothingEnds(t *testing.T) {
	dir, err := os.MkdirTemp("", "gmux")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s.sock")
	const limit = 400 * time.Millisecond
	srv := New(Options{Socket: path, NoStats: true, NoPRs: true, Mux: mux.Config{Shell: "/bin/sh"}, ControlIdle: limit})
	require.NoError(t, srv.Listen())
	go srv.Serve()
	t.Cleanup(srv.Close)
	clients := func() int {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.controls)
	}

	// A client that asks, as a host with a connection does every second, stays.
	c, _ := controlClient(t, path)
	for asked := time.Now(); time.Since(asked) < 2*limit; time.Sleep(limit / 4) {
		ask(t, c, tmuxctl.Cmd{"display-message", "-p", "gmux"})
	}
	assert.Equal(t, 1, clients(), "a client that asks was ended")
	// It goes silent, and is gone with no word from it.
	require.Eventually(t, func() bool { return clients() == 0 }, wait, tick, "the silent client stayed")
}

func TestAControlSessionEndsWithTheServer(t *testing.T) {
	srv, path := startServer(t)
	_, h := controlClient(t, path)
	srv.Close()
	require.Eventually(t, func() bool { return h.noted("exit ") }, wait, tick)
}
