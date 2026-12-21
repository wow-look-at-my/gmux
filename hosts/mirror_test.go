package hosts

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// userSession starts a tmux session of the user's own on the test's server: panes side by side.
func userSession(t *testing.T, srv *tmuxtest.Server) {
	t.Helper()
	srv.Must("new-session", "-d", "-s", "work", "-x", "81", "-y", "20", "sh -c 'stty -echo; echo left-pane; exec cat'")
	srv.Must("split-window", "-h", "-t", "work", "sh -c 'echo right-pane; exec cat'")
}

// panesOf counts the panes tmux has in a session.
func panesOf(srv *tmuxtest.Server, session string) int {
	out, err := srv.Run("list-panes", "-s", "-t", session)
	if err != nil {
		return -1
	}
	return len(strings.Split(strings.TrimSpace(out), "\n"))
}

func TestAMirrorShowsATmuxSessionAsItIs(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)

		names, err := manager.Sessions("t")
		require.NoError(t, err)
		assert.Equal(t, []string{"work"}, names)
		assert.Equal(t, []string{"work"}, sessionsOn(srv), "a listing makes no session")

		s, err := manager.Mirror(m, "t", "work")
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(m.View(s).Panes) == 2 }, wait, tick, "tmux's two panes never showed")
		view := m.View(s)
		left, right := view.Panes[0].Pane, view.Panes[1].Pane
		shows(t, left, "left-pane")
		shows(t, right, "right-pane")
		assert.Equal(t, 0, view.Gutter)

		// Keys reach tmux's pane, and its output comes back.
		require.Eventually(t, func() bool { return left.Info().Link == mux.LinkUp }, wait, tick)
		left.Input([]byte("typed\r"))
		shows(t, left, "typed")

		// A split the user makes here is tmux's split.
		m.SelectPane(s, left)
		require.NoError(t, m.Split(s, layout.Rows, mux.Spawn{}))
		require.Eventually(t, func() bool { return panesOf(srv, "work") == 3 && len(m.View(s).Panes) == 3 }, wait, tick)

		// A pane killed on the host leaves here.
		srv.Must("kill-pane", "-t", "work:0.0")
		require.Eventually(t, func() bool { return len(m.View(s).Panes) == 2 }, wait, tick)

		// A window made on the host shows here.
		srv.Must("new-window", "-t", "work", "-n", "logs", "sh -c 'echo in-logs; exec cat'")
		require.Eventually(t, func() bool {
			info, _ := m.Info(s)
			return len(info.Windows) == 2 && info.Windows[1].Name == "logs"
		}, wait, tick)

		// Closing the mirror detaches. The session keeps running on the host.
		m.KillSession(s)
		require.True(t, m.Empty())
		require.Eventually(t, func() bool {
			out, _ := srv.Run("list-clients", "-t", "work")
			return strings.TrimSpace(out) == ""
		}, wait, tick, "the mirror's client never left")
		_, err = srv.Run("has-session", "-t", "work")
		assert.NoError(t, err)
	})
}

func TestEverySessionOfAHostShowsAtOnce(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		srv.Must("new-session", "-d", "-s", "logs", "sh -c 'echo in-logs; exec cat'")
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)

		made, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 2)
		var targets []string
		for _, info := range m.List() {
			assert.Equal(t, "t", info.Host)
			targets = append(targets, info.Target)
		}
		assert.ElementsMatch(t, []string{"work", "logs"}, targets)

		// A second ask shows only what came since.
		again, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		assert.Empty(t, again)
		srv.Must("new-session", "-d", "-s", "late", "cat")
		again, err = manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, again, 1)
		info, _ := m.Info(again[0])
		assert.Equal(t, "late", info.Target)
	})
}

func TestDisconnectingAHostClosesEverySessionItShowsAtOnce(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		srv.Must("new-session", "-d", "-s", "logs", "sh -c 'echo in-logs; exec cat'")
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)
		made, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 2)
		// A session of this server on the host stays: its program is this server's to keep.
		own, pane := remoteSession(t, m, "echo kept-here; exec cat")
		shows(t, pane, "kept-here")
		require.Eventually(t, func() bool { return manager.Status()[0].MirrorUp }, wait, tick)

		require.NoError(t, manager.Disconnect("t"))
		require.Len(t, m.List(), 1, "the sessions of the host are gone from here, all of them")
		assert.Equal(t, own.ID, m.List()[0].ID)
		require.Eventually(t, func() bool { return pane.Info().Link == mux.LinkWaiting }, wait, tick,
			"the pane never showed that its host is disconnected")
		require.Eventually(t, func() bool {
			out, _ := srv.Run("list-clients", "-F", "#{client_name}")
			return strings.TrimSpace(out) == ""
		}, wait, tick, "a client of this server stayed on the host")
		status := manager.Status()
		require.Len(t, status, 1)
		assert.Zero(t, status[0].Mirrors)
		assert.Empty(t, manager.Up())
		assert.Subset(t, sessionsOn(srv), []string{"work", "logs"}, "the sessions keep running on the host")

		// A connect shows them all again, and the program of this server is back.
		again, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		assert.Len(t, again, 2)
		require.Eventually(t, func() bool { return pane.Info().Link == mux.LinkUp }, wait, tick)
	})
}

func TestAMirrorEndsWithItsTmuxSession(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		m := newMux(t, newManager(t, srv, "one", 0))
		manager := newManager(t, srv, "two", 0)
		s, err := manager.Mirror(m, "t", "work")
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(m.View(s).Panes) == 2 }, wait, tick)
		srv.Must("kill-session", "-t", "work")
		require.Eventually(t, m.Empty, wait, tick, "the mirror outlived its tmux session")
	})
}

func TestTheStructureOfAGmuxHostNamesItsTabs(t *testing.T) {
	cells := layout.Cell{W: 80, H: 24, ID: 7}
	line := strings.Join([]string{"@1", "1", "0", tmuxctl.FormatLayout(cells), "", "1", "%7:%4,%7", "1", "", "work\tshop"}, "\t")
	panes := tmuxctl.Result{Lines: []string{"%7\t1\t@1", "%4\t0\t@1"}}
	st, numbers, err := structure([]tmuxctl.Result{{Lines: []string{line}}, panes}, true)
	require.NoError(t, err)
	assert.Equal(t, []int{7, 4}, numbers)
	assert.Equal(t, 1, st.Gutter)
	assert.Equal(t, 1, st.TabRows)
	require.Len(t, st.Windows, 1)
	assert.Equal(t, "work\tshop", st.Windows[0].Name, "the name is the last field, whatever it holds")
	assert.Equal(t, []mux.SavedStack{{Shown: 7, Tabs: []layout.ID{4, 7}}}, st.Windows[0].Stacks)

	// An older gmux says nothing of tabs, and its mirror has none.
	old := strings.Join([]string{"@1", "1", "0", tmuxctl.FormatLayout(cells), "", "1", "", "", "", "work"}, "\t")
	st, _, err = structure([]tmuxctl.Result{{Lines: []string{old}}, panes}, true)
	require.NoError(t, err)
	assert.Zero(t, st.TabRows)
	assert.Empty(t, st.Windows[0].Stacks)

	bad := strings.Join([]string{"@1", "1", "0", tmuxctl.FormatLayout(cells), "", "1", "%7", "1", "", "work"}, "\t")
	_, _, err = structure([]tmuxctl.Result{{Lines: []string{bad}}, panes}, true)
	assert.ErrorContains(t, err, "not the tabs of a place")

	// A gmux with tabs inside tabs says the whole layout of the window too.
	nested := strings.Join([]string{"@1", "1", "0", tmuxctl.FormatLayout(cells), "", "1", "", "1",
		`{"tabs":[{"id":4},{"id":-1,"ratio":0.5,"a":{"id":7},"b":{"id":9}}],"shown":1}`, "work"}, "\t")
	st, _, err = structure([]tmuxctl.Result{{Lines: []string{nested}}, panes}, true)
	require.NoError(t, err)
	require.NotNil(t, st.Windows[0].Tree)
	require.Len(t, st.Windows[0].Tree.Tabs, 2)
	assert.Equal(t, layout.ID(-1), st.Windows[0].Tree.Tabs[1].ID, "a group keeps the id its host gave it")
	torn := strings.Join([]string{"@1", "1", "0", tmuxctl.FormatLayout(cells), "", "1", "", "1", `{"tabs":`, "work"}, "\t")
	_, _, err = structure([]tmuxctl.Result{{Lines: []string{torn}}, panes}, true)
	assert.ErrorContains(t, err, "the layout is not read")
}

func TestAMirrorRefusesGmuxsOwnSession(t *testing.T) {
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	manager := newManager(t, srv, "one", 0)
	_, err := manager.Mirror(newMux(t, manager), "t", "gmux")
	require.ErrorContains(t, err, "gmux keeps its own programs in")
}
