package server

import (
	"context"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// pipe is what a connection read for one channel, until the channel's client reads it.
type pipe struct {
	mu     sync.Mutex
	more   *sync.Cond
	buf    []byte
	closed bool
}

func newPipe() *pipe {
	p := &pipe{}
	p.more = sync.NewCond(&p.mu)
	return p
}

func (p *pipe) put(data string) {
	p.mu.Lock()
	p.buf = append(p.buf, data...)
	p.mu.Unlock()
	p.more.Signal()
}

func (p *pipe) Read(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.buf) == 0 {
		if p.closed {
			return 0, io.EOF
		}
		p.more.Wait()
	}
	n := copy(b, p.buf)
	p.buf = p.buf[n:]
	return n, nil
}

func (p *pipe) close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.more.Broadcast()
}

// carried is a connection's notifier that gives each channel what the connection read for it.
type carried struct {
	*heard
	mu    sync.Mutex
	pipes map[int]*pipe
}

func (c *carried) Notify(name, rest string) {
	if name != tmuxctl.ChannelNote {
		c.heard.Notify(name, rest)
		return
	}
	id, data, ok := tmuxctl.ParseChannel(rest)
	c.mu.Lock()
	p := c.pipes[id]
	c.mu.Unlock()
	if ok && p != nil {
		p.put(data)
	}
}

// lines sends the command lines of a channel's client through the connection.
type lines struct {
	c  *tmuxctl.Client
	id int
}

func (l lines) Write(b []byte) (int, error) {
	l.c.Raw(tmuxctl.ChannelLines(l.id, b))
	return len(b), nil
}

// counted counts the bytes a connection read from its host.
type counted struct {
	r io.Reader
	n atomic.Int64
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n.Add(int64(n))
	return n, err
}

// carrier is a keeper's control session with a test server, which compresses, and the channels it carries.
type carrier struct {
	t    *testing.T
	c    *tmuxctl.Client
	note *carried
	wire *counted
}

func newCarrier(t *testing.T, path string) *carrier {
	conn, err := Dial(path)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	require.NoError(t, WriteMessage(conn, Request{Op: OpControl}))
	k := &carrier{t: t, note: &carried{heard: &heard{output: map[int][]byte{}}, pipes: map[int]*pipe{}}, wire: &counted{r: conn}}
	k.c = tmuxctl.New(k.note)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	up := make(chan struct{})
	go func() { _ = k.c.Run(ctx, k.wire, conn, func() { close(up) }) }()
	select {
	case <-up:
	case <-time.After(wait):
		t.Fatal("the control session never answered")
	}
	return k
}

// open asks for a channel that shows a session, and returns the answer and the channel's client.
func (k *carrier) open(id int, session string) (tmuxctl.Result, *tmuxctl.Client, *heard) {
	k.t.Helper()
	p := newPipe()
	k.note.mu.Lock()
	k.note.pipes[id] = p
	k.note.mu.Unlock()
	k.t.Cleanup(p.close)
	r := ask(k.t, k.c, tmuxctl.OpenChannel(id, session))
	if r[0].Err {
		return r[0], nil, nil
	}
	h := &heard{output: map[int][]byte{}}
	c := tmuxctl.NewChannel(h)
	ctx, cancel := context.WithCancel(context.Background())
	k.t.Cleanup(cancel)
	up := make(chan struct{})
	go func() { _ = c.Run(ctx, p, lines{c: k.c, id: id}, func() { close(up) }) }()
	select {
	case <-up:
	case <-time.After(wait):
		k.t.Fatalf("the channel of %s never answered", session)
	}
	return r[0], c, h
}

// paneOf is the pane of the session a channel shows.
func paneOf(t *testing.T, c *tmuxctl.Client) (string, int) {
	t.Helper()
	r := ask(t, c, tmuxctl.Cmd{"list-panes", "-s", "-F", "#{pane_id}\t#{pane_active}\t#{window_id}"})
	require.Len(t, r[0].Lines, 1)
	pane, _, _ := strings.Cut(r[0].Lines[0], "\t")
	number, ok := tmuxctl.PaneID(pane)
	require.True(t, ok)
	return pane, number
}

func TestOneConnectionCarriesAControlSessionForEachSessionItShows(t *testing.T) {
	srv, path := startServer(t)
	for _, name := range []string{"one", "two"} {
		_, err := Ask(path, Request{Op: OpNew, Name: name, Env: env(), Cols: 80, Rows: 20,
			Command: []string{"sh", "-c", "stty -echo; echo in-" + name + "; exec cat"}})
		require.NoError(t, err)
	}
	k := newCarrier(t, path)

	refused, _, _ := k.open(1, "one")
	require.True(t, refused.Err, "a channel goes into the compressed stream, so the stream is compressed first")
	packed := make(chan bool, 1)
	require.NoError(t, k.c.Pack(func(ok bool) { packed <- ok }))
	require.True(t, <-packed)

	missing, _, _ := k.open(1, "nowhere")
	require.True(t, missing.Err)
	assert.Contains(t, missing.Error(), "nowhere", "a session that is not there fails with its reason")

	_, one, heardOne := k.open(1, "one")
	require.NotNil(t, one)
	_, two, heardTwo := k.open(2, "two")
	require.NotNil(t, two)
	again, _, _ := k.open(2, "one")
	assert.True(t, again.Err, "a channel that is open is not opened again")
	srv.mu.Lock()
	clients := len(srv.controls)
	srv.mu.Unlock()
	assert.Equal(t, 1, clients, "both sessions show over the one connection")

	// Each channel is a control session of its own session.
	first, _ := srv.Mux().Find("one")
	second, _ := srv.Mux().Find("two")
	r := ask(t, one, tmuxctl.Cmd{"display-message", "-p", "#{version}\t#{session_id}"})
	assert.Equal(t, "gmux\t$"+strconv.Itoa(first.ID), r[0].Lines[0])
	r = ask(t, two, tmuxctl.Cmd{"display-message", "-p", "#{version}\t#{session_id}"})
	assert.Equal(t, "gmux\t$"+strconv.Itoa(second.ID), r[0].Lines[0])

	// Keys go to the session of the channel they came on, and its output comes back on that channel alone.
	paneOne, numberOne := paneOf(t, one)
	paneTwo, numberTwo := paneOf(t, two)
	for _, cmd := range tmuxctl.Keys(paneOne, []byte("typed-in-one\r")) {
		ask(t, one, cmd)
	}
	for _, cmd := range tmuxctl.Keys(paneTwo, []byte("typed-in-two\r")) {
		ask(t, two, cmd)
	}
	require.Eventually(t, func() bool { return strings.Contains(heardOne.of(numberOne), "typed-in-one") }, wait, tick)
	require.Eventually(t, func() bool { return strings.Contains(heardTwo.of(numberTwo), "typed-in-two") }, wait, tick)
	assert.NotContains(t, heardOne.of(numberOne), "typed-in-two")
	assert.NotContains(t, heardTwo.of(numberTwo), "typed-in-one")
	assert.Empty(t, k.note.of(numberOne), "the connection's own session got the output of a channel")

	// A channel that closes leaves the other, and the connection, as they were.
	r = ask(t, k.c, tmuxctl.CloseChannel(1))
	require.False(t, r[0].Err, r[0].Error())
	require.Eventually(t, func() bool { return heardOne.noted("exit ") }, wait, tick, "the closed channel never said it is done")
	r = ask(t, two, tmuxctl.Cmd{"display-message", "-p", "#{version}"})
	assert.Equal(t, "gmux", r[0].Lines[0])

	// A channel ends with its session, and says so the way a connection of its own does.
	srv.Mux().KillSession(second)
	require.Eventually(t, func() bool { return heardTwo.noted("exit ") }, wait, tick)
	r = ask(t, k.c, tmuxctl.Cmd{"display-message", "-p", "#{version}"})
	assert.Equal(t, "gmux", r[0].Lines[0], "the connection outlives its channels")
}

	return strings.TrimSpace(strings.Join([]string{"", string(rune('0' + n%10))}, "")) }

// The sessions of a host share one compressed stream. What one of them wrote is in the window the next one points at.
func TestTheChannelsOfAConnectionShareOneWindow(t *testing.T) {
	_, path := startServer(t)
	// Bytes that do not compress by themselves: a second copy can only be small through the first.
	noise := make([]byte, 6000)
	state := uint32(7)
	for i := range noise {
		state = state*1664525 + 1013904223
		noise[i] = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ+/"[state>>26]
	}
	for _, name := range []string{"one", "two"} {
		_, err := Ask(path, Request{Op: OpNew, Name: name, Env: env(), Cols: 100, Rows: 20, Command: []string{"sh", "-c", "stty -echo; exec cat"}})
		require.NoError(t, err)
	}
	k := newCarrier(t, path)
	packed := make(chan bool, 1)
	require.NoError(t, k.c.Pack(func(ok bool) { packed <- ok }))
	require.True(t, <-packed)
	_, one, heardOne := k.open(1, "one")
	_, two, heardTwo := k.open(2, "two")
	paneOne, numberOne := paneOf(t, one)
	paneTwo, numberTwo := paneOf(t, two)
	mark := string(noise[len(noise)-40:])

	// The echo of each key block is the pane's output, so the pane writes the noise back.
	send := func(c *tmuxctl.Client, pane string) {
		for at := 0; at < len(noise); at += 500 {
			for _, cmd := range tmuxctl.Keys(pane, append(append([]byte(nil), noise[at:at+500]...), '\r')) {
				ask(t, c, cmd)
			}
		}
	}
	before := k.wire.n.Load()
	send(one, paneOne)
	require.Eventually(t, func() bool { return strings.Contains(strings.ReplaceAll(heardOne.of(numberOne), "\r\n", ""), mark) }, wait, tick)
	first := k.wire.n.Load() - before
	before = k.wire.n.Load()
	send(two, paneTwo)
	require.Eventually(t, func() bool { return strings.Contains(strings.ReplaceAll(heardTwo.of(numberTwo), "\r\n", ""), mark) }, wait, tick)
	second := k.wire.n.Load() - before
	assert.Greater(t, first, int64(len(noise))/2, "the first copy has nothing to point at")
	assert.Less(t, second, first/2, "the copy of the second session points at the bytes of the first")
}
