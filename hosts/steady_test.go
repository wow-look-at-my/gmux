package hosts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

func TestAKeeperThatGoesSilentEndsNoProgramWithAConnectionOfItsOwn(t *testing.T) {
	term, err := pty.Start(pty.Command{Path: "/bin/sh", Args: []string{"-c", "exec cat"}, Cols: 80, Rows: 24})
	require.NoError(t, err)
	w := &raw{pty: term}
	t.Cleanup(w.end)
	w.lost()
	select {
	case <-term.Done():
		t.Fatal("a keeper that stopped answering ended a program whose own connection stands")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestAMirrorOnAChannelHearsWithTheConnectionThatCarriesIt(t *testing.T) {
	keeper, rider := &host{}, &host{}
	keeper.heard.Store(int64(5 * time.Second))
	rider.heard.Store(int64(2 * time.Second))
	assert.Equal(t, 2*time.Second, rider.lastHeard(), "a mirror with a link of its own hears for itself")
	rider.carrier, rider.riding = keeper, &ride{}
	assert.Equal(t, 5*time.Second, rider.lastHeard(), "the output of another pane on the connection proves the connection")
	assert.Equal(t, 5*time.Second, keeper.lastHeard())
	assert.Less(t, sinceStart(), time.Hour, "the clock of a connection starts with the process, so a step of the wall clock moves nothing")
}

func TestAHostBehindAJumpHostIsKnownFromTheUsersConfig(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(config, []byte(
		"Host near\n  HostName 127.0.0.1\nHost far\n  HostName 127.0.0.1\n  ProxyJump near\n"+
			"Host piped\n  HostName 127.0.0.1\n  ProxyCommand cat\nHost plain\n  HostName 127.0.0.1\n  ProxyJump none\n"+
			"Host slow\n  ConnectTimeout 40\nHost menu\n  RemoteCommand top\n"), 0o600))
	ssh := []string{"ssh", "-F", config}
	for name, want := range map[string]link.Config{
		"near": {}, "far": {Proxied: true}, "piped": {Proxied: true}, "plain": {}, "slow": {Timed: true}, "menu": {Command: true},
	} {
		says, ok := sshConfig(link.Transport{Kind: "ssh", Dest: name, SSH: ssh})
		assert.True(t, ok, name)
		assert.Equal(t, want, says, name)
	}
	_, ok := sshConfig(link.Transport{Kind: "ssh", Dest: "far", SSH: []string{filepath.Join(t.TempDir(), "no-ssh")}})
	assert.False(t, ok, "an ssh that gives no answer says nothing of a proxy")

	// A socket path has a small limit, so the directory is short.
	control, err := os.MkdirTemp("", "gm")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(control) })
	m := New(Options{ControlDir: control})
	// The host of a link is made under the locks of the multiplexer, so nothing asks ssh then.
	first := m.mastered(Host{Name: "far", SSH: ssh}).Transport()
	assert.False(t, first.Config.Proxied, "ssh was asked while the host was made")
	require.NotNil(t, first.Probe)
	assert.Contains(t, strings.Join(first.Command([]string{"true"}), " "), "ControlMaster=auto")
	// The try that connects asks.
	assert.True(t, first.Probe().Proxied, "the sign-in at the jump host can wait for a person")
	assert.True(t, m.mastered(Host{Name: "far", SSH: ssh}).Transport().Config.Proxied, "the next host of that name starts from the last answer")
	near := m.mastered(Host{Name: "near", SSH: ssh}).Transport()
	assert.False(t, near.Probe().Proxied)

	// The answer is not for good: the config can change, or pick a jump host by the network of the moment.
	require.NoError(t, os.WriteFile(config, []byte("Host far\n  HostName 127.0.0.1\n"), 0o600))
	assert.True(t, first.Probe().Proxied, "an answer stands for a short time, so a link that tries every second does not ask every second")
	m.gateMu.Lock()
	for key, answer := range m.owned {
		answer.at = answer.at.Add(-2 * configFresh)
		m.owned[key] = answer
	}
	m.gateMu.Unlock()
	assert.False(t, first.Probe().Proxied, "ssh is asked again once the answer is old")

	// An ssh that gives no answer leaves the last one.
	broken := m.mastered(Host{Name: "far", SSH: []string{filepath.Join(t.TempDir(), "no-ssh")}}).Transport()
	assert.False(t, broken.Probe().Proxied)
}

func TestTwoNamesOfOneMachineDoNotTakeEachOtherOffTheirSession(t *testing.T) {
	m := &Manager{hosts: map[string]*host{}}
	box, alias, other := &host{m: m, seat: "box\x001\x00/tmp/s\x00$0"}, &host{m: m, seat: "box\x001\x00/tmp/s\x00$0"}, &host{m: m, seat: "db\x007\x00/tmp/s\x00$0"}
	m.hosts["box"], m.hosts["alias"], m.hosts["db"] = box, alias, other
	assert.False(t, m.lone(box), "another keeper of this server sits in the same session")
	assert.False(t, m.lone(alias))
	assert.True(t, m.lone(other))
	assert.True(t, m.lone(&host{m: m}), "a keeper that was nowhere yet is alone")

	alone := strings.Join(autoKeeper("gmux", "one", 0, nil, true, false), " ")
	both := strings.Join(autoKeeper("gmux", "one", 0, nil, false, false), " ")
	assert.Contains(t, alone, `attach-session -d -t "$ts"`, "a keeper alone in its session takes off a client a lost connection left")
	assert.NotContains(t, both, "attach-session -d")
	named := strings.Join(tmuxKeeper([]string{"tmux"}, "gmux", "one", nil, false), " ")
	assert.NotContains(t, named, "attach-session -d")
	assert.Contains(t, strings.Join(tmuxKeeper([]string{"tmux"}, "gmux", "one", nil, true), " "), "attach-session -d")
}

// A tmux.conf of the user's can end a session that has no client, and the server with it. The keeper makes its
// session before any client is in it.
func TestAKeeperStartsWhereTheUsersConfEndsWhatHasNoClient(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		// A socket path has a small limit, so the directory is short.
		dir, err := os.MkdirTemp("", "tm")
		require.NoError(t, err)
		home := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(home, ".tmux.conf"),
			[]byte("set -g destroy-unattached on\nset -s exit-unattached on\n"), 0o600))
		path, _ := farPath(t, map[string]string{"tmux": `exec ` + shQuote(bin) + ` "$@"`})
		outsideBinDirs(t)
		env := []string{"PATH=" + path, "HOME=" + home, "TMUX_TMPDIR=" + dir, "XDG_RUNTIME_DIR=" + t.TempDir(), "TMPDIR=" + t.TempDir()}
		tmux := func(args ...string) (string, error) {
			cmd := exec.Command(bin, append([]string{"-L", ownSocket}, args...)...)
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			return strings.TrimSpace(string(out)), err
		}
		t.Cleanup(func() {
			_, _ = tmux("kill-server")
			os.RemoveAll(dir)
		})

		keeper := autoKeeper("gmux", "one", 0, nil, true, false)
		run := func() string {
			cmd := exec.Command(filepath.Join(path, keeper[0]), keeper[1:]...)
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "the keeper never started: %s", out)
			return string(out)
		}
		assert.Contains(t, run(), "%begin", "the keeper speaks control mode in its session")
		// The keeper's client had nothing to read and left. Its session and its server stay.
		marks, err := tmux("list-windows", "-a", "-F", "#{session_id} #{@gmux_keeper} #{@gmux_internal}")
		require.NoError(t, err, "the server of the keeper went with its client: %s", marks)
		id, said, _ := strings.Cut(marks, " ")
		assert.Equal(t, "one 1", said, "the session has its mark from the moment it is there")

		run()
		again, err := tmux("list-sessions", "-F", "#{session_id}")
		require.NoError(t, err, "%s", again)
		assert.Equal(t, id, again, "the next keeper finds that session, and makes no other")
	})
}

// A tmux newer than its server says so and ends with no failure. That is no empty listing.
func TestAServerTooOldForTheTmuxOfAHostIsNoHostWithoutPrograms(t *testing.T) {
	tooOld := `case "$*" in -V) echo tmux 3.8;; *list-windows*) echo "server version is too old for client" >&2; exit 0;; *) exit 1;; esac`
	path, said := farPath(t, map[string]string{"tmux": tooOld, "gmux": farGmux})
	outsideBinDirs(t)
	keeper := autoKeeper("gmux", "one", 0, []string{"abc"}, true, false)
	cmd := exec.Command(filepath.Join(path, keeper[0]), keeper[1:]...)
	cmd.Env = []string{"PATH=" + path, "HOME=" + t.TempDir(), "TMUX_TMPDIR=" + t.TempDir(), "XDG_RUNTIME_DIR=" + t.TempDir(), "TMPDIR=" + t.TempDir()}
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "a tmux that cannot read its server was taken for one with no program: %s", out)
	calls, _ := os.ReadFile(said)
	assert.NotContains(t, string(calls), "gmux server control", "the program this server runs there is still in that tmux")
	assert.NotContains(t, string(calls), "new-session", "no second session is made beside the one that cannot be read")
}

// The user's own server is asked only for a program a pane holds. Its failure is not the failure of this server's.
func TestTheUsersServerThatFailsDoesNotCostAHostItsTmux(t *testing.T) {
	// This tmux serves the socket of this server, and not the user's.
	fussy := `case "$*" in -V) echo tmux 3.4;; *"-L gmux-one new-session"*) echo '$3';; *"-L gmux-one "*list-windows*) echo "no server running on /tmp/x" >&2; exit 1;; ` +
		`*"-L gmux-one "*) exit 0;; *list-windows*) echo "server exited unexpectedly" >&2; exit 1;; *) exit 1;; esac`
	path, said := farPath(t, map[string]string{"tmux": fussy})
	outsideBinDirs(t)
	keeper := autoKeeper("gmux", "one", 0, nil, true, false)
	cmd := exec.Command(filepath.Join(path, keeper[0]), keeper[1:]...)
	cmd.Env = []string{"PATH=" + path, "HOME=" + t.TempDir(), "TMUX_TMPDIR=" + t.TempDir(), "XDG_RUNTIME_DIR=" + t.TempDir(), "TMPDIR=" + t.TempDir()}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	calls, _ := os.ReadFile(said)
	assert.Contains(t, string(calls), "tmux -L gmux-one new-session -d", "the keeper makes its session in the tmux that serves it: %s", out)
	assert.NotContains(t, string(calls), "tmux -L default list-windows", "with no program to find, the user's server is not asked")
	assert.NotContains(t, string(out), bareMark, "the host has a tmux, so nothing keeps its programs with script")
}

func TestAViewTheUserClosedStaysClosedThroughADrop(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		srv.Must("new-session", "-d", "-s", "logs", "sh -c 'echo in-logs; exec cat'")
		manager := newManager(t, srv, "one", 100*time.Millisecond)
		m := newMux(t, manager)
		// The host is connected, and one view closes before any look at the host.
		made, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 2)
		for _, s := range made {
			if info, _ := m.Info(s); info.Target == "logs" {
				m.KillSession(s)
			}
		}
		require.Eventually(t, func() bool { return manager.Status()[0].Mirrors == 1 && manager.Status()[0].MirrorUp }, wait, tick)
		again, err := manager.Follow(m, "t")
		require.NoError(t, err)
		assert.Empty(t, again, "a view closed before the first look came back")

		// The connection drops. The server still follows the host while its link tries again.
		require.Positive(t, srv.KillControlClients())
		assert.Contains(t, manager.Linked(), "t", "a host whose link tries again is still one this server has a link to")
		manager.Followed(manager.Linked())
		require.Eventually(t, func() bool { return manager.Status()[0].MirrorUp }, wait, tick)
		again, err = manager.Follow(m, "t")
		require.NoError(t, err)
		assert.Empty(t, again, "the closed view came back after a drop")
		assert.Equal(t, []string{"work"}, mirrorsOf(m, "t"))

		// A host the user disconnects is forgotten, and a connect shows all it has.
		require.NoError(t, manager.Disconnect("t"))
		require.Eventually(t, func() bool { return len(manager.Linked()) == 0 }, wait, tick)
	})
}

func TestAViewWhoseClientAnotherProgramMovedShowsItsOwnSessionAgain(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		srv.Must("new-session", "-d", "-s", "logs", "sh -c 'echo in-logs; exec cat'")
		manager := newManager(t, srv, "one", 100*time.Millisecond)
		m := newMux(t, manager)
		s, err := manager.Mirror(m, "t", "work")
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(m.View(s).Panes) == 2 && m.View(s).Panes[0].Pane.Info().Link == mux.LinkUp }, wait, tick)
		before := standing(srv)

		// A switch-client on the host moves the client of the view to another session. Its own session is there.
		client, err := srv.Run("list-clients", "-t", "=work", "-F", "#{client_name}")
		require.NoError(t, err)
		client, _, _ = strings.Cut(strings.TrimSpace(client), "\n")
		require.NotEmpty(t, client)
		since := m.View(s).Panes[0].Pane.Info().Since
		srv.Must("switch-client", "-c", client, "-t", "=logs")
		require.Eventually(t, func() bool {
			info, alive := m.Info(s)
			if !alive || info.Target != "work" {
				return false
			}
			panes := m.View(s).Panes
			return len(panes) == 2 && panes[0].Pane.Info().Link == mux.LinkUp && panes[0].Pane.Info().Since.After(since)
		}, wait, tick, "the view never showed its own session again: %q", mirrorsOf(m, "t"))
		assert.Equal(t, []string{"work"}, mirrorsOf(m, "t"), "the view is still the one of its session, and no other")
		shows(t, m.View(s).Panes[0].Pane, "left-pane")
		assert.Equal(t, before, standing(srv))
	})
}

func TestAProgramThatIsToEndIsFoundWhereItRuns(t *testing.T) {
	h := &host{kills: []string{"gone1"}}
	h.remotes = []*remote{{key: "held1", started: true}, {key: "new1"}}
	assert.ElementsMatch(t, []string{"gone1", "held1"}, h.startedKeys(),
		"the keeper looks for the session of a program a pane holds, and of one that is to end there")

	// Under another name of the machine, that program is no orphan either.
	m := &Manager{hosts: map[string]*host{"a": h}}
	assert.True(t, m.heldElsewhere(&host{}, "gone1"))
	assert.True(t, m.heldElsewhere(&host{}, "held1"))
	assert.False(t, m.heldElsewhere(h, "held1"), "its own keeper holds it here, and not elsewhere")
	assert.False(t, m.heldElsewhere(&host{}, "other"))
}

func TestAConnectionThatEndedSaysNothingOfASession(t *testing.T) {
	h := &host{mirror: &mirrorTarget{exited: true}}
	assert.False(t, h.unanswered(tmuxctl.Result{Lines: []string{"can't find session: $3"}, Err: true}))
	assert.False(t, h.unanswered(tmuxctl.Result{}))
	assert.False(t, h.vanished("no server running on /tmp/tmux-1/default"), "a view that was in no session yet waits for its host")
	// A view that was in a session of a tmux ends with that tmux server. A gmux comes back with its sessions.
	was := &host{mirror: &mirrorTarget{exited: true}, version: "3.4"}
	assert.True(t, was.vanished("no server running on /tmp/tmux-1/default"))
	far := &host{mirror: &mirrorTarget{exited: true}, version: "gmux", gmux: true}
	assert.False(t, far.vanished("no server running on /tmp/tmux-1/default"))
	assert.True(t, h.unanswered(tmuxctl.Result{Lines: []string{tmuxctl.ErrClosed.Error()}, Err: true}),
		"no word of tmux's came, so the view of the session stays and its link tries again")
	// An old tmux ends the connection with no word when the last session ends. The next try finds no server.
	assert.True(t, h.vanished("no server running on /tmp/tmux-1/default"), "the server went while it was asked about the session")
	assert.True(t, h.vanished("no sessions"))
	assert.False(t, h.vanished("Connection timed out during banner exchange"))
}

func TestAConnectStartsAKeeperOnlyForWhatAKeeperTakesBack(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		// A window of this server that no pane holds is in a session of the user's. A view shows it there.
		srv.Must("new-session", "-d", "-s", "work", "-n", "ours", "sh -c 'exec cat'")
		srv.Must("set-option", "-w", "-t", "work:ours", "@gmux", "one/abcdef012345")
		manager := newManager(t, srv, "one", 0)
		cfg := Host{Name: "t", Kind: "local", Tmux: srv.Tmux()}
		holds, err := manager.holdsOurs(cfg)
		require.NoError(t, err)
		assert.False(t, holds, "a keeper would find nothing to take back there, and make a session for nothing")

		// The same window in the session with the mark of this server is one its keeper takes back.
		srv.Must("set-option", "-t", "work", "@gmux_keeper", "one")
		holds, err = manager.holdsOurs(cfg)
		require.NoError(t, err)
		assert.True(t, holds)
		srv.Must("set-option", "-t", "work", "@gmux_keeper", "two")
		holds, err = manager.holdsOurs(cfg)
		require.NoError(t, err)
		assert.False(t, holds, "the session of another server is not this server's")
	})
}

func TestAnotherTmuxServerOnAHostHasNoneOfTheViewsTheUserClosed(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		srv.Must("new-session", "-d", "-s", "logs", "sh -c 'echo in-logs; exec cat'")
		manager := newManager(t, srv, "one", 100*time.Millisecond)
		m := newMux(t, manager)
		made, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 2)
		for _, s := range made {
			if info, _ := m.Info(s); info.Target == "logs" {
				m.KillSession(s)
			}
		}
		again, err := manager.Follow(m, "t")
		require.NoError(t, err)
		require.Empty(t, again)
		// A view that was in no session yet waits for its host, so the view that stays is in its session first.
		require.Eventually(t, func() bool {
			for _, s := range made {
				if info, alive := m.Info(s); alive && info.Target == "work" {
					return len(m.View(s).Panes) == 2
				}
			}
			return false
		}, wait, tick, "the view of work never showed its two panes")

		// The host starts again. Its new tmux server has a session of the name the user closed a view of.
		srv.Must("kill-server")
		require.Eventually(t, func() bool { return len(mirrorsOf(m, "t")) == 0 }, wait, tick, "the views of the server that ended stayed")
		userSession(t, srv)
		srv.Must("new-session", "-d", "-s", "logs", "sh -c 'echo new-logs; exec cat'")
		require.Eventually(t, func() bool {
			_, err := manager.Follow(m, "t")
			return err == nil && len(mirrorsOf(m, "t")) == 2
		}, wait, tick, "a session of another server stayed out of sight for a view of the old one: %q", mirrorsOf(m, "t"))
	})
}

func TestAWindowOneKeeperTookAsItsOrphanIsNoOrphanOfAnother(t *testing.T) {
	first, second := &host{orphans: map[string]found{"lost1": {}}}, &host{}
	m := &Manager{hosts: map[string]*host{"a": first, "b": second}}
	assert.True(t, m.heldElsewhere(second, "lost1"), "two names of one machine never both take a window nobody holds")
	assert.False(t, m.heldElsewhere(first, "lost1"))
	assert.Equal(t, "4711", serverOf("p 4711\n- 0 w work", ""))
	assert.Equal(t, "4711", serverOf("g mine\nt p 4711\nt - 0 w work", tmuxMark))
	assert.Empty(t, serverOf("- 0 w p 12", ""), "a session can have any name")
	assert.Equal(t, []string{"work"}, tmuxNames(strings.Split("p 4711\n- 0 w work", "\n"), nil), "the line of the server is no window")
}

// A tmux the user named can be the user's own server, so gmux leaves its options as the tmux.conf set them.
func TestANamedTmuxWhoseServerEndsWithNoClientSaysSo(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		dir, err := os.MkdirTemp("", "tm")
		require.NoError(t, err)
		home := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(home, ".tmux.conf"), []byte("set -s exit-unattached on\n"), 0o600))
		env := []string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMUX_TMPDIR=" + dir, "XDG_RUNTIME_DIR=" + t.TempDir(), "TMPDIR=" + t.TempDir()}
		t.Cleanup(func() {
			cmd := exec.Command(bin, "-L", "named", "kill-server")
			cmd.Env = env
			_ = cmd.Run()
			os.RemoveAll(dir)
		})
		keeper := tmuxKeeper([]string{bin, "-L", "named"}, "gmux", "one", nil, true)
		cmd := exec.Command("/bin/sh", keeper[1:]...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		// A program there would end at the first connection that drops. The keeper says so and keeps none.
		require.Error(t, err, "%s", out)
		assert.Contains(t, string(out), "gmux can keep no program in such a server", "the console of the link never said why: %s", out)
		assert.NotContains(t, string(out), "%begin", "the keeper went into a session whose server ends with its client")
	})
}

// managerOf is a manager with the hosts given, each the test's tmux server reached with no network.
func managerOf(t *testing.T, retry time.Duration, hosts ...Host) *Manager {
	m := New(Options{
		Registry: func() (Registry, error) { return Registry{Hosts: hosts}, nil },
		Owner:    "one", Scrollback: 2000, Retry: retry, Logf: t.Logf,
	})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	return m
}

func TestAViewOfASessionThatIsGoneEndsOnAHostThatWritesAtEverySignIn(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		srv.Must("new-session", "-d", "-s", "logs", "sh -c 'echo in-logs; exec cat'")
		// The shell of this host writes a line on its standard error before every command, as a start file can.
		noisy := append([]string{"sh", "-c", `echo "stty: standard input: Inappropriate ioctl for device" >&2; exec "$0" "$@"`}, srv.Tmux()...)
		manager := managerOf(t, 300*time.Millisecond, Host{Name: "t", Kind: "local", Tmux: noisy})
		m := newMux(t, manager)
		s, err := manager.Mirror(m, "t", "logs")
		require.NoError(t, err)
		require.Eventually(t, func() bool { return manager.Status()[0].MirrorUp }, wait, tick)

		// The session ends while no connection is there to hear of it.
		require.Positive(t, srv.KillControlClients())
		srv.Must("kill-session", "-t", "logs")
		require.Eventually(t, func() bool {
			_, alive := m.Info(s)
			return !alive
		}, wait, tick, "the view of a session the host no longer has stayed, and tried again for ever")
		assert.Equal(t, []string{"work"}, sessionsOn(srv))
	})
}

func TestASessionWhoseNameIsNotPlainLettersIsListedAsItIs(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		srv.Must("-u", "new-session", "-d", "-s", "café", "-x", "80", "-y", "20", "sh -c 'echo in-cafe; exec cat'")
		// A command over ssh often has a locale with no UTF-8.
		plain := append([]string{"env", "LC_ALL=C", "LANG=C"}, srv.Tmux()...)
		manager := managerOf(t, 0, Host{Name: "t", Kind: "local", Tmux: plain})
		m := newMux(t, manager)
		names, err := manager.Sessions("t")
		require.NoError(t, err)
		assert.Equal(t, []string{"café"}, names, "the name is the one the session has, whatever the locale of the command")
		made, err := manager.MirrorAll(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 1)
		// The view has one pane before the host answers too: the pane that shows its link. So the text decides.
		require.Eventually(t, func() bool {
			panes := m.View(made[0]).Panes
			return manager.Status()[0].MirrorUp && len(panes) == 1 && strings.Contains(panes[0].Pane.Capture(), "in-cafe")
		}, wait, tick, "the view of the session never showed its program")
		assert.Contains(t, strings.Join(autoSessions("me"), " "), `"$t" -u display-message -p "p #{pid}" \; list-windows`,
			"a host that picks its tmux lists the same way")
	})
}

func TestTwoNamesOfOneMachineBothKeepTheirPrograms(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		manager := managerOf(t, 100*time.Millisecond,
			Host{Name: "t", Kind: "local", Tmux: srv.Tmux()}, Host{Name: "u", Kind: "local", Tmux: srv.Tmux()})
		m := newMux(t, manager)
		_, a := remoteSession(t, m, "stty -echo; echo ready-a; exec cat")
		shows(t, a, "ready-a")
		other, err := m.NewSession(mux.SessionOptions{
			Cols: 60, Rows: 20, Spawn: mux.Spawn{Host: "u", Command: []string{"sh", "-c", "stty -echo; echo ready-b; exec cat"}},
		})
		require.NoError(t, err)
		b := m.ActivePane(other)
		shows(t, b, "ready-b")

		// The second keeper takes the first off their session one time. From then on each leaves the other in it.
		up := func() bool { return a.Info().Link == mux.LinkUp && b.Info().Link == mux.LinkUp }
		time.Sleep(time.Second)
		require.Eventually(t, up, wait, tick)
		sinceA, sinceB := a.Info().Since, b.Info().Since
		assert.Never(t, func() bool { return a.Info().Since != sinceA || b.Info().Since != sinceB }, time.Second, tick,
			"the two keepers keep taking each other off the session")
		assert.Equal(t, 2, controlClients(srv), "each name has its keeper in the session")
		assert.Len(t, sessionsOn(srv), 1, "the server has one session there, whatever the names of the machine")
		a.Input([]byte("typed-a\r"))
		shows(t, a, "typed-a")
		b.Input([]byte("typed-b\r"))
		shows(t, b, "typed-b")
		for _, name := range []string{"t", "u"} {
			h := manager.byName()[name].keeper
			require.NotNil(t, h, name)
			h.mu.Lock()
			orphans := len(h.orphans)
			h.mu.Unlock()
			assert.Zero(t, orphans, "%s: the program a pane holds under the other name is no orphan", name)
		}
	})
}
