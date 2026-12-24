package hosts

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// standing is what a tmux server holds that no connection of gmux may change. This covers the server itself, and
// each window with its session, its name and the process of its pane.
func standing(srv *tmuxtest.Server) string {
	out, _ := srv.Run("list-windows", "-a", "-F", "#{pid} #{start_time} #{session_name} #{window_id} #{pane_pid}")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// controlClients counts the control clients on a tmux server.
func controlClients(srv *tmuxtest.Server) int {
	out, _ := srv.Run("list-clients", "-F", "#{client_control_mode}")
	return strings.Count(out, "1")
}

// usersGmux makes a session of the user's that looks like the session a gmux
// before this kept. It has the name gmux, an anchor window, shells and a
// program.
func usersGmux(t *testing.T, srv *tmuxtest.Server) {
	t.Helper()
	srv.Must("new-session", "-d", "-s", "gmux", "-n", "gmux", "-x", "80", "-y", "20", srv.Bin, "wait-for", "gmux-anchor")
	for i := 0; i < 3; i++ {
		srv.Must("new-window", "-d", "-t", "=gmux:", "-n", "bash", "sh -c 'exec cat'")
	}
	srv.Must("new-window", "-d", "-t", "=gmux:", "-n", "job", "sh -c 'stty -echo; echo job-runs; exec cat'")
}

// windowsOf names the windows a session of the multiplexer shows.
func windowsOf(m *mux.Mux, s *mux.Session) []string {
	info, _ := m.Info(s)
	names := make([]string, 0, len(info.Windows))
	for _, w := range info.Windows {
		names = append(names, w.Name)
	}
	return names
}

func TestASessionOfTheUsersNamedGmuxShowsWholeWithoutItsAnchor(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		usersGmux(t, srv)
		before := standing(srv)
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)

		names, err := manager.Sessions("t")
		require.NoError(t, err)
		assert.Equal(t, []string{"gmux"}, names, "the session is the user's, whatever its name")
		made, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 1, "the host shows as one session, with nobody naming it")
		require.Eventually(t, func() bool { return len(windowsOf(m, made[0])) == 4 }, wait, tick,
			"the windows shown are %q", windowsOf(m, made[0]))
		assert.Equal(t, []string{"bash", "bash", "bash", "job"}, windowsOf(m, made[0]),
			"each window of the user shows one time, and the anchor is no tab")
		assert.Len(t, m.List(), 1, "nothing shows a second time in a session of its own")
		assert.Equal(t, before, standing(srv), "showing the session changed nothing of it")
		assert.Equal(t, []string{"gmux"}, sessionsOn(srv), "the user's own tmux sees the sessions it saw before")
	})
}

func TestAWindowShowsOneTimeWhicheverServerTaggedIt(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		srv.Must("new-session", "-d", "-s", "work", "-n", "plain", "-x", "80", "-y", "20", "sh -c 'exec cat'")
		srv.Must("new-window", "-d", "-t", "=work:", "-n", "theirs", "sh -c 'exec cat'")
		srv.Must("set-option", "-w", "-t", "=work:theirs", "@gmux", "two/0123456789ab")
		srv.Must("new-window", "-d", "-t", "=work:", "-n", "ours", "sh -c 'stty -echo; echo ours-runs; exec cat'")
		srv.Must("set-option", "-w", "-t", "=work:ours", "@gmux", "one/abcdef012345")
		// The anchor of another server has its mark, and no name says what it is.
		srv.Must("new-window", "-d", "-t", "=work:", "-n", "notes", "sh -c 'exec cat'")
		srv.Must("set-option", "-w", "-t", "=work:notes", "@gmux_internal", "1")
		before := standing(srv)
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)

		made, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 1)
		view := made[0]
		require.Eventually(t, func() bool { return len(windowsOf(m, view)) == 3 }, wait, tick, "the windows shown are %q", windowsOf(m, view))
		assert.Equal(t, []string{"plain", "theirs", "ours"}, windowsOf(m, view),
			"a window another server tagged shows, and so does one of this server that no pane holds. A window with the mark of gmux's own does not")

		// A pane of this server takes its program back. The mirror then leaves that window to the pane.
		options := func() string {
			out, _ := srv.Run("show-options", "-t", "work")
			return out
		}
		set := options()
		rec := &recorder{}
		b, err := manager.Adopt("t", "abcdef012345", mux.RemoteSpawn{Cols: 60, Rows: 20}, rec)
		require.NoError(t, err)
		says(t, rec, "ours-runs")
		assert.Equal(t, set, options(), "the session is the user's, and the keeper in it sets none of its options")
		require.Eventually(t, func() bool { return len(windowsOf(m, view)) == 2 }, wait, tick, "the windows shown are %q", windowsOf(m, view))
		assert.Equal(t, []string{"plain", "theirs"}, windowsOf(m, view), "the program shows in its pane, and nowhere a second time")
		assert.Equal(t, []string{"work"}, sessionsOn(srv), "the keeper made no session beside the one that holds its program")
		pids := func(text string) string {
			var out []string
			for _, line := range strings.Split(text, "\n") {
				fields := strings.Fields(line)
				out = append(out, fields[0]+" "+fields[len(fields)-1])
			}
			return strings.Join(out, "\n")
		}
		assert.Equal(t, pids(before), pids(standing(srv)), "every process is the one that ran before")
		b.Release()
	})
}

func TestAViewOfASessionClosesAloneAndItsHostStays(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		srv.Must("new-session", "-d", "-s", "logs", "sh -c 'echo in-logs; exec cat'")
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)
		_, pane := remoteSession(t, m, "stty -echo; echo kept-here; exec cat")
		shows(t, pane, "kept-here")
		made, err := manager.Follow(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 2)
		require.Eventually(t, func() bool { return manager.Status()[0].Mirrors == 2 && manager.Status()[0].MirrorUp }, wait, tick)
		before := standing(srv)

		var logs *mux.Session
		for _, s := range made {
			if info, _ := m.Info(s); info.Target == "logs" {
				logs = s
			}
		}
		require.NotNil(t, logs)
		m.KillSession(logs)
		require.Eventually(t, func() bool { return manager.Status()[0].Mirrors == 1 }, wait, tick, "the view never closed")
		assert.Equal(t, before, standing(srv), "the session, its windows and its programs are as they were on the host")
		require.Eventually(t, func() bool { return pane.Info().Link == mux.LinkUp }, wait, tick)
		assert.Equal(t, []string{"t"}, manager.Up(), "the host is still connected")
		pane.Input([]byte("still-here\r"))
		shows(t, pane, "still-here")

		// The view stays closed while the host keeps the session, and a connect shows it again.
		again, err := manager.Follow(m, "t")
		require.NoError(t, err)
		assert.Empty(t, again, "a look nobody asked for brought the closed view back")
		all, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, all, 1)
		info, _ := m.Info(all[0])
		assert.Equal(t, "logs", info.Target)
	})
}

// mirrorsOf lists the sessions of a host that the multiplexer shows, by the name each has on the host.
func mirrorsOf(m *mux.Mux, host string) []string {
	var targets []string
	for _, info := range m.List() {
		if info.Host == host {
			targets = append(targets, info.Target)
		}
	}
	sort.Strings(targets)
	return targets
}

func TestAViewFollowsItsSessionThroughARenameAndADrop(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		manager := newManager(t, srv, "one", 100*time.Millisecond)
		m := newMux(t, manager)
		made, err := manager.Follow(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 1)
		view := made[0]
		require.Eventually(t, func() bool { return len(m.View(view).Panes) == 2 }, wait, tick)
		before := standing(srv)

		srv.Must("rename-session", "-t", "=work", "renamed")
		require.Eventually(t, func() bool { return len(mirrorsOf(m, "t")) == 1 && mirrorsOf(m, "t")[0] == "renamed" }, wait, tick,
			"the view never took the new name: %q", mirrorsOf(m, "t"))
		info, _ := m.Info(view)
		assert.Equal(t, "renamed", info.Name)

		// The connection drops. The next one attaches to the session by the name it has now.
		baseline := controlClients(srv)
		require.Positive(t, srv.KillControlClients())
		require.Eventually(t, func() bool {
			panes := m.View(view).Panes
			return len(panes) == 2 && panes[0].Pane.Info().Link == mux.LinkUp && controlClients(srv) == baseline
		}, wait, tick, "the view never came back")
		shows(t, m.View(view).Panes[0].Pane, "left-pane")
		again, err := manager.Follow(m, "t")
		require.NoError(t, err)
		assert.Empty(t, again, "the session showed a second time under its new name")
		assert.Equal(t, []string{"renamed"}, mirrorsOf(m, "t"))
		assert.Equal(t, strings.ReplaceAll(before, " work ", " renamed "), standing(srv), "the windows and the programs are the ones from before")
	})
}

func TestAViewOfASessionRenamedWhileItsLinkWasDownIsNoStaleTab(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		manager := newManager(t, srv, "one", 500*time.Millisecond)
		m := newMux(t, manager)
		made, err := manager.Follow(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 1)
		require.Eventually(t, func() bool { return len(m.View(made[0]).Panes) == 2 }, wait, tick)
		before := standing(srv)

		// The session takes a new name while no connection is there to hear of it.
		require.Positive(t, srv.KillControlClients())
		srv.Must("rename-session", "-t", "=work", "renamed")
		require.Eventually(t, func() bool { return len(mirrorsOf(m, "t")) == 0 }, wait, tick,
			"the view of a session the host no longer has by that name stayed: %q", mirrorsOf(m, "t"))
		require.Eventually(t, func() bool {
			_, err := manager.Follow(m, "t")
			return err == nil && len(mirrorsOf(m, "t")) == 1 && mirrorsOf(m, "t")[0] == "renamed"
		}, wait, tick, "the session never showed under its new name: %q", mirrorsOf(m, "t"))
		assert.Equal(t, strings.ReplaceAll(before, " work ", " renamed "), standing(srv))
	})
}

func TestADropAndAReconnectLeaveEveryProgramAndEveryTabAsItWas(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		usersGmux(t, srv)
		manager := newManager(t, srv, "one", 100*time.Millisecond)
		m := newMux(t, manager)
		_, pane := remoteSession(t, m, "echo typed-so-far; exec cat")
		shows(t, pane, "typed-so-far")
		made, err := manager.Follow(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 1)
		view := made[0]
		require.Eventually(t, func() bool { return len(windowsOf(m, view)) == 4 }, wait, tick)
		// Text that is typed and not sent is the program's own state: it stays because the program stays.
		pane.Input([]byte("half a line"))
		shows(t, pane, "half a line")
		before, clients, sessions := standing(srv), controlClients(srv), sessionsOn(srv)

		for round := 0; round < 3; round++ {
			since := pane.Info().Since
			require.Positive(t, srv.KillControlClients())
			require.Eventually(t, func() bool {
				info := pane.Info()
				return info.Link == mux.LinkUp && info.Since.After(since) && controlClients(srv) == clients
			}, wait, tick, "round %d: the links never came back, or a client was left over", round)
			assert.Equal(t, before, standing(srv), "round %d: a process or a window changed", round)
			assert.Equal(t, sessions, sessionsOn(srv), "round %d", round)
			assert.Equal(t, []string{"bash", "bash", "bash", "job"}, windowsOf(m, view), "round %d", round)
			assert.Len(t, m.List(), 2, "round %d: a view showed a second time", round)
		}
		shows(t, pane, "half a line")
		pane.Input([]byte(" and its end\r"))
		shows(t, pane, "half a line and its end")

		// The host is disconnected whole and connected again.
		require.NoError(t, manager.Disconnect("t"))
		require.Eventually(t, func() bool { return controlClients(srv) == 0 }, wait, tick)
		assert.Equal(t, before, standing(srv))
		again, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, again, 1)
		require.Eventually(t, func() bool { return pane.Info().Link == mux.LinkUp && len(windowsOf(m, again[0])) == 4 }, wait, tick)
		assert.Equal(t, before, standing(srv))
		assert.Equal(t, clients, controlClients(srv), "no client of gmux is left over")
	})
}

func TestTheSessionsOfATmuxAreTheOnesWithAWindowOfTheUsers(t *testing.T) {
	held := func(tag string) bool { return tag == "one/abc" }
	windows := []string{
		"k 1 w gmux-one-41", "k 0 wone/abc gmux-one-41",
		"- 1 w gmux", "- 0 w gmux", "- 0 wtwo/def gmux",
		"- 0 wone/abc mine", "- 1 w mine",
		"- 0 w a name with spaces", "- 0 w a name with spaces",
		"- 0 wone/zzz kept", "torn",
	}
	assert.Equal(t, []string{"gmux", "a name with spaces", "kept"}, tmuxNames(windows, held),
		"a session shows once. A session a server marked does not. Neither does one with nothing but an anchor and a window a pane holds")
	assert.Equal(t, []string{"gmux", "mine", "a name with spaces", "kept"}, tmuxNames(windows, nil))
}

func TestAMirrorLeavesOutTheWindowsThatAreNotTheUsersToSee(t *testing.T) {
	cells := tmuxctl.FormatLayout(layout.Cell{W: 80, H: 20, ID: 1})
	line := func(id, inner, tag, name string) string {
		return strings.Join([]string{id, "0", "0", cells, inner, tag, name}, "\t")
	}
	windows := tmuxctl.Result{Lines: []string{
		line("@1", "1", "", "gmux"), line("@2", "0", "", "bash"), line("@3", "0", "two/def", "theirs"),
		line("@4", "0", "one/abc", "held"), line("@5", "0", "one/zzz", "tab\tin its name"),
	}}
	panes := tmuxctl.Result{Lines: []string{"%1\t1\t@1"}}
	st, _, err := structure([]tmuxctl.Result{windows, panes}, false, func(tag string) bool { return tag == "one/abc" })
	require.NoError(t, err)
	var names []string
	for _, w := range st.Windows {
		names = append(names, w.Name)
	}
	assert.Equal(t, []string{"bash", "theirs", "tab\tin its name"}, names)
}
