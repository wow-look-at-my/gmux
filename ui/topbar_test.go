package ui

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml/input"
)

func TestTheWindowRowIsOverTheWindowAndTheInformationRowUnderIt(t *testing.T) {
	r := newRig(t, 100, 12)
	r.typeLine("clear; echo first-row")
	r.eventually(func() bool { return strings.HasPrefix(r.lines()[topRows], "first-row") },
		"the first row of the window is not the row under the window row")
	lines := r.lines()

	assert.True(t, strings.HasPrefix(lines[0], " ≡  local  + "), "the first row is the group row: %q", lines[0])
	assert.NotContains(t, lines[0], "1:sh", "the group row has no window")
	assert.True(t, strings.HasPrefix(lines[1], " 1:sh ×  + "), "the second row is the window row: %q", lines[1])
	assert.NotContains(t, lines[1], "main", "the window row has no session")
	assert.Contains(t, lines[11], "CPU", "the last row is the information row")
	assert.NotContains(t, lines[11], "1:sh")

	// The pointer finds a pane where the pane is drawn: one row under where the pane's own rows count from.
	require.NoError(t, r.mux.Split(r.session, layout.Rows, mux.Spawn{}))
	upper, lower := r.mux.View(r.session).Panes[0], r.mux.View(r.session).Panes[1]
	if upper.Rect.Y > lower.Rect.Y {
		upper, lower = lower, upper
	}
	require.True(t, lower.Active, "the new pane has the focus")
	r.click(input.ButtonLeft, 2, topRows+upper.Rect.Y+upper.Rect.H-1)
	for _, pane := range r.mux.View(r.session).Panes {
		assert.Equal(t, pane.Rect.Y == upper.Rect.Y, pane.Active, "the last row of the upper pane belongs to the upper pane")
	}
}

// Every window has the cell that closes it on its own tab, and nothing else on the row closes anything.
func TestEachTabClosesItsOwnWindow(t *testing.T) {
	r := newRig(t, 100, 12)
	r.withQuietWindows("logs", "edit")
	windows, _ := r.bars()
	assert.Contains(t, windows, " 1:sh ×  2:logs ×  3:edit × ")
	assert.Equal(t, 3, strings.Count(windows, "×"), "one close cell for each tab, and no other: %q", windows)

	x, y := r.at(closePrefix + "1")
	r.mouse(input.Press, input.ButtonLeft, x, y)
	assert.Equal(t, closePrefix+"1", r.client.hover, "the press is on the close cell, not on its tab")
	assert.Equal(t, "×", r.frame().At(x, y).Text)
	r.mouse(input.Release, input.ButtonLeft, x, y)
	// The window runs a program, so the close asks first.
	r.clickItem(0)
	require.Eventually(t, func() bool { return r.windows() == "[sh] edit" }, wait, 5*time.Millisecond,
		"the window of the tab never closed: %s", r.windows())
	windows, _ = r.bars()
	assert.Equal(t, 2, strings.Count(windows, "×"))

	// A click on the close cell is not a click on its tab: the window on screen does not change first.
	r.clickOn(closePrefix + "1")
	r.clickItem(0)
	r.eventually(func() bool { return r.windows() == "[sh]" }, "the second window never closed")
}

// The tab of the window on screen closes its window the same way, and the client shows the window that is left.
func TestTheCloseCellOfTheTabOnScreenClosesIt(t *testing.T) {
	r := newRig(t, 100, 12)
	r.withQuietWindows("logs", "edit")
	r.mux.SelectWindow(r.session, 2)
	r.frame()
	require.Equal(t, "sh logs [edit]", r.windows())

	x, y := r.at(closePrefix + "2")
	r.mouse(input.Press, input.ButtonLeft, x, y)
	assert.Equal(t, closePrefix+"2", r.client.hover)
	r.mouse(input.Release, input.ButtonLeft, x, y)
	r.clickItem(0)
	require.Eventually(t, func() bool { return len(strings.Fields(r.windows())) == 2 }, wait, 5*time.Millisecond,
		"the window on screen never closed: %s", r.windows())
	assert.NotContains(t, r.windows(), "edit")
}

// A window that prints or rings while nobody looks marks its tab, and the mark takes no room. A cell of the row
// that the pointer aims at therefore stays where it is.
func TestAMarkOnATabMovesNoCell(t *testing.T) {
	plain := mux.WindowInfo{Index: 1, Name: "logs"}
	busy, rang := plain, plain
	busy.Activity, rang.Bell = true, true
	assert.Equal(t, "", windowNeed(plain).mark())
	assert.Equal(t, "#", windowNeed(busy).mark())
	assert.Equal(t, "!", windowNeed(rang).mark())
	assert.Equal(t, tabLabel(plain), tabLabel(busy), "the mark is no part of the label")

	r := newRig(t, 100, 12)
	require.NoError(t, r.mux.NewWindow(r.session, mux.Spawn{Command: []string{"/bin/sh", "-c", "sleep 0.3; echo late; sleep 600"}}))
	r.mux.SelectWindow(r.session, 0)
	before, _ := r.bars()
	require.Contains(t, before, " 2:sh × ")
	r.eventually(func() bool { windows, _ := r.bars(); return strings.Contains(windows, " 2:sh#× ") },
		"the window that printed never marked its tab")
	after, _ := r.bars()
	assert.Equal(t, strings.Index(before, "+"), strings.Index(after, "+"), "the cells after the tab did not move")
}

// A click on a tab, a click on another cell, and a click on the tab again are not a second click on the tab.
func TestAPressElsewhereEndsTheWaitForASecondClick(t *testing.T) {
	r := newRig(t, 100, 12)
	r.withQuietWindows("logs")
	x, y := r.at(tabPrefix + "1")
	r.click(input.ButtonLeft, x, y)
	r.clickOn(idNewWindow)
	r.click(input.ButtonLeft, x, y)
	assert.Equal(t, "", r.client.overlay(), "no rename prompt opened")

	r.click(input.ButtonLeft, x, y)
	assert.Equal(t, "prompt", r.client.overlay(), "a click straight after the last one is the second click")
}

// A program that takes the pointer gets every click in its pane. The menu cell of the window row still splits.
func TestTheMenuCellSplitsUnderAProgramThatTakesThePointer(t *testing.T) {
	r := newRig(t, 100, 24)
	r.reader(`printf '\033[?1000h\033[?1006h'; `)
	r.eventually(func() bool { return r.mux.ActivePane(r.session).Modes().Mouse != 0 }, "the program never asked for the pointer")

	r.click(input.ButtonRight, 10, 6)
	assert.Equal(t, "", r.client.overlay(), "the right click went to the program, so no pane menu opened")

	r.clickOn(idMainMenu)
	require.Equal(t, "menu", r.client.overlay())
	screen := strings.Join(r.lines(), "\n")
	// Each line of the menu is one thing, and what is done to it is in the submenu of the line.
	assert.Equal(t, []string{"Window", "Pane", "Tab", "Session", "Stopped panes", "Keyboard shortcuts"}, r.menuLabels())
	for _, line := range []string{"Window  ", "Pane  ", "Tab  ", "Session  ", "Stopped panes  "} {
		assert.Regexp(t, regexp.QuoteMeta(line)+" *> │", screen, "a line with a submenu shows the mark at the right")
	}
	menu := r.menuAt(0)
	assert.Equal(t, 1, menu.Rect.Y, "the menu opens under the window row")
	assert.Equal(t, 0, menu.Rect.X)

	r.pick("Pane")
	r.pick("Split right")
	assert.Equal(t, "", r.client.overlay())
	require.Len(t, r.mux.View(r.session).Panes, 2, "the menu split the window")

	r.clickOn(idMainMenu)
	r.pick("Pane")
	r.pick("Split down")
	require.Len(t, r.mux.View(r.session).Panes, 3)

	// The zoom item says what it does now.
	r.clickOn(idMainMenu)
	r.pick("Pane")
	r.pick("Zoom")
	assert.True(t, r.mux.View(r.session).Zoomed)
	r.clickOn(idMainMenu)
	r.pick("Pane")
	assert.Contains(t, strings.Join(r.lines(), "\n"), "Show every pane")
	r.keys("esc")

	// The right button on the menu cell opens it too.
	x, y := r.at(idMainMenu)
	r.mouse(input.Press, input.ButtonRight, x, y)
	assert.Equal(t, "menu", r.client.overlay())
}

func TestTheMenuCellReachesTheSessionsAndTheKeys(t *testing.T) {
	r := newRig(t, 100, 50)
	r.clickOn(idMainMenu)
	r.pick("Pane")
	assert.NotContains(t, r.menuLabels(), "Paste", "there is nothing to paste yet")
	assert.Equal(t, "Close pane", r.menuLabels()[len(r.menuLabels())-1], "the line that closes the pane is with the pane's")
	r.keys("esc")

	r.clickOn(idMainMenu)
	r.pick("Window")
	assert.Equal(t, []string{"New window", "Rename…", "Move left", "Move right", "Close window"}, r.menuLabels())
	r.pick("Rename…")
	assert.Equal(t, "prompt", r.client.overlay())
	r.keys("esc")

	r.clickOn(idMainMenu)
	r.pick("Session")
	require.Equal(t, "menu", r.client.overlay())
	assert.Contains(t, strings.Join(r.lines(), "\n"), "● main")
	r.keys("esc")

	r.clickOn(idMainMenu)
	r.pick("Keyboard shortcuts")
	assert.Equal(t, "help", r.client.overlay())
	r.keys("a")

	r.client.clip = "copied text"
	r.clickOn(idMainMenu)
	r.pick("Pane")
	assert.Contains(t, strings.Join(r.lines(), "\n"), "Paste")
	r.keys("esc")

	r.clickOn(idMainMenu)
	r.pick("Session")
	r.pick("Detach")
	assert.Equal(t, Detached, r.client.Outcome())
}

// A menu that a key opens has no element to open under, so it opens in the middle of the screen. The same menu
// from the pointer opens under the element that was clicked.
func TestAMenuOpenedByAKeyIsInTheMiddleOfTheScreen(t *testing.T) {
	r := newRig(t, 100, 30)
	r.keys(prefixKey, "s")
	require.Equal(t, "menu", r.client.overlay())
	rect := r.menuAt(0).Rect
	assert.Equal(t, (r.width-rect.W)/2, rect.X, "as many cells are free on its left as on its right")
	assert.Equal(t, (r.height-rect.H)/2, rect.Y, "and as many rows over it as under it")
	r.keys("esc")

	x, y := r.at("session")
	r.mouse(input.Press, input.ButtonRight, x, y)
	rect = r.menuAt(0).Rect
	assert.Equal(t, 1, rect.Y, "from the pointer, it opens under the session cell")
	assert.LessOrEqual(t, rect.X, x, "and at the pointer")
}

// A pointer on its way into a submenu crosses the lines under the line that opened it. The submenu stays open, and
// such a line takes the mark only when the pointer stops on it.
func TestASubmenuStaysOpenWhileThePointerGoesTowardsIt(t *testing.T) {
	r := newRig(t, 100, 30)
	r.clickOn(idMainMenu)
	first := r.menuAt(0).Rect
	r.mouse(input.Motion, input.ButtonNone, first.X+2, first.Y+1)
	require.Contains(t, r.menuLabels(), "Close window")

	r.mouse(input.Motion, input.ButtonNone, first.X+8, first.Y+2)
	assert.Contains(t, r.menuLabels(), "Close window", "the line of the pane is on the way to the submenu")
	require.NotNil(t, r.client.cancelRest, "the client waits for the pointer to stop")

	r.send(menuRestMsg{menu: r.client.menu})
	assert.Contains(t, r.menuLabels(), "Close pane", "the pointer stopped on the line of the pane")

	// Straight down from a line is not towards its submenu.
	r.mouse(input.Motion, input.ButtonNone, first.X+8, first.Y+3)
	assert.Contains(t, r.menuLabels(), "Close tab", "the pointer went to the line of the tab")
}

// A submenu is beside its menu, with its first line on the row of the line that opened it. The pointer opens it,
// and the keys go through it.
func TestASubmenuOpensBesideTheLineThePointerIsOn(t *testing.T) {
	r := newRig(t, 100, 30)
	r.clickOn(idMainMenu)
	require.Equal(t, 1, r.client.menu.Depth())
	first := r.menuAt(0).Rect

	// The pointer on a line opens its submenu, with no click.
	x, y := r.item(indexOf(r.menuLabels(), "Pane"))
	r.mouse(input.Motion, input.ButtonNone, x, y)
	require.Equal(t, 2, r.client.menu.Depth(), "the pointer opened the submenu")
	assert.Contains(t, r.menuLabels(), "Close pane")
	sub := r.menuAt(1).Rect
	assert.Equal(t, first.X+first.W, sub.X, "the submenu is against the right edge of its menu")
	assert.Equal(t, y, sub.Y+1, "its first line is on the row of the line that opened it")

	// In the submenu, the line that opened it stays marked. Another line of the first menu opens its own.
	sx, sy := r.item(0)
	r.mouse(input.Motion, input.ButtonNone, sx, sy)
	assert.Equal(t, 1, r.client.menu.Selected(0), "the line of the pane keeps its mark")
	assert.Equal(t, 0, r.client.menu.Selected(1))
	r.mouse(input.Motion, input.ButtonNone, x, y-1)
	assert.Contains(t, r.menuLabels(), "Close window", "the pointer went to the line of the window")
	assert.Equal(t, 2, r.client.menu.Depth(), "one submenu is open at a time")

	// A line with no submenu closes the one that was open.
	r.mouse(input.Motion, input.ButtonNone, first.X+2, first.Y+1+5)
	assert.Equal(t, 1, r.client.menu.Depth())

	// Right opens a submenu, left closes it, and enter runs a line.
	r.keys("up", "up", "up", "up", "right")
	require.Equal(t, 2, r.client.menu.Depth())
	assert.Contains(t, r.menuLabels(), "Close pane")
	r.keys("left")
	assert.Equal(t, 1, r.client.menu.Depth())
	r.keys("right", "enter")
	assert.Equal(t, "", r.client.overlay())
	assert.Len(t, r.mux.View(r.session).Panes, 2, "enter on the first line of the pane's submenu split the pane")

	// A menu at the right edge of the screen puts its submenu on its left.
	r.client.openMenu("edge", under(99, 3), []menuItem{submenu("More", []menuItem{item("Zoom", "zoom")})})
	r.pick("More")
	edge, more := r.menuAt(0).Rect, r.menuAt(1).Rect
	assert.Equal(t, 100, edge.X+edge.W, "the menu is whole on the screen")
	assert.Equal(t, edge.X, more.X+more.W, "with no room on the right, the submenu is on the left")
}

func TestTheBarsSayWhatTheirCellsDo(t *testing.T) {
	r := newRig(t, 140, 12)
	r.withQuietWindows("logs")
	require.NoError(t, r.mux.Split(r.session, layout.Columns, mux.Spawn{}))
	other, err := r.mux.NewSession(mux.SessionOptions{Name: "other", Spawn: mux.Spawn{Command: []string{"sleep", "600"}}})
	require.NoError(t, err)
	r.frame()

	want := map[string]string{
		idMainMenu:                             "Menu: split the window",
		"session":                              "Click for the list of sessions",
		hostTabPrefix + strconv.Itoa(other.ID): "The session other of local. Click to show it",
		idNewGroup:                             "New session",
		tabPrefix + "0":                        "Window 1. Click to show it",
		closePrefix + "1":                      "Close window 2",
		idNewWindow:                            "New window",
		idZoom:                                 "Zoom: give the pane in focus the whole window",
		idDetach:                               "Detach: leave gmux. The session and its programs keep running",
		"dir":                                  "Click to copy it",
		"stat-cpu":                             "Processor use of the whole host",
		"clock":                                "Click to show the date",
	}
	for id, text := range want {
		tip, _ := r.tooltip(id)
		assert.Contains(t, tip, text, "the tooltip of %q", id)
	}

	// A tooltip of the window row shows under the row. It has no border and no title, so it is not a menu.
	tip, lines := r.tooltip(idNewWindow)
	assert.Contains(t, lines[r.client.top()], " "+tip+" ")
	assert.NotContains(t, strings.Join(lines, "\n"), "╭", "a tooltip has no box around it")
	x, _ := r.at(idNewWindow)
	theme := r.client.View().Theme()
	drawn := r.frame().At(x+1, r.client.top()).Style
	assert.Equal(t, theme["tooltip"], drawn.Bg)
	assert.Equal(t, theme["tooltipText"], drawn.Fg)
	assert.NotEqual(t, theme["menu"], theme["tooltip"], "a tooltip does not take the surface of a menu")

	// A tooltip of the information row shows over the row.
	tip, lines = r.tooltip("clock")
	assert.Contains(t, lines[10], tip)

	// The pointer moving takes the tooltip away.
	r.mouse(input.Motion, input.ButtonNone, 3, 5)
	_, shown := r.client.View().UI().Tooltip()
	assert.False(t, shown)
	assert.NotContains(t, strings.Join(r.lines(), "\n"), "Click to show the date")

	r.clickOn(idZoom)
	tip, _ = r.tooltip(idZoom)
	assert.Contains(t, tip, "Zoomed. Click to show every pane")
}
