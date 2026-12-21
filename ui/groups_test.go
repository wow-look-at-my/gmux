package ui

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/cell"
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

// groupID is the id of the tab of a session on the session row.
func groupID(s *mux.Session) string { return hostTabPrefix + strconv.Itoa(s.ID) }

// cells is the cells of the group row and of the session row.
func (r *rig) cells() []chip {
	all := r.client.groups(r.client.width)
	if r.client.sessionRow() {
		all = append(all, r.client.hostTabs(r.client.shownHost(), r.client.width)...)
	}
	return all
}

func TestTheGroupRowHasACellForEachHostAndTheSessionRowATabForEachSession(t *testing.T) {
	r := newRig(t, 100, 12)
	assert.True(t, strings.HasPrefix(r.groupRow(), " ≡  local  + "), "this machine is a host on the group row: %q", r.groupRow())
	assert.Equal(t, 2, r.client.top(), "a host with one session has no session row")

	other := r.otherSession("other")
	assert.True(t, strings.HasPrefix(r.groupRow(), " ≡  local  + "), "two sessions of one host have one cell: %q", r.groupRow())
	assert.Equal(t, 3, r.client.top(), "a host with several sessions has the session row")
	assert.Equal(t, " main  other", strings.TrimRight(r.lines()[1], " "))
	assert.True(t, r.onScreen(idSession), "the host on screen has the session cell")
	windows, _ := r.bars()
	assert.NotContains(t, windows, "main", "the window row names no session")
	assert.NotContains(t, windows, "other")

	// A click on the tab of another session shows it.
	r.clickOn(groupID(other))
	assert.Same(t, other, r.client.Session())
	assert.Equal(t, "tab.active", r.lookOf(groupID(other)))
	assert.Equal(t, " main  other", strings.TrimRight(r.lines()[1], " "), "the tabs keep their places")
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

func TestTheGroupRowDrawsTheHostOnScreenAsTheWindowRowDrawsTheWindowOnScreen(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 12, mux.Config{Hosts: fake}, fake)
	made, err := fake.MirrorAll(r.mux, "web")
	require.NoError(t, err)
	r.withQuietWindows("logs")
	web := groupPrefix + strconv.Itoa(made[0].ID)
	style := func(id string) cell.Style {
		x, y := r.at(id)
		return r.frame().At(x+1, y).Style
	}
	// A cell with no fill of its own shows the surface of its row, and the rows have surfaces of their own.
	text := func(id string) cell.Style {
		s := style(id)
		s.Bg = cell.Color{}
		return s
	}
	active, other := style(tabPrefix+"0"), text(tabPrefix+"1")
	assert.Equal(t, active, style(idSession), "the cell of the host on screen has the look of the tab on screen")
	assert.Equal(t, other, text(web), "the cell of another host has the look of another tab")

	// The shell's prompt is on screen first. Output that comes with the session out of sight marks its cell.
	r.eventually(func() bool { return strings.TrimSpace(strings.Join(r.window(), "")) != "" }, "the shell never wrote its prompt")
	r.clickOn(web)
	assert.Equal(t, active, style(idSession), "the host shown now has the look of the tab on screen")
	assert.Equal(t, other, text(groupPrefix+strconv.Itoa(r.session.ID)), "and the host left has the look of another tab")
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

// groupLook is the style of the cell of a session on the group row.
func (r *rig) groupLook(s *mux.Session) string {
	r.t.Helper()
	for _, cell := range r.cells() {
		if cell.id == groupID(s) {
			return cell.look
		}
	}
	require.Fail(r.t, "the session has no cell on the group row")
	return ""
}

// order is the names of the sessions in the order of the group row.
func (r *rig) order() []string {
	var names []string
	for _, info := range r.mux.List() {
		names = append(names, info.Name)
	}
	return names
}

// lookOf is the style of a cell of the group row by its id.
func (r *rig) lookOf(id string) string {
	r.t.Helper()
	for _, cell := range r.cells() {
		if cell.id == id {
			return cell.look
		}
	}
	require.Fail(r.t, "no cell on the group row", id)
	return ""
}

func TestADraggedHostCellMovesAlongTheGroupRow(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 12, mux.Config{Hosts: fake}, fake)
	first := r.session
	made, err := fake.MirrorAll(r.mux, "web")
	require.NoError(t, err)
	r.frame()
	firstName := r.order()[0]
	require.Equal(t, []string{firstName, "work", "logs"}, r.order())
	web := groupPrefix + strconv.Itoa(made[0].ID)

	// The cell of another host dragged onto the first cell takes the first place, with all its sessions.
	x, y := r.at(web)
	fx, fy := r.at(idSession)
	r.mouse(input.Press, input.ButtonLeft, x, y)
	r.mouse(input.Motion, input.ButtonLeft, (x+fx)/2, y)
	assert.Equal(t, "chip.group.held", r.lookOf(web), "the held cell lights")
	_, info := r.bars()
	assert.Contains(t, info, "MOVE")
	r.mouse(input.Motion, input.ButtonLeft, fx, fy)
	assert.Equal(t, "chip.group.target", r.lookOf(idSession), "and so does the place it takes")
	r.mouse(input.Release, input.ButtonLeft, fx, fy)
	assert.Equal(t, []string{"work", "logs", firstName}, r.order())
	assert.Same(t, first, r.client.Session(), "a drag shows no other session")
	assert.Equal(t, "chip.group.hover", r.lookOf(web), "once let go the cell is lit only as the one under the pointer")
	assert.Equal(t, "chip.session", r.lookOf(idSession), "and the place it took is lit no more")
	assert.True(t, strings.Index(r.groupRow(), "web") < strings.Index(r.groupRow(), "local"), r.groupRow())

	// The cell of the host on screen moves too.
	r.now = r.now.Add(time.Hour)
	x, y = r.at(idSession)
	wx, wy := r.at(web)
	r.mouse(input.Press, input.ButtonLeft, x, y)
	r.mouse(input.Motion, input.ButtonLeft, (x+wx)/2, y)
	r.mouse(input.Motion, input.ButtonLeft, wx, wy)
	r.mouse(input.Release, input.ButtonLeft, wx, wy)
	assert.Equal(t, []string{firstName, "work", "logs"}, r.order())
	assert.Equal(t, "", r.client.overlay(), "a drag opens no menu")

	// A press and a release with no move is still a click: it shows the host.
	r.now = r.now.Add(time.Hour)
	r.clickOn(web)
	assert.Same(t, made[0], r.client.Session())
	assert.Equal(t, []string{firstName, "work", "logs"}, r.order())
}

func TestASecondClickOnASessionTabRenamesTheSession(t *testing.T) {
	r := newRig(t, 100, 12)
	first := r.session
	other := r.otherSession("other")

	// The tab of the session on screen: a second click renames it.
	x, y := r.at(groupID(first))
	r.click(input.ButtonLeft, x, y)
	r.mouse(input.Press, input.ButtonLeft, x, y)
	require.Equal(t, "prompt", r.client.overlay())
	assert.Contains(t, strings.Join(r.lines(), "\n"), "rename session")
	r.send(tml.Paste{Text: "2"})
	r.frame()
	r.keys("enter")
	info, _ := r.mux.Info(first)
	assert.True(t, strings.HasSuffix(info.Name, "2"), info.Name)

	// The tab of another session: the first click shows it, and the second renames it.
	r.now = r.now.Add(time.Hour)
	x, y = r.at(groupID(other))
	r.click(input.ButtonLeft, x, y)
	require.Same(t, other, r.client.Session())
	r.mouse(input.Press, input.ButtonLeft, x, y)
	require.Equal(t, "prompt", r.client.overlay())
	r.keys("backspace", "backspace", "backspace", "backspace", "backspace", "w", "o", "r", "k", "enter")
	info, _ = r.mux.Info(other)
	assert.Equal(t, "work", info.Name)

	// Clicks too far apart in time are single clicks.
	r.now = r.now.Add(time.Hour)
	x, y = r.at(groupID(other))
	r.click(input.ButtonLeft, x, y)
	r.now = r.now.Add(time.Second)
	r.mouse(input.Press, input.ButtonLeft, x, y)
	assert.Equal(t, "", r.client.overlay(), "two clicks far apart open nothing")

	// The cell of a host opens the list of sessions, and a second click only closes it.
	r.now = r.now.Add(time.Hour)
	x, y = r.at(idSession)
	r.click(input.ButtonLeft, x, y)
	require.Equal(t, "menu", r.client.overlay())
	r.mouse(input.Press, input.ButtonLeft, x, y)
	assert.Equal(t, "", r.client.overlay())
}

func TestTheSessionMenuMovesTheSessionOnScreen(t *testing.T) {
	r := newRig(t, 100, 40)
	r.otherSession("second")
	firstName := r.order()[0]
	r.keys(prefixKey, "s")
	r.pick("Move this session")
	r.pick("Right")
	assert.Equal(t, []string{"second", firstName}, r.order())
	r.keys(prefixKey, "s")
	r.pick("Move this session")
	r.pick("Right")
	assert.Equal(t, []string{"second", firstName}, r.order(), "the last session stays last")
}

func TestAHeldTabLightsTheSessionsItCanGoTo(t *testing.T) {
	r := newTabbedRig(t, 100, 24)
	r.withQuietWindows("logs")
	near, far := r.otherSession("near"), r.otherSession("far")
	assert.Equal(t, "tab", r.groupLook(near), "with no tab held, the tab of a session is plain")

	// A window's tab is held: every other session shows that it takes the tab, and the one under it says so louder.
	x, y := r.at(tabPrefix + "1")
	nx, ny := r.at(groupID(near))
	r.mouse(input.Press, input.ButtonLeft, x, y)
	assert.Equal(t, "tab", r.groupLook(near), "a press that has not moved holds nothing yet")
	r.mouse(input.Motion, input.ButtonLeft, x+10, y)
	assert.Equal(t, "chip.group.target", r.groupLook(near))
	assert.Equal(t, "chip.group.target", r.groupLook(far))
	_, info := r.bars()
	assert.Contains(t, info, "MOVE")
	r.mouse(input.Motion, input.ButtonLeft, nx, ny)
	assert.Equal(t, "chip.group.drop", r.groupLook(near), "the session the tab is over")
	assert.Equal(t, "chip.group.target", r.groupLook(far))
	_, info = r.bars()
	assert.Contains(t, info, "MOVE TO near", "the information row names the session the tab goes to")
	r.mouse(input.Release, input.ButtonLeft, nx, ny)
	assert.Equal(t, "tab", r.groupLook(near), "the tab went, and nothing is lit")
	moved, _ := r.mux.Info(near)
	assert.Len(t, moved.Windows, 2)

	// A pane's tab lights them the same way, and over the bars it says that it becomes a window.
	r.now = r.now.Add(time.Hour)
	r.keys("ctrl+b", "C")
	second := r.mux.ActivePane(r.session)
	x, y = r.at(tabID(second))
	fx, fy := r.at(groupID(far))
	r.mouse(input.Press, input.ButtonLeft, x, y)
	r.mouse(input.Motion, input.ButtonLeft, x, r.client.top()-1)
	assert.Equal(t, "chip.group.target", r.groupLook(far))
	_, info = r.bars()
	assert.Contains(t, info, "MOVE TO A NEW WINDOW")
	r.mouse(input.Motion, input.ButtonLeft, fx, fy)
	assert.Equal(t, "chip.group.drop", r.groupLook(far))
	assert.Equal(t, "chip.group.target", r.groupLook(near))
	r.mouse(input.Release, input.ButtonLeft, fx, fy)
	went, _ := r.mux.Info(far)
	assert.Len(t, went.Windows, 2, "the pane is a window of the session it was let go on")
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
