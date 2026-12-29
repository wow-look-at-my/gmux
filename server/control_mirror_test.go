package server

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
	"github.com/wow-look-at-my/go-tmux/vt"
)

func TestAMirrorOfASessionHearsItsNewName(t *testing.T) {
	srv, path := startServer(t)
	_, err := Ask(path, Request{Op: OpNew, Name: "shared", Env: env(), Cols: 81, Rows: 20, Command: []string{"sh", "-c", "exec cat"}})
	require.NoError(t, err)
	s, err := srv.Mux().Find("shared")
	require.NoError(t, err)
	c, h := controlClientOf(t, path, "shared")
	ask(t, c, tmuxctl.Cmd{"display-message", "-p", "#{session_id}"})
	// The far side attaches by this name the next time, so it hears of the new one as tmux says it.
	require.NoError(t, srv.Mux().RenameSession(s, "renamed"))
	require.Eventually(t, func() bool { return h.noted("session-renamed $" + strconv.Itoa(s.ID) + " renamed") }, wait, tick,
		"the mirror never heard that its session has a new name")
}

func TestOneUpgradeHoldsTheSocketAtATime(t *testing.T) {
	srv, _ := startServer(t)
	assert.True(t, srv.pause())
	assert.False(t, srv.pause(), "a second upgrade that passed its check at the same moment must not hand the sessions over too")
	srv.mu.Lock()
	srv.restarting = false
	srv.mu.Unlock()
}

func TestAControlSessionMirrorsASessionOfTheServer(t *testing.T) {
	srv, path := startServer(t)
	_, err := Ask(path, Request{Op: OpNew, Name: "shared", Env: env(), Cols: 81, Rows: 20,
		Command: []string{"sh", "-c", "stty -echo; echo left-side; exec cat"}})
	require.NoError(t, err)
	s, err := srv.Mux().Find("shared")
	require.NoError(t, err)
	c, h := controlClientOf(t, path, "shared")

	r := ask(t, c, tmuxctl.Cmd{"display-message", "-p", "#{version}\t#{session_id}"})
	assert.Equal(t, "gmux\t$1", r[0].Lines[0])

	// The mirror's client sizes the session the way tmux's does.
	ask(t, c, tmuxctl.Cmd{"refresh-client", "-C", "101x30"})
	r = ask(t, c, tmuxctl.Cmd{"list-windows", "-F", "#{window_id}\t#{window_active}\t#{window_layout}\t#{window_name}"})
	require.Len(t, r[0].Lines, 1)
	fields := strings.Split(r[0].Lines[0], "\t")
	require.Len(t, fields, 4)
	cells, err := tmuxctl.ParseLayout(fields[2])
	require.NoError(t, err)
	assert.Equal(t, [2]int{101, 30}, [2]int{cells.W, cells.H})
	assert.Equal(t, "1", fields[1])

	r = ask(t, c, tmuxctl.Cmd{"list-panes", "-s", "-F", "#{pane_id}\t#{pane_active}\t#{window_id}"})
	require.Len(t, r[0].Lines, 1)
	pane, _, _ := strings.Cut(r[0].Lines[0], "\t")
	number, ok := tmuxctl.PaneID(pane)
	require.True(t, ok)

	// The heartbeat of the far side reads the program of each pane, which names the pane's tab there.
	require.Eventually(t, func() bool {
		r := ask(t, c, tmuxctl.Cmd{"list-panes", "-s", "-F", "#{pane_id}\t#{pane_current_command}\t#{pane_current_path}"})
		fields := strings.Split(r[0].Lines[0], "\t")
		return len(fields) == 3 && fields[0] == pane && fields[1] == "cat" && fields[2] != ""
	}, wait, tick, "list-panes names no program for the mirrored pane")

	// Keys and output, both ways.
	for _, cmd := range tmuxctl.Keys(pane, []byte("from-far\r")) {
		ask(t, c, cmd)
	}
	require.Eventually(t, func() bool { return strings.Contains(h.of(number), "from-far") }, wait, tick)
	// The replay below reads the screen at one moment, so the program's own line has to be on it by then.
	require.Eventually(t, func() bool { return strings.Contains(srv.Mux().ActivePane(s).Capture(), "left-side") }, wait, tick)

	// A split the far side asks for is a split here, and the far side hears that the structure changed.
	r = ask(t, c, tmuxctl.Cmd{"split-window", "-h", "-t", pane})
	require.False(t, r[0].Err, r[0].Error())
	require.Eventually(t, func() bool { return len(srv.Mux().View(s).Panes) == 2 }, wait, tick)
	require.Eventually(t, func() bool { return h.noted("layout-change ") }, wait, tick)

	// A layout the far side sends gives the window that shape.
	view := srv.Mux().View(s)
	a, b := view.Panes[0].Pane.ID, view.Panes[1].Pane.ID
	shape := layout.Cell{W: 101, H: 30, Dir: layout.Columns, Kids: []layout.Cell{
		{W: 30, H: 30, ID: layout.ID(a)}, {X: 31, W: 70, H: 30, ID: layout.ID(b)},
	}}
	r = ask(t, c, tmuxctl.Cmd{"select-layout", "-t", fields[0], tmuxctl.FormatLayout(shape)})
	require.False(t, r[0].Err, r[0].Error())
	assert.Equal(t, 30, srv.Mux().View(s).Panes[0].Rect.W)

	screen, err := tmuxctl.ParseReplay(ask(t, c, tmuxctl.Replay(pane)...))
	require.NoError(t, err)
	got := vt.New(screen.Cols, screen.Rows, vt.Options{})
	_, _ = got.Write(screen.Bytes)
	assert.Contains(t, got.String(), "left-side")

	r = ask(t, c, tmuxctl.Cmd{"kill-pane", "-t", "%" + strconv.Itoa(b)})
	require.False(t, r[0].Err)
	require.Eventually(t, func() bool { return len(srv.Mux().View(s).Panes) == 1 }, wait, tick)

	// The mirror ends with its session.
	srv.Mux().KillSession(s)
	require.Eventually(t, func() bool { return h.noted("exit ") }, wait, tick)
}

func TestAControlMirrorReportsAndMovesFloatingPanes(t *testing.T) {
	srv, path := startServer(t)
	_, err := Ask(path, Request{Op: OpNew, Name: "shared", Env: env(), Cols: 90, Rows: 30, Command: []string{"cat"}})
	require.NoError(t, err)
	s, err := srv.Mux().Find("shared")
	require.NoError(t, err)
	c, _ := controlClientOf(t, path, "shared")
	ask(t, c, tmuxctl.Cmd{"refresh-client", "-C", "90x30"})
	floats := func() (string, []tmuxctl.Float) {
		t.Helper()
		r := ask(t, c, tmuxctl.Cmd{"list-windows", "-F", "#{window_id}\t#{" + tmuxctl.FloatsVar + "}"})
		require.Len(t, r[0].Lines, 1)
		window, text, _ := strings.Cut(r[0].Lines[0], "\t")
		floats, err := tmuxctl.ParseFloats(text)
		require.NoError(t, err)
		return window, floats
	}
	window, none := floats()
	assert.Empty(t, none)

	_, err = Ask(path, Request{Op: OpFloat, Target: "shared", Command: []string{"cat"}})
	require.NoError(t, err)
	_, got := floats()
	require.Len(t, got, 1, "pane float floats a pane, and the far side hears of it")
	pane := "%" + strconv.Itoa(got[0].Pane)
	r := ask(t, c, tmuxctl.Cmd{"list-panes", "-s", "-F", "#{pane_id}"})
	assert.Contains(t, r[0].Lines, pane, "the far side reads a floating pane like any other")

	r = ask(t, c, tmuxctl.MoveFloat(pane, layout.Rect{X: 1, Y: 2, W: 30, H: 10}))
	require.False(t, r[0].Err, r[0].Error())
	_, got = floats()
	require.Len(t, got, 1)
	assert.Equal(t, layout.Rect{X: 1, Y: 2, W: 30, H: 10}, got[0].Rect)

	r = ask(t, c, tmuxctl.ToggleFloat(pane))
	require.False(t, r[0].Err, r[0].Error())
	_, got = floats()
	assert.Empty(t, got)
	assert.Len(t, srv.Mux().View(s).Panes, 2, "the pane went back among the tiled ones")

	r = ask(t, c, tmuxctl.NewFloat(window))
	require.False(t, r[0].Err, r[0].Error())
	_, got = floats()
	assert.Len(t, got, 1)
	r = ask(t, c, tmuxctl.MoveFloat(pane, layout.Rect{W: 0, H: 4}))
	assert.True(t, r[0].Err, "a place with no cells is refused")
}

func TestAControlMirrorReportsAndMovesTabs(t *testing.T) {
	srv, path := startServer(t)
	_, err := Ask(path, Request{Op: OpNew, Name: "shared", Env: env(), Cols: 90, Rows: 30, Command: []string{"cat"}})
	require.NoError(t, err)
	s, err := srv.Mux().Find("shared")
	require.NoError(t, err)
	c, _ := controlClientOf(t, path, "shared")
	ask(t, c, tmuxctl.Cmd{"refresh-client", "-C", "90x30"})
	tabs := func() []tmuxctl.Tabs {
		t.Helper()
		r := ask(t, c, tmuxctl.Cmd{"list-windows", "-F", "#{" + tmuxctl.TabsVar + "}\t#{" + tmuxctl.TabRowsVar + "}"})
		require.Len(t, r[0].Lines, 1)
		text, rows, _ := strings.Cut(r[0].Lines[0], "\t")
		assert.Equal(t, "1", rows, "the far side learns the rows the tabs take")
		places, err := tmuxctl.ParseTabs(text)
		require.NoError(t, err)
		return places
	}
	assert.Empty(t, tabs(), "a pane alone in its place is no place of tabs")
	first := srv.Mux().ActivePane(s).ID
	pane := "%" + strconv.Itoa(first)

	r := ask(t, c, tmuxctl.NewTab(pane))
	require.False(t, r[0].Err, r[0].Error())
	got := tabs()
	require.Len(t, got, 1)
	require.Len(t, got[0].Panes, 2)
	assert.Equal(t, first, got[0].Panes[0])
	second := got[0].Panes[1]
	assert.Equal(t, second, got[0].Shown, "the new tab shows")
	r = ask(t, c, tmuxctl.Cmd{"list-panes", "-s", "-F", "#{pane_id}"})
	assert.ElementsMatch(t, []string{pane, "%" + strconv.Itoa(second)}, r[0].Lines, "the far side reads a pane behind a tab like any other")

	// select-pane brings a pane behind a tab to the front.
	r = ask(t, c, tmuxctl.Cmd{"select-pane", "-t", pane})
	require.False(t, r[0].Err, r[0].Error())
	assert.Equal(t, first, tabs()[0].Shown)

	// A tab moves to a side of its place, and back among the tabs.
	r = ask(t, c, tmuxctl.MoveTab(pane, pane, "right", 0))
	require.False(t, r[0].Err, r[0].Error())
	assert.Empty(t, tabs())
	assert.Len(t, srv.Mux().View(s).Panes, 2)
	r = ask(t, c, tmuxctl.MoveTab(pane, "%"+strconv.Itoa(second), "tab", 0))
	require.False(t, r[0].Err, r[0].Error())
	got = tabs()
	require.Len(t, got, 1)
	assert.Equal(t, []int{first, second}, got[0].Panes)
	r = ask(t, c, tmuxctl.MoveTab(pane, pane, "sideways", 0))
	assert.True(t, r[0].Err, "a place with no name is refused")

	// A split of a tab stays inside the tab. The far side then reads the whole layout, and names the tab by its key.
	require.NoError(t, srv.Mux().Split(s, layout.Columns, mux.Spawn{Command: []string{"cat"}}))
	r = ask(t, c, tmuxctl.Cmd{"list-windows", "-F", "#{" + tmuxctl.TreeVar + "}"})
	require.Len(t, r[0].Lines, 1)
	var tree layout.Node
	require.NoError(t, json.Unmarshal([]byte(r[0].Lines[0]), &tree), r[0].Lines[0])
	require.Len(t, tree.Tabs, 2, "the layout has the row of tabs, and the split inside one of them")
	r = ask(t, c, tmuxctl.Cmd{"list-panes", "-s", "-F", "#{pane_id}"})
	assert.Len(t, r[0].Lines, 3, "the far side reads every pane, those behind a tab that holds several too")
	group := tmuxctl.GroupKey(1)
	r = ask(t, c, tmuxctl.NewTab(group))
	require.False(t, r[0].Err, r[0].Error())
	assert.Len(t, srv.Mux().View(s).Bars[0].Tabs, 3, "a new tab goes beside the group")
	r = ask(t, c, tmuxctl.MoveTab(group, group, "down", 0))
	require.False(t, r[0].Err, r[0].Error())
	assert.Len(t, srv.Mux().View(s).Bars[0].Tabs, 2, "the group left the row for the side of it")
	r = ask(t, c, tmuxctl.NewTab(tmuxctl.GroupKey(99)))
	assert.True(t, r[0].Err, "a key that names no group is refused")
}

// A gmux on another host lists the sessions this server has of its own, and can show no other.
func TestAControlSessionLeavesOutTheMirrorsOfTheServer(t *testing.T) {
	srv, path := startServer(t)
	_, err := Ask(path, Request{Op: OpNew, Name: "mine", Env: env(), Command: []string{"cat"}})
	require.NoError(t, err)
	// The host has no such session and need not answer: the view of it is there until it does.
	require.True(t, srv.Hosts().Note(hosts.Host{Name: "web", Kind: "local", Gmux: true, Tmux: []string{"sh", "-c", "exec sleep 600"}}))
	_, err = srv.Hosts().Mirror(srv.Mux(), "web", "theirs")
	require.NoError(t, err)

	k := newCarrier(t, path)
	r := ask(t, k.c, tmuxctl.Cmd{"list-sessions", "-F", "#{session_name}"})
	assert.Equal(t, []string{"mine"}, r[0].Lines)
	r = ask(t, k.c, tmuxctl.Cmd{"display-message", "-p", "#{" + hosts.ServerVar + "}"})
	assert.Equal(t, []string{srv.id}, r[0].Lines)

	require.NoError(t, k.c.Pack(func(bool) {}))
	refused, _, _ := k.open(1, "theirs")
	assert.True(t, refused.Err)
	assert.Contains(t, refused.Error(), `has no session named "theirs" of its own: it shows a session of web`)
}

func TestAMirrorOfASessionThatIsNotThereFails(t *testing.T) {
	_, path := startServer(t)
	conn, err := Dial(path)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, WriteMessage(conn, Request{Op: OpControl, Target: "nothing"}))
	var resp Response
	require.NoError(t, NewReader(conn).Read(&resp))
	assert.Contains(t, resp.Error, "no session")
}
