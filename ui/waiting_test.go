package ui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// waiting is the panes of the queue, in its order.
func (r *rig) waiting() []*mux.Pane {
	panes := []*mux.Pane{}
	for _, w := range r.mux.Queue() {
		panes = append(panes, w.Pane)
	}
	return panes
}

func (r *rig) say(pane *mux.Pane, status mux.Status) {
	r.mux.Say(pane, mux.Report{Status: status})
	r.frame()
}

func TestTheBarsMarkThePanesThatWait(t *testing.T) {
	r := newRig(t, 100, 12)
	other := r.otherSession("other")
	theirs, mine := r.mux.ActivePane(other), r.mux.ActivePane(r.session)
	_, info := r.bars()
	assert.NotContains(t, info, "wait")

	r.say(theirs, mux.Working)
	assert.NotContains(t, r.groupRow(), "other …", "work in another session is nothing to act on")
	r.say(theirs, mux.Waiting)
	assert.Contains(t, r.groupRow(), "other !")
	_, info = r.bars()
	assert.Contains(t, info, "1 waits")
	r.say(theirs, mux.Asking)
	assert.Contains(t, r.groupRow(), "other ?")
	_, info = r.bars()
	assert.Contains(t, info, "? 1 waits", "the count says that a pane asks")
	tip, _ := r.tooltip(idWaits)
	assert.Contains(t, tip, "wait for you")

	// The tab of a window says what its programs do, and so does the tab of the window on screen.
	r.say(mine, mux.Working)
	windows, _ := r.bars()
	assert.Contains(t, windows, "…×")
	r.say(mine, mux.Waiting)
	windows, info = r.bars()
	assert.Contains(t, windows, "!×")
	assert.Contains(t, info, "2 wait")
	assert.Contains(t, r.groupRow(), "main !")
	r.mux.Snooze(mine, -1)
	windows, info = r.bars()
	assert.NotContains(t, windows, "!×", "a snoozed pane marks nothing")
	assert.Contains(t, info, "1 waits")
}

func TestTheKeysGoThroughTheQueue(t *testing.T) {
	r := newRig(t, 100, 12)
	a, b := r.otherSession("a"), r.otherSession("b")
	first, second := r.mux.ActivePane(a), r.mux.ActivePane(b)

	r.keys(prefixKey, "a")
	_, info := r.bars()
	assert.Contains(t, info, "no other pane waits")
	assert.Same(t, r.session, r.client.Session())

	r.say(first, mux.Waiting)
	r.say(second, mux.Waiting)
	r.keys(prefixKey, "a")
	require.Same(t, a, r.client.Session(), "the pane that has waited longest comes first, in whatever session it is")
	r.keys(prefixKey, "a")
	require.Same(t, b, r.client.Session())
	r.keys(prefixKey, "a")
	require.Same(t, a, r.client.Session(), "after the last pane of the queue comes the first")

	// Later: the pane goes to the back, and the client goes on.
	r.keys(prefixKey, "q")
	require.Same(t, b, r.client.Session())
	assert.Equal(t, []*mux.Pane{second, first}, r.waiting())

	// Done: the pane leaves the queue, and the client goes on.
	r.keys(prefixKey, "Q")
	require.Same(t, a, r.client.Session())
	assert.Equal(t, []*mux.Pane{first}, r.waiting())

	// Snooze: the pane is out of the queue, and the menu of the queue wakes it.
	r.keys(prefixKey, "e")
	assert.Equal(t, []string{"For 10 minutes", "For an hour", "Until I answer it"}, r.menuLabels())
	r.pick("For an hour")
	assert.Empty(t, r.waiting())
	require.Len(t, r.mux.Snoozed(), 1)
	r.keys(prefixKey, "W")
	assert.Contains(t, r.menuLabels(), "Wake a: sleep")
	r.pick("Wake a: sleep")
	assert.Equal(t, []*mux.Pane{first}, r.waiting())
}

func TestAnAnswerGoesOnToTheNextPaneThatWaits(t *testing.T) {
	r := newRig(t, 100, 12)
	other := r.otherSession("other")
	mine, theirs := r.mux.ActivePane(r.session), r.mux.ActivePane(other)
	status := func(pane *mux.Pane) mux.Status {
		now, _ := pane.Status()
		return now
	}

	r.say(mine, mux.Waiting)
	r.say(theirs, mux.Asking)
	r.keys("enter")
	assert.Equal(t, mux.Working, status(mine), "the key that sends a line answers a pane that waits")
	assert.Same(t, r.session, r.client.Session(), "a client stays after an answer, until it is told to go on")

	r.say(mine, mux.Waiting)
	r.keys(prefixKey, "A")
	assert.Contains(t, r.groupRow(), "»", "the group row says that the client goes on")
	r.keys("x")
	assert.Equal(t, mux.Waiting, status(mine), "a letter answers nothing")
	r.keys("enter")
	require.Same(t, other, r.client.Session())

	// A key that picks a choice answers a pane that asks.
	r.say(mine, mux.Asking)
	r.keys("y")
	assert.Equal(t, mux.Working, status(theirs))
	require.Same(t, r.session, r.client.Session())

	r.clickOn(idAutoNext)
	assert.NotContains(t, r.groupRow(), "»")
	r.keys("3")
	assert.Equal(t, mux.Working, status(mine))
	assert.Same(t, r.session, r.client.Session())
}

func TestTheWaitingMenuListsTheQueue(t *testing.T) {
	r := newRig(t, 100, 20)
	other := r.otherSession("other")
	theirs := r.mux.ActivePane(other)
	r.mux.Say(theirs, mux.Report{Status: mux.Asking, Note: "Run make?"})
	r.frame()

	r.clickOn(idWaits)
	line := "? other: sleep  now  Run make?"
	assert.Equal(t, []string{line, "Go to the next", "This pane", "Go to the next after an answer"}, r.menuLabels())
	r.pick(line)
	require.Same(t, other, r.client.Session())

	r.keys(prefixKey, "W")
	r.pick("This pane")
	assert.Equal(t, []string{"Later: to the back of the list", "Done: take it off the list", "Snooze"}, r.menuLabels())
	r.pick("Done: take it off the list")
	assert.Empty(t, r.waiting())

	r.keys(prefixKey, "W")
	assert.Equal(t, []string{"This pane", "Go to the next after an answer"}, r.menuLabels())
	r.pick("This pane")
	r.pick("Add it to the list")
	assert.Equal(t, []*mux.Pane{theirs}, r.waiting())

	r.keys(prefixKey, "W")
	r.pick("Go to the next after an answer")
	r.keys(prefixKey, "W")
	assert.Contains(t, r.menuLabels(), "Stay after an answer")
}
