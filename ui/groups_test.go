package ui

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml/input"
)

// otherSession starts a session with a name and a window of a program that prints nothing.
func (r *rig) otherSession(name string) *mux.Session {
	r.t.Helper()
	s, err := r.mux.NewSession(mux.SessionOptions{Name: name, Spawn: mux.Spawn{Command: []string{"sleep", "600"}}})
	require.NoError(r.t, err)
	r.frame()
	return s
}

// groupID is the id of the cell of a session on the group row, for a session that is not on screen.
func groupID(s *mux.Session) string { return groupPrefix + strconv.Itoa(s.ID) }

func TestTheGroupRowHasACellForEachSession(t *testing.T) {
	r := newRig(t, 100, 12)
	other := r.otherSession("other")
	groups := r.groupRow()
	assert.Contains(t, groups, " main ")
	assert.Contains(t, groups, " other ")
	assert.True(t, r.onScreen(idSession), "the session on screen has the session cell")
	assert.True(t, r.onScreen(groupID(other)))
	windows, _ := r.bars()
	assert.NotContains(t, windows, "main", "the window row names no session")
	assert.NotContains(t, windows, "other")

	// A click on the cell of another session shows it, and the cells change places.
	r.clickOn(groupID(other))
	assert.Same(t, other, r.client.Session())
	assert.True(t, r.onScreen(groupID(r.session)), "the session that was on screen has a cell of its own")
	assert.False(t, r.onScreen(groupID(other)), "the session on screen has the session cell, not a group cell")
	assert.Contains(t, r.groupRow(), " main ")
}

func TestThePlusOnTheGroupRowMakesASession(t *testing.T) {
	r := newRig(t, 100, 12)
	r.clickOn(idNewGroup)
	require.Len(t, r.mux.List(), 2, "the cell made a session")
	made := r.client.Session()
	assert.NotSame(t, r.session, made, "the new session is on screen")
	assert.True(t, r.onScreen(groupID(r.session)))
}

func TestTheWindowRowShowsOnlyTheWindowsOfTheSessionOnScreen(t *testing.T) {
	r := newRig(t, 100, 12)
	r.withQuietWindows("logs")
	other := r.otherSession("other")
	require.NoError(t, r.mux.NewWindow(other, mux.Spawn{Command: []string{"sleep", "600"}}))
	r.mux.RenameWindow(other, 1, "far")
	windows, _ := r.bars()
	assert.Contains(t, windows, "1:sh")
	assert.Contains(t, windows, "2:logs")
	assert.NotContains(t, windows, "far", "a window of another session has no tab here")
	assert.NotContains(t, windows, "3:")

	r.clickOn(groupID(other))
	windows, _ = r.bars()
	assert.Contains(t, windows, "2:far")
	assert.NotContains(t, windows, "logs")

	// Next and previous window stay in the session on screen.
	r.mux.SelectWindow(other, 1)
	r.keys("ctrl+b", "n")
	assert.Same(t, other, r.client.Session())
	info, _ := r.mux.Info(other)
	assert.True(t, info.Windows[0].Active, "a step past the last window comes round to the first of the session")
}

func TestTheWheelOverTheGroupRowTurnsTheSessions(t *testing.T) {
	r := newRig(t, 100, 12)
	other := r.otherSession("other")
	x, y := r.at(idSession)
	r.mouse(input.Wheel, input.WheelDown, x, y)
	assert.Same(t, other, r.client.Session())
	r.mouse(input.Wheel, input.WheelDown, x, y)
	assert.Same(t, r.session, r.client.Session(), "the wheel goes round the ends")
	r.mouse(input.Wheel, input.WheelUp, x, y)
	assert.Same(t, other, r.client.Session())
}

func TestAWindowsTabDroppedOnAPaneNestsInIt(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	first := r.mux.ActivePane(r.session)
	r.withQuietWindows("logs")
	require.NoError(t, r.mux.NewWindow(r.session, mux.Spawn{Command: []string{"sleep", "600"}}))
	r.mux.SelectWindow(r.session, 0)
	r.frame()

	// Let go in the middle of the pane, the window becomes a tab of the pane.
	x, y := r.at(tabPrefix + "1")
	r.dragTo(x, y, 40, 12)
	_, tabs := r.placed()
	require.Len(t, tabs, 1)
	assert.Same(t, first, tabs[0][0])
	assert.Len(t, tabs[0], 2)
	assert.True(t, r.onScreen(tabID(first)), "the pane now has a row of tabs")
	assert.True(t, r.onScreen(tabID(tabs[0][1])))
	assert.Equal(t, 20, first.Info().Rows)
	info, _ := r.mux.Info(r.session)
	assert.Len(t, info.Windows, 2, "the window of the moved pane ended")

	// Let go on the right quarter of a pane, the window takes the right half.
	r.now = r.now.Add(time.Hour)
	x, y = r.at(tabPrefix + "1")
	r.dragTo(x, y, 75, 12)
	view := r.mux.View(r.session)
	require.Len(t, view.Panes, 2)
	assert.Equal(t, 41, view.Panes[1].Rect.X)
	info, _ = r.mux.Info(r.session)
	assert.Len(t, info.Windows, 1)
}

func TestAWindowsTabDroppedOnASessionMovesTheWindow(t *testing.T) {
	r := newRig(t, 100, 12)
	r.withQuietWindows("logs")
	r.mux.SelectWindow(r.session, 1)
	moved := r.mux.ActivePane(r.session)
	r.mux.SelectWindow(r.session, 0)
	other := r.otherSession("other")
	x, y := r.at(tabPrefix + "1")
	gx, gy := r.at(groupID(other))
	r.dragTo(x, y, gx, gy)
	assert.Equal(t, "[sh]", r.windows())
	info, _ := r.mux.Info(other)
	require.Len(t, info.Windows, 2, "the window is the last of the other session")
	assert.True(t, info.Windows[1].Active)
	assert.Same(t, moved, r.mux.ActivePane(other))
	assert.Same(t, r.session, r.client.Session(), "the session on screen stays")
}

func TestANestedTabDraggedToTheBarsBecomesAWindow(t *testing.T) {
	r := newTabbedRig(t, 80, 24)
	first := r.mux.ActivePane(r.session)
	r.keys("ctrl+b", "C")
	second := r.mux.ActivePane(r.session)

	// Let go on the window row, the tab is a window of its own in the session on screen.
	x, y := r.at(tabID(second))
	r.dragTo(x, y, 40, 1)
	info, _ := r.mux.Info(r.session)
	require.Len(t, info.Windows, 2)
	_, tabs := r.placed()
	assert.Equal(t, [][]*mux.Pane{{second}}, tabs, "the new window is on screen, with the pane alone in it")
	assert.False(t, r.onScreen(tabID(second)))
	r.mux.SelectWindow(r.session, 0)
	_, tabs = r.placed()
	assert.Equal(t, [][]*mux.Pane{{first}}, tabs)
	assert.False(t, r.onScreen(tabID(first)), "the pane it left is alone, with no row of tabs")

	// Let go on the cell of another session, the tab is a window of that session.
	other := r.otherSession("other")
	r.keys("ctrl+b", "C")
	third := r.mux.ActivePane(r.session)
	x, y = r.at(tabID(third))
	gx, gy := r.at(groupID(other))
	r.dragTo(x, y, gx, gy)
	info, _ = r.mux.Info(other)
	require.Len(t, info.Windows, 2)
	assert.Same(t, third, r.mux.ActivePane(other))
}

func TestTheKeysMakeAndStepWindowsAndTabs(t *testing.T) {
	// The shell is /bin/sh, so each window is named sh.
	r := newRigOn(t, 80, 24, mux.Config{TabRows: TabRows}, nil)
	first := r.mux.ActivePane(r.session)

	// Lower case keys are about the windows of the window row.
	r.keys("ctrl+b", "c")
	assert.Equal(t, "sh [sh]", r.windows())
	r.keys("ctrl+b", "c")
	assert.Equal(t, "sh sh [sh]", r.windows())
	r.keys("ctrl+b", "1")
	assert.Equal(t, "[sh] sh sh", r.windows())
	r.keys("ctrl+b", "3")
	assert.Equal(t, "sh sh [sh]", r.windows())
	r.keys("ctrl+b", "n")
	assert.Equal(t, "[sh] sh sh", r.windows())
	r.send(disarmMsg{})
	r.keys("ctrl+b", "p")
	assert.Equal(t, "sh sh [sh]", r.windows())
	r.send(disarmMsg{})
	r.keys("ctrl+b", "1")
	require.Same(t, first, r.mux.ActivePane(r.session))

	// Upper case keys are about the tabs nested in the pane in focus.
	r.keys("ctrl+b", "C")
	second := r.mux.ActivePane(r.session)
	r.keys("ctrl+b", "C")
	third := r.mux.ActivePane(r.session)
	assert.Equal(t, "[sh] sh sh", r.windows(), "a nested tab makes no window")
	_, tabs := r.placed()
	assert.Equal(t, [][]*mux.Pane{{first, second, third}}, tabs)
	r.keys("ctrl+b", "N")
	assert.Same(t, first, r.mux.ActivePane(r.session), "a step past the last tab comes round to the first")
	r.send(disarmMsg{})
	r.keys("ctrl+b", "P")
	assert.Same(t, third, r.mux.ActivePane(r.session))
	r.send(disarmMsg{})
	r.keys("ctrl+b", "P")
	assert.Same(t, second, r.mux.ActivePane(r.session))
	assert.Equal(t, "[sh] sh sh", r.windows(), "a step through the tabs stays in the window")
}
