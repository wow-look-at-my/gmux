package mux

import (
	"encoding/base64"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clock is a time that a test moves, read from any goroutine.
type clock struct{ at atomic.Int64 }

func (c *clock) now() time.Time       { return time.Unix(0, c.at.Load()) }
func (c *clock) pass(d time.Duration) { c.at.Add(int64(d)) }

// newClockedMux is a multiplexer that reads the time from a clock of the test.
func newClockedMux(t *testing.T) (*Mux, *clock) {
	t.Helper()
	c := &clock{}
	c.at.Store(time.Date(2026, 3, 4, 15, 0, 0, 0, time.UTC).UnixNano())
	m := New(Config{Shell: "/bin/sh", Scrollback: 100})
	m.now = c.now
	t.Cleanup(m.Close)
	return m, c
}

// quiet is a program that draws nothing by itself.
var quiet = Spawn{Command: []string{"cat"}}

// runsQuiet waits until each pane's terminal has the quiet program in the
// foreground. A status names the program that said it.
func runsQuiet(t *testing.T, panes ...*Pane) {
	t.Helper()
	for _, p := range panes {
		require.Eventually(t, func() bool { return p.backend.Process().Name == "cat" }, wait, 10*time.Millisecond,
			"pane %d never ran cat", p.ID)
	}
}

// queued is the panes of the queue, in its order.
func queued(m *Mux) []*Pane {
	panes := []*Pane{}
	for _, w := range m.Queue() {
		panes = append(panes, w.Pane)
	}
	return panes
}

func statusOf(p *Pane) Status {
	status, _ := p.Status()
	return status
}

func TestThePanesThatWaitAreAQueue(t *testing.T) {
	m, clock := newClockedMux(t)
	a := newSession(t, m, SessionOptions{Name: "a", Spawn: quiet})
	b := newSession(t, m, SessionOptions{Name: "b", Spawn: quiet})
	require.NoError(t, m.NewWindow(b, quiet))
	first, second := m.ActivePane(a), m.ActivePane(b)
	runsQuiet(t, first, second)
	assert.Empty(t, m.Queue())

	m.Say(first, Report{Status: Working})
	assert.Empty(t, m.Queue(), "a program that works waits for nobody")
	m.Say(first, Report{Status: Waiting, Note: "all\x1bdone\n"})
	clock.pass(time.Minute)
	m.Say(second, Report{Status: Waiting})
	require.Equal(t, []*Pane{first, second}, queued(m), "the pane that has waited longest is at the front")
	front := m.Queue()[0]
	assert.Equal(t, "a", front.In)
	assert.Same(t, a, front.Session)
	assert.Equal(t, "all done", front.Note, "a note is one line of plain text")
	assert.Equal(t, "cat", front.Command)

	clock.pass(time.Minute)
	m.Say(second, Report{Status: Asking})
	assert.Equal(t, []*Pane{second, first}, queued(m), "a pane that asks comes before a pane that waits")
	info, _ := m.Info(b)
	assert.Equal(t, Idle, info.Windows[0].Status)
	assert.Equal(t, Asking, info.Windows[1].Status, "a window has the most urgent status of its panes")
	assert.Equal(t, Asking, m.View(b).Panes[0].Tabs[0].Status)

	// Later: a pane goes to the back.
	m.Say(second, Report{Status: Waiting})
	require.Equal(t, []*Pane{first, second}, queued(m))
	clock.pass(time.Minute)
	m.Skip(first)
	assert.Equal(t, []*Pane{second, first}, queued(m))

	// A snoozed pane is out of the queue until its time, and its window says nothing of it.
	m.Snooze(second, 10*time.Minute)
	assert.Equal(t, []*Pane{first}, queued(m))
	require.Len(t, m.Snoozed(), 1)
	assert.Same(t, second, m.Snoozed()[0].Pane)
	info, _ = m.Info(b)
	assert.Equal(t, Idle, info.Windows[1].Status)
	clock.pass(11 * time.Minute)
	m.Refresh()
	assert.Equal(t, []*Pane{second, first}, queued(m), "a pane comes back at its place")
	m.Snooze(first, -1)
	clock.pass(24 * time.Hour)
	m.Refresh()
	assert.Equal(t, []*Pane{second}, queued(m), "a pane snoozed with no time stays out")
	m.Snooze(first, 0)
	assert.Equal(t, []*Pane{second, first}, queued(m))

	m.Dismiss(second)
	assert.Equal(t, []*Pane{first}, queued(m))
	assert.Equal(t, Idle, statusOf(second))

	// A report that was made earlier and comes later is dropped.
	m.Say(first, Report{Status: Working, Stamp: 20})
	m.Say(first, Report{Status: Waiting, Stamp: 10})
	assert.Equal(t, Working, statusOf(first))
	m.Say(first, Report{Status: Waiting})
	assert.Equal(t, Waiting, statusOf(first), "a report with no time on it is the newest")
}

func TestAnAnswerTakesAPaneOutOfTheQueueAndAQuietProgramComesBack(t *testing.T) {
	m, clock := newClockedMux(t)
	s := newSession(t, m, SessionOptions{Spawn: quiet})
	pane := m.ActivePane(s)
	runsQuiet(t, pane)
	assert.False(t, m.Answered(pane), "a pane that does not wait has nothing to answer")

	m.Say(pane, Report{Status: Asking})
	m.Snooze(pane, -1)
	require.True(t, m.Answered(pane))
	assert.Equal(t, Working, statusOf(pane))
	assert.Empty(t, m.Snoozed(), "an answer ends a snooze")
	clock.pass(answerGrace - time.Second)
	m.Refresh()
	assert.Equal(t, Working, statusOf(pane))
	clock.pass(2 * time.Second)
	m.Refresh()
	assert.Equal(t, Asking, statusOf(pane), "a program that never said it went on still asks")

	// The program says that it works, and the limit of a quiet program runs. A program that draws is not quiet.
	require.True(t, m.Answered(pane))
	m.Say(pane, Report{Status: Working})
	clock.pass(quietLimit - time.Second)
	pane.Output([]byte("x"))
	m.Refresh()
	clock.pass(quietLimit - time.Second)
	m.Refresh()
	assert.Equal(t, Working, statusOf(pane))
	clock.pass(2 * time.Second)
	m.Refresh()
	assert.Equal(t, Waiting, statusOf(pane), "a program that went quiet waits, though it never said it stopped")

	m.Say(pane, Report{Status: Working, Hold: true})
	clock.pass(time.Hour)
	m.Refresh()
	assert.Equal(t, Working, statusOf(pane), "a step the program said can take long has no limit")

	// Another program has the terminal: the one that reported is gone, and so is what it said.
	assert.True(t, pane.settle(clock.now(), "sh"))
	assert.Equal(t, Idle, statusOf(pane))
}

func TestAProgramSaysItsStatusThroughItsTerminal(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	pane := m.ActivePane(s)
	becomes := func(want Status, msg string) {
		t.Helper()
		require.Eventually(t, func() bool { return statusOf(pane) == want }, wait, 5*time.Millisecond, msg)
	}
	typeLine(m, s, `printf '\033]7501;state=working\033\\'`)
	becomes(Working, "the program says it works")
	typeLine(m, s, `printf '\033]7501;state=blocked:kind=permission:msg=`+
		base64.StdEncoding.EncodeToString([]byte("Run make?"))+`\033\\'`)
	becomes(Asking, "a blocked program asks")
	_, note := pane.Status()
	assert.Equal(t, "Run make?", note)
	typeLine(m, s, `printf '\033]7501;state=done\033\\'`)
	becomes(Waiting, "a program that is done waits for its user")
	typeLine(m, s, `printf '\033]7501;state=clear\033\\'`)
	becomes(Idle, "a cleared record says nothing")

	// A program that reports only its progress works while it reports any.
	typeLine(m, s, `printf '\033]9;4;3\007'`)
	becomes(Working, "progress is work")
	assert.Empty(t, m.Queue())
	typeLine(m, s, `printf '\033]9;4;0\007'`)
	becomes(Idle, "no progress is no work")
	require.Eventually(t, func() bool { return len(m.Queue()) == 1 }, wait, 5*time.Millisecond)
	assert.Equal(t, Idle, m.Queue()[0].Status, "a pane that only rang has no status")

	// A client comes, and sees the pane.
	m.Attach(s, 1, 80, 24)
	assert.Empty(t, m.Queue())
	typeLine(m, s, `printf '\a'; echo rang`)
	shows(t, m, s, "rang")
	assert.Empty(t, m.Queue(), "a bell in a pane a client looks at marks nothing")

	// What the program said outlives the server, in the pane written out for the next one.
	m.Say(pane, Report{Status: Waiting, Note: "review"})
	var saved SavedPane
	pane.saveStatus(&saved)
	assert.Equal(t, SavedPane{Status: "waiting", Note: "review"}, saved)
	other := m.ActivePane(newSession(t, m, SessionOptions{Name: "next", Spawn: quiet}))
	other.restoreStatus(saved, time.Now())
	status, note := other.Status()
	assert.Equal(t, Waiting, status)
	assert.Equal(t, "review", note)
}

func TestRevealBringsAPaneOnScreenInItsSession(t *testing.T) {
	m := newMux(t)
	newSession(t, m, SessionOptions{Name: "a", Spawn: quiet})
	b := newSession(t, m, SessionOptions{Name: "b", Spawn: quiet})
	pane := m.ActivePane(b)
	require.NoError(t, m.NewTab(b, pane, quiet))
	require.NoError(t, m.NewWindow(b, quiet))
	require.NotSame(t, pane, m.ActivePane(b))
	found, in, err := m.FindPane("%" + strconv.Itoa(pane.ID))
	require.NoError(t, err)
	assert.Same(t, pane, found)
	assert.Same(t, b, in)

	assert.Same(t, b, m.Reveal(pane), "the session that holds the pane")
	assert.Same(t, pane, m.ActivePane(b), "the pane's window shows, with its tab in front, and the pane has the focus")
	info, _ := m.Info(b)
	assert.True(t, info.Windows[0].Active)

	m.KillSession(b)
	assert.Nil(t, m.Reveal(pane))
	_, _, err = m.FindPane("%" + strconv.Itoa(pane.ID))
	assert.Error(t, err)
}
