package hosts

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// silence stops the test's tmux server, so that tmux gives no answer while ssh still works. It returns the function
// that lets tmux run again.
func silence(t *testing.T, srv *tmuxtest.Server) func() {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(srv.Must("display-message", "-p", "#{pid}")))
	require.NoError(t, err)
	require.NoError(t, syscall.Kill(pid, syscall.SIGSTOP))
	wake := func() { _ = syscall.Kill(pid, syscall.SIGCONT) }
	t.Cleanup(wake)
	return wake
}

// usersMaster is a control master of the user's own to the test's sshd, with a port forward as an ssh config
// gives it. It returns the config, the forwarded port, and the question whether the master still runs.
func usersMaster(t *testing.T, sshd *sshtest.Server) (config string, port int, runs func() bool) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port = ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	config = sshd.Config("ControlMaster auto", "ControlPath "+filepath.Join(sshd.Dir, "cm-%p"), "ControlPersist 120",
		"LocalForward 127.0.0.1:"+strconv.Itoa(port)+" 127.0.0.1:"+strconv.Itoa(sshd.Port), "ExitOnForwardFailure yes")
	out, err := exec.Command("ssh", "-F", config, "-Nf", "t").CombinedOutput()
	require.NoError(t, err, "%s", out)
	runs = func() bool { return exec.Command("ssh", "-F", config, "-O", "check", "t").Run() == nil }
	t.Cleanup(func() { _ = exec.Command("ssh", "-F", config, "-O", "exit", "t").Run() })
	require.True(t, runs())
	return config, port, runs
}

// forwards reports whether a port of this machine takes a connection.
func forwards(port int) bool {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func TestGmuxRidesAMasterOfItsOwnAndLeavesTheUsersAlone(t *testing.T) {
	sshd := sshtest.Start(t)
	config, port, runs := usersMaster(t, sshd)
	require.Equal(t, 1, sshd.Logins())
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	manager, l := sshManager(t, srv, config, nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	assert.Equal(t, 2, sshd.Logins(), "gmux signed in for itself: the master of the user carries nothing of gmux")

	// A mirror and a look ride the master of gmux.
	s, err := manager.Mirror(m, "t", "work")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(m.View(s).Panes) == 2 }, wait, tick, "the mirror never came up")
	_, err = manager.Sessions("t")
	require.NoError(t, err)
	assert.Equal(t, 2, sshd.Logins(), "one sign-in serves every connection of gmux")
	before := p.Info().Since

	// Every connection to the host goes silent, as on a network that drops everything.
	frozen := time.Now()
	require.NotEmpty(t, sshd.Freeze())
	require.Eventually(t, func() bool { return p.Info().Link != mux.LinkUp }, wait, tick, "the dead link was never found")
	assert.Less(t, time.Since(frozen), beatLimit+2*beat, "a link that is dead is found soon after the limit")
	alive := time.Duration(link.AliveEvery*(link.AliveMisses+1)) * time.Second
	assert.Equal(t, beatLimit, alive, "ssh gives a busy host as long as gmux does, or its shorter limit is the one that counts")
	require.Eventually(t, func() bool {
		info := p.Info()
		return info.Link == mux.LinkUp && info.Since.After(before)
	}, wait, tick, "the link never came back over a new connection: %s", p.Info().Message)
	assert.True(t, runs(), "the master of the user still runs")
	assert.True(t, forwards(port), "the port the user forwards is still the user's")
	assert.False(t, l.said("stop"), "gmux told a master to stop")
	p.Input([]byte("back\r"))
	shows(t, p, "back")
	require.Eventually(t, func() bool { return len(m.View(s).Panes) == 2 && m.View(s).Panes[0].Pane.Info().Link == mux.LinkUp }, wait, tick,
		"the mirror never came back")
}

func TestGmuxRidesNoMasterTheUserOpened(t *testing.T) {
	sshd := sshtest.Start(t)
	config, _, runs := usersMaster(t, sshd)
	// The key is gone, as a security key nobody touches is: only the master of the user reaches the host.
	require.NoError(t, os.Remove(sshd.Key))
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), config, nil)
	_, p := remoteSession(t, newMux(t, manager), "exec cat")
	require.Eventually(t, func() bool {
		return p.Info().Link != mux.LinkUp && p.Info().Message != "" && p.Info().Link != mux.LinkStarting
	}, wait, tick)
	require.Never(t, func() bool { return p.Info().Link == mux.LinkUp }, time.Second, tick, "gmux rode the master of the user")
	assert.Equal(t, 1, sshd.Logins())
	assert.True(t, runs())
}

func TestAHostThatSharesRunsOnTheConnectionOfTheUser(t *testing.T) {
	sshd := sshtest.Start(t)
	config, port, runs := usersMaster(t, sshd)
	key, err := os.ReadFile(sshd.Key)
	require.NoError(t, err)
	require.NoError(t, os.Remove(sshd.Key))
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), config, func(h *Host, _ *Options) { h.Share, h.Forwards = true, true })
	_, p := remoteSession(t, newMux(t, manager), "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	assert.Equal(t, 1, sshd.Logins(), "gmux signed in for itself")
	assert.True(t, forwards(port))

	// The user ends the connection. gmux then signs in for itself, and the port is its own to open.
	require.NoError(t, os.WriteFile(sshd.Key, key, 0o600))
	before := p.Info().Since
	require.True(t, runs())
	require.NoError(t, exec.Command("ssh", "-F", config, "-O", "exit", "t").Run())
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp && p.Info().Since.After(before) }, wait, tick)
	assert.Equal(t, 2, sshd.Logins())
	assert.True(t, forwards(port), "gmux opens the port now")
	p.Input([]byte("back\r"))
	shows(t, p, "back")
}

func TestALinkComesBackWithinSecondsOfItsHost(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	manager, _ := sshManager(t, srv, sshd.Config(), func(_ *Host, o *Options) { o.Retry = 0 })
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	pid := strings.TrimSpace(srv.Must("list-panes", "-a", "-F", "#{pane_pid}", "-f", "#{@gmux}"))
	before := p.Info().Since

	// Nothing of the host answers: not the connection there is, and not a new one.
	wake := sshd.Stall()
	require.Eventually(t, func() bool { return p.Info().Link != mux.LinkUp }, wait, tick)
	// The host stays out of reach for a whole try and into the next.
	time.Sleep((link.ConnectWait + 3) * time.Second)
	assert.NotEqual(t, mux.LinkUp, p.Info().Link)
	back := time.Now()
	wake()
	require.Eventually(t, func() bool {
		info := p.Info()
		return info.Link == mux.LinkUp && info.Since.After(before)
	}, wait, tick, "the link never came back: %s", p.Info().Message)
	assert.Less(t, time.Since(back), 5*time.Second, "the link is back within seconds of its host")
	assert.Equal(t, pid, strings.TrimSpace(srv.Must("list-panes", "-a", "-F", "#{pane_pid}", "-f", "#{@gmux}")),
		"the program is the one that ran before")
	p.Input([]byte("back\r"))
	shows(t, p, "back")
}

func TestOneSignInServesEveryConnectionOfGmuxToAHost(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	manager, _ := sshManager(t, srv, sshd.Config(), nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo kept; exec cat")
	shows(t, p, "kept")

	// A mirror, a look.
	s, err := manager.Mirror(m, "t", "work")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(m.View(s).Panes) == 2 }, wait, tick, "the mirror never came up")
	_, err = manager.Sessions("t")
	require.NoError(t, err)
	_, err = manager.Follow(m, "t")
	require.NoError(t, err)
	assert.Equal(t, 1, sshd.Logins(), "a connection signed in on its own")

	// The key is gone, as a security key nobody touches is. With every link closed, the master still serves.
	require.NoError(t, os.Remove(sshd.Key))
	m.KillSession(s)
	_, err = manager.Sessions("t")
	require.NoError(t, err, "the master did not outlive the connection")
	assert.Equal(t, 1, sshd.Logins())
}

// A busy host answers late. Its connection stays, with the programs and the screen it has.
func TestAHostThatAnswersLateKeepsItsConnection(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	manager, _ := sshManager(t, srv, sshd.Config(), nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	since := p.Info().Since

	// Neither the sshd nor the tmux of the host gets to run.
	wakeTmux, wakeSSHD := silence(t, srv), sshd.Stall()
	p.Input([]byte("typed while it was busy\r"))
	assert.Never(t, func() bool { return p.Info().Link != mux.LinkUp || p.Info().Since != since }, 7*time.Second, tick,
		"a host that gave no answer for some seconds lost its connection")
	wakeSSHD()
	wakeTmux()
	shows(t, p, "typed while it was busy")
	assert.Equal(t, since, p.Info().Since, "the connection is the one from before")
	assert.Equal(t, 1, sshd.Logins(), "nothing signed in again")
}

func TestATmuxThatGoesSilentCostsNoSecondSignIn(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	// The limit of a busy host is long. This test waits for a short one.
	manager, _ := sshManager(t, srv, sshd.Config(), func(_ *Host, o *Options) { o.BeatLimit = 2 * time.Second })
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	before := p.Info().Since
	// The key is gone, as a security key nobody touches is: only the master reaches the host.
	require.NoError(t, os.Remove(sshd.Key))

	wake := silence(t, srv)
	require.Eventually(t, func() bool { return p.Info().Link != mux.LinkUp }, wait, tick, "the silent tmux was never found")
	wake()
	require.Eventually(t, func() bool {
		info := p.Info()
		return info.Link == mux.LinkUp && info.Since.After(before)
	}, wait, tick, "the link never came back through the master: %s", p.Info().Message)
	assert.Equal(t, 1, sshd.Logins(), "the link signed in again")
	p.Input([]byte("back\r"))
	shows(t, p, "back")
}

func TestLinksToOneHostThatStartTogetherSignInOnce(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	manager, _ := sshManager(t, srv, sshd.Config(), nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo kept; exec cat")
	s, err := manager.Mirror(m, "t", "work")
	require.NoError(t, err)
	shows(t, p, "kept")
	require.Eventually(t, func() bool { return len(m.View(s).Panes) == 2 }, wait, tick, "the mirror never showed its panes")
	shows(t, m.View(s).Panes[0].Pane, "left-pane")
	assert.Equal(t, 1, sshd.Logins(), "each link signed in on its own")
}

// sshProgram is the path of the ssh program. A host whose command names it is reached by the program, and not by
// gmux's own ssh.
func sshProgram(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("ssh")
	require.NoError(t, err)
	return path
}

func TestGmuxReachesAHostWithNoSSHProgram(t *testing.T) {
	t.Serial("the test takes ssh off the PATH of this process to prove that nothing starts it")
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	config := sshd.Config()
	dir := t.TempDir()
	starts := filepath.Join(dir, "starts")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\necho \"$@\" >>'"+starts+"'\nexit 255\n"), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	manager, _ := sshManager(t, srv, config, nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	_, err := manager.Follow(m, "t")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return manager.Status()[0].MirrorUp }, wait, tick)
	p.Input([]byte("typed\n"))
	shows(t, p, "typed")
	assert.NoFileExists(t, starts, "gmux started the ssh program")
	assert.Equal(t, 1, sshd.Logins())
}

func TestAHostOnlyTheSSHProgramCanReachIsReachedByIt(t *testing.T) {
	sshd := sshtest.Start(t)
	real, err := exec.LookPath("ssh")
	require.NoError(t, err)
	// The ssh on the PATH is a later release: it knows a setting that this client does not.
	dir := t.TempDir()
	later := "#!/bin/sh\nexec '" + real + "' -o IgnoreUnknown=LaterSetting \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ssh"), []byte(later), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	manager, l := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), sshd.Config("LaterSetting yes"), nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	assert.True(t, l.said("the ssh program reaches it"), "the log does not say which ssh is used")
}

// A host that is connected costs no start of a program.
func TestAConnectedHostStartsNoMoreSSH(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	starts := filepath.Join(sshd.Dir, "starts")
	counting := filepath.Join(sshd.Dir, "ssh")
	require.NoError(t, os.WriteFile(counting, []byte("#!/bin/sh\necho start >>'"+starts+"'\nexec ssh \"$@\"\n"), 0o700))
	count := func() int {
		data, _ := os.ReadFile(starts)
		return strings.Count(string(data), "\n")
	}
	manager, _ := sshManager(t, srv, sshd.Config(), func(h *Host, _ *Options) { h.SSH[0] = counting })
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	first := count()
	assert.LessOrEqual(t, first, 2, "a connect asks ssh for its config and signs in, and no more")

	for range 5 {
		_, err := manager.Follow(m, "t")
		require.NoError(t, err)
	}
	require.NotEmpty(t, mirrorsOf(m, "t"))
	require.Eventually(t, func() bool { return manager.Status()[0].MirrorUp }, wait, tick)
	names, err := manager.Sessions("t")
	require.NoError(t, err)
	assert.NotEmpty(t, names)
	assert.Equal(t, first, count(), "a look at the host or a view of its sessions started an ssh")
	assert.Equal(t, 1, sshd.Logins())
}

func TestTheMasterOfGmuxIsInGmuxsOwnDirectory(t *testing.T) {
	sshd := sshtest.Start(t)
	control := filepath.Join(sshd.Dir, "cm")
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), sshd.Config(), func(h *Host, o *Options) {
		h.SSH[0] = sshProgram(t)
		o.ControlDir = control
	})
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "exec cat")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	entries, err := os.ReadDir(control)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the master's socket is in gmux's directory")
	info, err := os.Stat(control)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

// A Mac takes a shorter socket path than Linux, and ssh makes the path longer while it sets a master up. The
// longest path gmux accepts has to work on every host the tests run on.
func TestAMasterSocketAtTheLongestPathWorks(t *testing.T) {
	sshd := sshtest.Start(t)
	key := Host{Name: "t", SSH: []string{sshProgram(t), "-F", sshd.Config()}}.masterKey()
	room := maxMasterSocket - len(masterSocket(sshd.Dir, key)) - 1
	require.Positive(t, room, "the directory of the test leaves no room for a longer one")
	control := filepath.Join(sshd.Dir, strings.Repeat("d", room))
	require.Len(t, masterSocket(control, key), maxMasterSocket)
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), sshd.Config(), func(h *Host, o *Options) {
		h.SSH[0] = sshProgram(t)
		o.ControlDir = control
	})
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "exec cat")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	entries, err := os.ReadDir(control)
	require.NoError(t, err)
	require.Len(t, entries, 1, "ssh made the master's socket at that path")
}

func TestAHostWhoseMasterSocketIsTooLongSignsInForEachConnection(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	dir := filepath.Join(sshd.Dir, strings.Repeat("d", maxMasterSocket))
	manager, l := sshManager(t, srv, sshd.Config(), func(h *Host, o *Options) {
		h.SSH[0], o.ControlDir = sshProgram(t), dir
	})
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	assert.True(t, l.said("gmux keeps no control master"), "the log says why the host has no master")
	_, statErr := os.Stat(dir)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "gmux made no directory for a socket it cannot use")
	_, err := manager.Sessions("t")
	require.NoError(t, err)
	assert.Equal(t, 2, sshd.Logins(), "with no master, a look signs in for itself")
}
