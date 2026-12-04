package hosts

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// leave starts a program under a first manager, then lets go of it the way a server killed with --keep-remote
// does. It returns the state that server saved.
func leave(t *testing.T, srv *tmuxtest.Server, owner string) mux.State {
	t.Helper()
	first := New(Options{Registry: tmuxRegistry(srv), Owner: owner, Scrollback: 2000, Logf: t.Logf})
	m := mux.New(mux.Config{Shell: "/bin/sh", Scrollback: 2000, Hosts: first})
	_, p := remoteSession(t, m, "stty -echo; echo before; exec cat")
	shows(t, p, "before")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	state := m.Save()
	m.Release()
	require.Eventually(t, m.Empty, wait, tick)
	first.Shutdown(time.Second)
	require.Contains(t, tagged(srv), owner+"/", "a released program keeps running on its host")
	return state
}

func tmuxRegistry(srv *tmuxtest.Server) func() (Registry, error) {
	return func() (Registry, error) {
		return Registry{Hosts: []Host{{Name: "t", Kind: "local", Tmux: srv.Tmux()}}}, nil
	}
}

func TestANewServerTakesBackAProgramByItsKey(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		state := leave(t, srv, "one")
		require.Len(t, state.Sessions, 1)

		second := newManager(t, srv, "one", 0)
		m := newMux(t, second)
		second.Hold()
		n, err := m.Restore(state, nil)
		second.Resume()
		require.NoError(t, err)
		require.Equal(t, 1, n)
		s, err := m.Find(state.Sessions[0].Name)
		require.NoError(t, err)
		p := m.ActivePane(s)
		shows(t, p, "before")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		p.Input([]byte("after\r"))
		shows(t, p, "after")
		assert.Equal(t, 1, strings.Count(tagged(srv), "one/"), "the program came back, and no second one started")
	})
}

func TestAProgramWhoseWindowIsGoneLeavesItsPane(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		state := leave(t, srv, "one")
		windows, err := srv.Run("list-windows", "-a", "-F", "#{window_id} #{@gmux}")
		require.NoError(t, err)
		for _, line := range strings.Split(windows, "\n") {
			if id, tag, _ := strings.Cut(line, " "); strings.HasPrefix(tag, "one/") {
				_, err := srv.Run("kill-window", "-t", id)
				require.NoError(t, err)
			}
		}
		m := newMux(t, newManager(t, srv, "one", 0))
		n, err := m.Restore(state, nil)
		require.NoError(t, err)
		require.Equal(t, 1, n)
		require.Eventually(t, m.Empty, wait, tick, "the host has no window for the program, so its pane leaves")
	})
}

func TestAWindowNoPaneHoldsComesBackAsAnOrphan(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		leave(t, srv, "one")
		found := make(chan []mux.Orphan, 1)
		second := New(Options{
			Registry: tmuxRegistry(srv), Owner: "one", Scrollback: 2000, Logf: t.Logf,
			Orphans: func(host string, orphans []mux.Orphan) {
				assert.Equal(t, "t", host)
				found <- orphans
			},
		})
		t.Cleanup(func() { second.Shutdown(time.Second) })
		m := newMux(t, second)
		require.NoError(t, second.Connect("t"))
		var orphans []mux.Orphan
		select {
		case orphans = <-found:
		case <-time.After(wait):
			t.Fatal("the manager never told of the window no pane holds")
		}
		require.Len(t, orphans, 1)
		assert.Equal(t, 60, orphans[0].Cols)

		s, err := m.AdoptOrphans("t", orphans, nil)
		require.NoError(t, err)
		p := m.ActivePane(s)
		shows(t, p, "before")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		p.Input([]byte("adopted\r"))
		shows(t, p, "adopted")
	})
}

func TestAPendingKillOutlivesTheServer(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		state := leave(t, srv, "one")
		key := state.Sessions[0].Windows[0].Panes[0].Key
		second := newManager(t, srv, "one", 0)
		second.Hold()
		require.NoError(t, second.KillLater("t", key))
		assert.Equal(t, map[string][]string{"t": {key}}, second.PendingKills())
		second.Resume()
		require.Eventually(t, func() bool { return !strings.Contains(tagged(srv), "one/") }, wait, tick,
			"the next connect ends the program")
		holds(t, srv, nil, "with the last end delivered, the keeper session goes")
		require.Eventually(t, func() bool { return len(second.Status()) == 0 }, wait, tick)
	})
}
