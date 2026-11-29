package mux

import (
<<<<<<< HEAD
	"slices"
=======
>>>>>>> origin/master
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
<<<<<<< HEAD
	"github.com/wow-look-at-my/go-tmux/layout"
=======
>>>>>>> origin/master
)

func TestAPaneSharedWithAnotherSessionRunsOneProgramAtTheSmallerSize(t *testing.T) {
	m := newMux(t)
	a := newSession(t, m, SessionOptions{Name: "a", Cols: 100, Rows: 30})
	b := newSession(t, m, SessionOptions{Name: "b", Cols: 60, Rows: 20})
	p := m.ActivePane(a)
	require.NoError(t, m.SharePane(p, b, -1))
	assert.Equal(t, []int{1, 1}, windowPanes(m, b))
	assert.Same(t, p, m.ActivePane(b), "b shows the pane in a new window, in focus")
	assert.True(t, m.View(a).Panes[0].Shared)
	assert.Equal(t, [2]int{60, 20}, [2]int{p.Info().Cols, p.Info().Rows}, "the terminal fits the smaller place on screen")
	typeLine(m, b, "echo shared-$((3*3))")
	shows(t, m, a, "shared-9")

	m.SelectWindow(b, 0)
	assert.Equal(t, 100, p.Info().Cols, "with b's window off screen, the pane fits a's place")
	m.SelectWindow(b, 1)
	require.ErrorContains(t, m.SharePane(p, a, 0), "shows the pane already")
	require.ErrorContains(t, m.MovePane(p, b, 0), "more than one window")

	require.NoError(t, m.UnsharePane(b))
	assert.Equal(t, []int{1}, windowPanes(m, b), "the window that only showed the pane went")
	assert.False(t, m.View(a).Panes[0].Shared)
	assert.Equal(t, 100, p.Info().Cols)
	require.ErrorContains(t, m.UnsharePane(a), "only this window")
}

func TestASharedPaneOutlivesASessionThatShowsItAndLeavesWithItsProgram(t *testing.T) {
	m := newMux(t)
	a := newSession(t, m, SessionOptions{Name: "a"})
	b := newSession(t, m, SessionOptions{Name: "b"})
	p := m.ActivePane(a)
	require.NoError(t, m.SharePane(p, b, 0))
	assert.Equal(t, []int{2}, windowPanes(m, b), "the pane went beside b's own")

	m.KillSession(b)
	assert.False(t, m.View(a).Panes[0].Shared)
	typeLine(m, a, "echo alive-$((2*4))")
	shows(t, m, a, "alive-8")

	c := newSession(t, m, SessionOptions{Name: "c"})
	require.NoError(t, m.SharePane(p, c, -1))
	m.KillPane(a)
	require.Eventually(t, func() bool {
		_, err := m.Find("a")
		counts := windowPanes(m, c)
		return err != nil && len(counts) == 1
	}, wait, 5*time.Millisecond, "the program's end takes the pane out of every window")
}

<<<<<<< HEAD
func TestClosingAWindowLeavesASharedPaneRunningInTheOthers(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{Name: "a"})
	p := m.ActivePane(s)
	require.NoError(t, m.SharePane(p, s, -1))
	require.NoError(t, m.Split(s, layout.Columns, Spawn{}))
	assert.Equal(t, []int{1, 2}, windowPanes(m, s))

	m.KillWindow(s, 1)
	require.Eventually(t, func() bool { return slices.Equal(windowPanes(m, s), []int{1}) }, wait, 5*time.Millisecond,
		"the window went, with the pane that only it showed")
	assert.Same(t, p, m.ActivePane(s))
	assert.False(t, m.View(s).Panes[0].Shared)
	typeLine(m, s, "echo still-$((4+4))")
	shows(t, m, s, "still-8")
}

=======
>>>>>>> origin/master
func TestASharedPaneIsSavedOnceAndComesBackInEachWindow(t *testing.T) {
	m := newKeyedMux(t, &keyedHosts{})
	a, err := m.NewSession(SessionOptions{Name: "a", Spawn: Spawn{Host: "web"}})
	require.NoError(t, err)
	b, err := m.NewSession(SessionOptions{Name: "b", Spawn: Spawn{Host: "db"}})
	require.NoError(t, err)
	require.NoError(t, m.SharePane(m.ActivePane(a), b, -1))

	state := m.Save()
	require.Len(t, state.Sessions, 2)
	whole, shared := state.Sessions[0].Windows[0].Panes[0], state.Sessions[1].Windows[1].Panes[0]
	assert.True(t, shared.Shared)
	assert.Equal(t, whole.ID, shared.ID)
	assert.Empty(t, shared.Key, "a shared pane is written out whole once")

	hosts := &keyedHosts{}
	other := newKeyedMux(t, hosts)
	n, err := other.Restore(state, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Len(t, hosts.adopted, 2, "the shared program is taken back once")
	ra, err := other.Find("a")
	require.NoError(t, err)
	rb, err := other.Find("b")
	require.NoError(t, err)
	assert.Same(t, other.ActivePane(ra), other.ActivePane(rb))
	assert.True(t, other.View(rb).Panes[0].Shared)
}
