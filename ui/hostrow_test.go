package ui

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml/input"
)

// end kills a session and gives the client its end, as the multiplexer does.
func (r *rig) end(s *mux.Session) {
	r.t.Helper()
	r.mux.KillSession(s)
	r.eventually(func() bool { _, alive := r.mux.Info(s); return !alive }, "the session never ended")
	r.send(endedMsg{session: s})
}

func TestASessionThatEndsGivesItsPlaceToTheNextTabOfItsHost(t *testing.T) {
	r := newRig(t, 100, 24)
	first := r.session
	second, err := r.mux.NewSession(mux.SessionOptions{Name: "second"})
	require.NoError(t, err)
	third, err := r.mux.NewSession(mux.SessionOptions{Name: "third"})
	require.NoError(t, err)

	r.clickOn(hostTabPrefix + strconv.Itoa(second.ID))
	require.Same(t, second, r.client.Session())
	r.end(second)
	assert.Same(t, third, r.client.Session(), "the next tab of the session row")

	r.frame()
	r.end(third)
	assert.Same(t, first, r.client.Session(), "the tab before it, with no tab after it")
}

func TestASessionThatEndsStaysOnItsHost(t *testing.T) {
	fake := &fakeHosts{names: []string{"web"}}
	r := newRigOn(t, 100, 24, mux.Config{Hosts: fake}, fake)
	r.frame()
	x, y := r.at(idNewGroup)
	r.rightClick(x, y)
	r.pick("Connect to web")
	r.eventually(func() bool { return len(r.mux.List()) == 3 }, "the host's sessions show")
	r.send(mirroredMsg{host: "web"})
	r.frame()

	r.clickOn(hostTabPrefix + sessionID(t, r, "work"))
	work := r.client.Session()
	r.end(work)
	info, ok := r.mux.Info(r.client.Session())
	require.True(t, ok)
	assert.Equal(t, "logs", info.Target, "the next session of the host, not a session of another host")

	r.frame()
	r.end(r.client.Session())
	assert.Same(t, r.session, r.client.Session(), "the next cell of the group row once the host has no session")
}

// rightClick presses the right button on a cell of the screen.
func (r *rig) rightClick(x, y int) {
	r.t.Helper()
	r.mouse(input.Press, input.ButtonRight, x, y)
}

// emptyGroupCell is a cell of the group row that no cell of a session and no button takes.
func (r *rig) emptyGroupCell() (x, y int) {
	r.t.Helper()
	plus, ok := r.client.View().UI().Target(idNewGroup)
	require.True(r.t, ok)
	x = plus.Rect.X + plus.Rect.W + 3
	require.Equal(r.t, "bar-groups", r.client.hit(x, 0))
	return x, 0
}

func TestARightClickOnTheEmptyGroupRowConnectsToAHost(t *testing.T) {
	fake := &fakeHosts{names: []string{"web", "db"}}
	r := newRigOn(t, 100, 24, mux.Config{Hosts: fake}, fake)
	r.frame()

	r.rightClick(r.emptyGroupCell())
	require.Equal(t, "menu", r.client.overlay())
	labels := r.menuLabels()
	assert.Equal(t, "New session", labels[0])
	assert.Contains(t, labels, "Connect to web")
	assert.Contains(t, labels, "Connect to db")
	assert.Contains(t, labels, "Connect to a host…")
	r.keys("esc")

	x, y := r.at(idNewGroup)
	r.rightClick(x, y)
	require.Equal(t, "menu", r.client.overlay(), "the cell that makes a session has the menu of the row")
	r.pick("Connect to web")
	r.eventually(func() bool { return len(r.mux.List()) == 3 }, "the host's sessions show")
	r.send(mirroredMsg{host: "web"})
	r.frame()

	// The host is one group. Its row has a tab for each of its sessions, and the window row is under that.
	lines := r.lines()
	assert.Contains(t, lines[0], " local ")
	assert.Equal(t, 1, strings.Count(lines[0], "web"), "the sessions of a host have one cell: %q", lines[0])
	assert.NotContains(t, lines[0], "work")
	assert.Equal(t, " work  logs", strings.TrimRight(lines[1], " "))
	assert.Contains(t, lines[2], "1:", "the windows of the session on screen")
	assert.Equal(t, 3, r.client.top())
	info, _ := r.mux.Info(r.client.Session())
	assert.Equal(t, "work", info.Target)

	// A tab of the host's row shows its session.
	r.clickOn(hostTabPrefix + sessionID(t, r, "logs"))
	info, _ = r.mux.Info(r.client.Session())
	assert.Equal(t, "logs", info.Target)

	// The cell of the host comes back to the session it showed last.
	r.clickOn(groupPrefix + sessionID(t, r, "main"))
	assert.Equal(t, 2, r.client.top(), "a session of this machine has no row of a host")
	assert.Equal(t, 1, strings.Count(r.groupRow(), "web"))
	r.clickOn(groupPrefix + sessionID(t, r, "work"))
	info, _ = r.mux.Info(r.client.Session())
	assert.Equal(t, "logs", info.Target)
}

// sessionID is the id of the session with a name, as a cell's id has it.
func sessionID(t *testing.T, r *rig, name string) string {
	t.Helper()
	for _, info := range r.mux.List() {
		if info.Name == name {
			return strconv.Itoa(info.ID)
		}
	}
	require.Fail(t, "no session "+name)
	return ""
}

func TestARightClickOnAnotherSessionOpensItsMenu(t *testing.T) {
	r := newRig(t, 100, 16)
	other, err := r.mux.NewSession(mux.SessionOptions{Name: "other"})
	require.NoError(t, err)
	info, _ := r.mux.Info(other)
	id := strconv.Itoa(info.ID)

	x, y := r.at(hostTabPrefix + id)
	r.rightClick(x, y)
	require.Equal(t, "menu", r.client.overlay())
	assert.Equal(t, []string{"Show", "Rename…", "Move left", "Move right", "End this session"}, r.menuLabels())
	assert.Same(t, r.session, r.client.Session(), "the menu of a session does not show it")

	r.pick("Move left")
	assert.Equal(t, "other", r.mux.List()[0].Name)

	x, y = r.at(hostTabPrefix + id)
	r.rightClick(x, y)
	r.pick("Rename…")
	require.Equal(t, "prompt", r.client.overlay())
	r.keys("2", "enter")
	assert.Equal(t, "other2", r.mux.List()[0].Name)

	x, y = r.at(hostTabPrefix + id)
	r.rightClick(x, y)
	r.pick("Show")
	assert.Same(t, other, r.client.Session())
}
