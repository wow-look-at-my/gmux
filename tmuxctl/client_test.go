package tmuxctl

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const wait = 10 * time.Second

// recorder keeps what a client reports.
type recorder struct {
	mu     sync.Mutex
	output map[int][]byte
	notes  []string
	onOut  func(pane int, data []byte)
}

func newRecorder() *recorder { return &recorder{output: map[int][]byte{}} }

func (r *recorder) Output(pane int, data []byte) {
	r.mu.Lock()
	r.output[pane] = append(r.output[pane], data...)
	hook := r.onOut
	r.mu.Unlock()
	if hook != nil {
		hook(pane, data)
	}
}

func (r *recorder) Notify(name, rest string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notes = append(r.notes, strings.TrimSpace(name+" "+rest))
}

func (r *recorder) out(pane int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.output[pane])
}

func (r *recorder) noted() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.notes...)
}

// scripted is a client talking to a test that plays tmux.
type scripted struct {
	client *Client
	rec    *recorder
	tmux   *io.PipeWriter // what tmux writes
	sent   *io.PipeReader // what the client writes
	done   chan error
	up     chan struct{}
}

func newScripted(t *testing.T) *scripted {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &scripted{rec: newRecorder(), tmux: inW, sent: outR, done: make(chan error, 1), up: make(chan struct{})}
	s.client = New(s.rec)
	var once sync.Once
	go func() {
		s.done <- s.client.Run(context.Background(), inR, outW, func() { once.Do(func() { close(s.up) }) })
	}()
	t.Cleanup(func() {
		inW.Close()
		outR.Close()
	})
	return s
}

func (s *scripted) say(t *testing.T, lines ...string) {
	_, err := io.WriteString(s.tmux, strings.Join(lines, "\n")+"\n")
	require.NoError(t, err)
}

// line reads one line the client sent.
func (s *scripted) line(t *testing.T) string {
	var b []byte
	one := make([]byte, 1)
	for {
		_, err := s.sent.Read(one)
		require.NoError(t, err)
		if one[0] == '\n' {
			return string(b)
		}
		b = append(b, one[0])
	}
}

func answers(t *testing.T, c *Client, cmds ...Cmd) chan []Result {
	ch := make(chan []Result, 1)
	require.NoError(t, c.Send(func(r []Result) { ch <- r }, cmds...))
	return ch
}

func got(t *testing.T, ch chan []Result) []Result {
	select {
	case r := <-ch:
		return r
	case <-time.After(wait):
		t.Fatal("no answer")
		return nil
	}
}

func TestAnswersMatchCommandsInOrder(t *testing.T) {
	s := newScripted(t)
	ch := answers(t, s.client, Cmd{"display-message", "-p", "a"}, Cmd{"list-panes"})
	assert.Equal(t, "display-message -p a ; list-panes", s.line(t))
	s.say(t,
		// The command tmux started with answers first, and is nobody's.
		"%begin 1 10 0", "%end 1 10 0",
		"%begin 1 11 1", "a", "%end 1 11 1",
		"%output %3 hi\\015\\012",
		"%begin 1 12 1", "%0 a line that looks like a notification", "%end 1 12 1",
	)
	r := got(t, ch)
	require.Len(t, r, 2)
	assert.Equal(t, []string{"a"}, r[0].Lines)
	assert.Equal(t, []string{"%0 a line that looks like a notification"}, r[1].Lines)
	assert.False(t, r[1].Err)
	assert.Equal(t, "hi\r\n", s.rec.out(3))
	select {
	case <-s.up:
	default:
		t.Fatal("the first answer did not call up")
	}
}

func TestAFailedCommandCarriesItsMessage(t *testing.T) {
	s := newScripted(t)
	ch := answers(t, s.client, Cmd{"kill-window", "-t", "@9"})
	s.line(t)
	s.say(t, "%begin 2 5 1", "can't find window: @9", "%error 2 5 1")
	r := got(t, ch)
	require.Len(t, r, 1)
	assert.True(t, r[0].Err)
	assert.Equal(t, "can't find window: @9", r[0].Error())
}

func TestAFailedCommandEndsItsLine(t *testing.T) {
	s := newScripted(t)
	ch := answers(t, s.client, Cmd{"kill-window", "-t", "@9"}, Cmd{"display-message", "-p", "b"})
	next := answers(t, s.client, Cmd{"display-message", "-p", "c"})
	s.line(t)
	s.line(t)
	s.say(t, "%begin 2 5 1", "can't find window: @9", "%error 2 5 1", "%begin 2 6 1", "c", "%end 2 6 1")
	r := got(t, ch)
	require.Len(t, r, 2)
	assert.True(t, r[0].Err)
	assert.Equal(t, skipped, r[1])
	assert.Equal(t, []string{"c"}, got(t, next)[0].Lines)
}

func TestAnEndWithAnotherGuardIsData(t *testing.T) {
	s := newScripted(t)
	ch := answers(t, s.client, Cmd{"capture-pane", "-p"})
	s.line(t)
	s.say(t, "%begin 3 7 1", "%end 3 8 1", "%end 3 7 1")
	assert.Equal(t, []string{"%end 3 8 1"}, got(t, ch)[0].Lines)
}

func TestNotificationsAndExtendedOutput(t *testing.T) {
	s := newScripted(t)
	s.say(t,
		"motd text from a login script",
		"%window-add @4",
		"%extended-output %5 12 : \\033[31mred\\134",
		"%extended-output %5 0 :",
		"%pause %5",
		"%exit",
	)
	select {
	case err := <-s.done:
		require.NoError(t, err)
	case <-time.After(wait):
		t.Fatal("the client did not end when tmux said it exits")
	}
	assert.Equal(t, "\x1b[31mred\\", s.rec.out(5))
	assert.Equal(t, []string{"window-add @4", "pause %5", "exit"}, s.rec.noted())
}

func TestAConnectionThatEndsFailsWhatWaits(t *testing.T) {
	s := newScripted(t)
	ch := answers(t, s.client, Cmd{"list-windows"}, Cmd{"list-panes"})
	s.line(t)
	s.tmux.Close()
	r := got(t, ch)
	require.Len(t, r, 2)
	assert.True(t, r[0].Err)
	assert.True(t, r[1].Err)
	later := answers(t, s.client, Cmd{"list-windows"})
	assert.True(t, got(t, later)[0].Err, "a command sent after the end fails at once")
}

func TestAnAnswerNobodyAskedForEndsTheConnection(t *testing.T) {
	s := newScripted(t)
	s.say(t, "%begin 1 1 1", "%end 1 1 1")
	select {
	case err := <-s.done:
		assert.Error(t, err)
	case <-time.After(wait):
		t.Fatal("the client kept reading")
	}
}

func TestATmuxThatEndsBeforeItAnswersGivesItsReason(t *testing.T) {
	for name, c := range map[string]struct {
		lines []string
		want  string
	}{
		"exit":    {[]string{"%exit server exited unexpectedly"}, "tmux exited: server exited unexpectedly"},
		"refused": {[]string{"%begin 1 1 0", "no sessions", "%error 1 1 0", "%exit"}, "tmux refused to start: no sessions"},
		"stray":   {[]string{"welcome", "", "this account is locked"}, "tmux did not start: this account is locked"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScripted(t)
			s.say(t, c.lines...)
			s.tmux.Close()
			select {
			case err := <-s.done:
				assert.EqualError(t, err, c.want)
			case <-time.After(wait):
				t.Fatal("the client kept reading")
			}
			select {
			case <-s.up:
				t.Fatal("the client called a tmux that never answered up")
			default:
			}
		})
	}
}

func TestTextBeforeTheFirstAnswerIsNoReasonOnceTmuxAnswered(t *testing.T) {
	s := newScripted(t)
	s.say(t, "welcome", "%begin 1 1 0", "%end 1 1 0", "%exit detached")
	select {
	case err := <-s.done:
		assert.NoError(t, err)
	case <-time.After(wait):
		t.Fatal("the client kept reading")
	}
	<-s.up
}

func TestMalformedLinesEndTheConnection(t *testing.T) {
	for _, line := range []string{"%begin 1 2", "%output nonsense", "%extended-output %1 0 no colon"} {
		s := newScripted(t)
		s.say(t, line)
		select {
		case err := <-s.done:
			assert.Error(t, err, line)
		case <-time.After(wait):
			t.Fatalf("the client accepted %q", line)
		}
	}
}

func TestQuote(t *testing.T) {
	for word, want := range map[string]string{
		"list-panes": "list-panes",
		"%3":         "%3",
		"%3:pause":   "'%3:pause'",
		"%":          "'%'",
		"%if":        "'%if'",
		"@3":         "@3",
		"$3":         "'$3'",
		"":           "''",
		"a b":        "'a b'",
		"it's":       `'it'"'"'s'`,
		"#{pane_id}": "'#{pane_id}'",
		"a;b":        "'a;b'",
		"~/x":        "'~/x'",
	} {
		quoted, err := Quote(word)
		require.NoError(t, err)
		assert.Equal(t, want, quoted, word)
	}
	_, err := Quote("two\nlines")
	assert.Error(t, err)
	assert.Error(t, New(newRecorder()).Send(nil, Cmd{"display-message", "a\rb"}))
}

func TestKeysSplitsTextFromOtherBytes(t *testing.T) {
	cmds := Keys("%2", []byte("ls -l\r\x1b[A\xc3\xa9"))
	assert.Equal(t, []Cmd{
		{"send-keys", "-t", "%2", "-l", "--", "ls -l"},
		{"send-keys", "-t", "%2", "-H", "0d", "1b"},
		{"send-keys", "-t", "%2", "-l", "--", "[A"},
		{"send-keys", "-t", "%2", "-H", "c3", "a9"},
	}, cmds)
	long := Keys("%2", []byte(strings.Repeat("x", keyChunk+1)))
	require.Len(t, long, 2)
	assert.Len(t, long[0][5], keyChunk)
}

func TestIDs(t *testing.T) {
	n, ok := PaneID("%12")
	assert.True(t, ok)
	assert.Equal(t, 12, n)
	_, ok = PaneID("@12")
	assert.False(t, ok)
	n, ok = WindowID("@4")
	assert.True(t, ok)
	assert.Equal(t, 4, n)
	n, ok = SessionID("$0")
	assert.True(t, ok)
	assert.Equal(t, 0, n)
	_, ok = SessionID("$")
	assert.False(t, ok)
}

func TestUnescape(t *testing.T) {
	assert.Equal(t, "a\x1bb\\c\\9", string(Unescape(nil, `a\033b\134c\9`)))
	assert.Equal(t, `\03`, string(Unescape(nil, `\03`)))
}
