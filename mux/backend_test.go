package mux

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// fake is a backend whose program the test plays.
type fake struct {
	mu      sync.Mutex
	written []byte
	// writes is each write as the pane made it.
	writes  [][]byte
	sizes   [][2]int
	closed  bool
	answers bool
	done    chan struct{}
}

func newFake(answers bool) *fake { return &fake{answers: answers, done: make(chan struct{})} }

func (f *fake) Write(b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.written = append(f.written, b...)
	f.writes = append(f.writes, append([]byte(nil), b...))
	return nil
}

func (f *fake) Resize(cols, rows int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sizes = append(f.sizes, [2]int{cols, rows})
}

func (f *fake) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
}

func (f *fake) Release()              { f.Close() }
func (f *fake) Done() <-chan struct{} { return f.done }
func (f *fake) Exit() (int, string)   { return 0, "" }
func (f *fake) Process() Process      { return Process{Name: "fake"} }
func (f *fake) Host() string          { return "box" }
func (f *fake) Key() string           { return "key" }
func (f *fake) Answers() bool         { return f.answers }
func (f *fake) input() string         { f.mu.Lock(); defer f.mu.Unlock(); return string(f.written) }
func (f *fake) lastSize() (int, int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sizes) == 0 {
		return 0, 0, false
	}
	last := f.sizes[len(f.sizes)-1]
	return last[0], last[1], true
}

// fakePane splits the session's active pane and runs a pane on b in the new half.
func fakePane(m *Mux, s *Session, b Backend) *Pane {
	m.mu.Lock()
	w := s.window()
	p := m.newPane(w, 20, 5, "", "fake")
	p.mu.Lock()
	p.attach(b)
	p.mu.Unlock()
	id := layout.ID(p.ID)
	w.tree.Split(w.active, layout.Columns, id, false)
	w.panes[id] = p
	w.active, w.previous = id, w.active
	p.visible.Store(true)
	w.arrange()
	m.mu.Unlock()
	p.run()
	return p
}

// events collects the events of a multiplexer.
func events(t *testing.T, m *Mux) func(EventKind) bool {
	var mu sync.Mutex
	seen := set.New[EventKind]()
	stop := m.Watch(func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		seen.Add(e.Kind)
	})
	t.Cleanup(stop)
	return func(kind EventKind) bool {
		mu.Lock()
		defer mu.Unlock()
		had := seen.Contains(kind)
		seen.Remove(kind)
		return had
	}
}

func TestOutputOfABackendReachesTheScreen(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	b := newFake(false)
	p := fakePane(m, s, b)
	saw := events(t, m)
	p.Output([]byte("hello from far away"))
	assert.Contains(t, p.Capture(), "hello from far away")
	assert.True(t, saw(Dirty), "a visible pane asks for a frame")
	cols, rows, ok := b.lastSize()
	require.True(t, ok, "the backend hears the pane's size")
	assert.Equal(t, [2]int{p.cols, p.rows}, [2]int{cols, rows})
}

func TestReplaceSwapsTheScreen(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	p := fakePane(m, s, newFake(false))
	p.Output([]byte("\x1b[?2004h\x1b]4;3;#00ff00\x07old text"))
	for range 40 {
		p.Output([]byte("line\r\n"))
	}
	require.True(t, p.Scroll(30))
	saw := events(t, m)

	p.Replace(Snapshot{Cols: 7, Rows: 3, Bytes: []byte("new text\r\nmore")})
	text := p.Capture()
	assert.NotContains(t, text, "old text")
	assert.Contains(t, text, "new text")
	p.mu.Lock()
	cols, rows := p.screen.Size()
	offset, history := p.offset, p.screen.HistoryLen()
	green := p.screen.Shown(vt.Indexed(3), false)
	p.mu.Unlock()
	assert.Equal(t, vt.RGB(0, 0xff, 0), green, "the colours the program set carry over: no capture holds them")
	assert.Equal(t, [2]int{p.cols, p.rows}, [2]int{cols, rows}, "the screen takes the pane's size")
	assert.LessOrEqual(t, offset, history, "the view stays inside the history")
	assert.True(t, p.Modes().BracketedPaste, "bracketed paste carries over")
	assert.True(t, saw(Changed))
}

func TestOnlyABackendThatAnswersGetsTheScreensReplies(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	quiet := newFake(false)
	p := fakePane(m, s, quiet)
	p.Output([]byte("\x1b[c"))
	answering := newFake(true)
	q := fakePane(m, s, answering)
	q.Output([]byte("\x1b[c"))
	require.Eventually(t, func() bool { return strings.Contains(answering.input(), "\x1b[?") }, wait, 5*time.Millisecond)
	assert.Empty(t, quiet.input(), "the remote side answers for itself")
}

func TestLinkIsPartOfTheFrame(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	p := fakePane(m, s, newFake(false))
	saw := events(t, m)
	since := time.Now()
	p.Link(LinkInfo{Host: "box", State: LinkStale, Since: since, Message: "Connection refused"})
	var got LinkInfo
	p.Draw(func(f Frame) { got = f.Link })
	assert.Equal(t, LinkInfo{Host: "box", State: LinkStale, Since: since, Message: "Connection refused"}, got)
	assert.True(t, saw(Changed))
}

func TestABackendThatEndsTakesItsPaneAway(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	b := newFake(false)
	p := fakePane(m, s, b)
	require.Equal(t, p, m.ActivePane(s))
	close(b.done)
	require.Eventually(t, func() bool { return m.ActivePane(s) != p }, wait, 5*time.Millisecond)
	info, ok := m.Info(s)
	require.True(t, ok)
	assert.Equal(t, 1, info.Windows[0].Panes)
}

func TestClosingAPaneClosesItsBackend(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	b := newFake(false)
	fakePane(m, s, b)
	m.KillPane(s)
	b.mu.Lock()
	defer b.mu.Unlock()
	assert.True(t, b.closed)
}

func TestTheViewCarriesTheGutter(t *testing.T) {
	m := New(Config{Shell: "/bin/sh", Scrollback: 100, Gutter: 1})
	t.Cleanup(m.Close)
	s := newSession(t, m, SessionOptions{})
	assert.Equal(t, 1, m.View(s).Gutter)
}
