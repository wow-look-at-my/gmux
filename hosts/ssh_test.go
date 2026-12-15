package hosts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// logs keeps what a manager says, for a test to read back.
type logs struct {
	t     *testing.T
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.t.Logf(format, args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, format)
}

func (l *logs) said(text string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, text) {
			return true
		}
	}
	return false
}

// sshManager is a manager whose host t is reached through the test's sshd, with an ssh config of the test's own.
func sshManager(t *testing.T, srv *tmuxtest.Server, config string, edit func(*Host, *Options)) (*Manager, *logs) {
	l := &logs{t: t}
	h := Host{Name: "t", SSH: []string{"ssh", "-F", config}, Tmux: srv.Tmux()}
	o := Options{Owner: "one", Scrollback: 2000, Retry: 100 * time.Millisecond, Logf: l.logf}
	if edit != nil {
		edit(&h, &o)
	}
	if o.ControlDir == "" {
		// A master gmux owns is this test's own, beside the config of its sshd.
		o.ControlDir = filepath.Join(filepath.Dir(config), "gm")
	}
	o.Registry = func() (Registry, error) { return Registry{Hosts: []Host{h}}, nil }
	m := New(o)
	t.Cleanup(func() { m.Shutdown(time.Second) })
	return m, l
}

// frame is what a pane's last frame says about its link.
func frame(p *mux.Pane) mux.LinkInfo {
	var info mux.LinkInfo
	p.Draw(func(f mux.Frame) { info = f.Link })
	return info
}

func TestAProgramRunsOverSSH(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		sshd := sshtest.Start(t)
		manager, _ := sshManager(t, tmuxtest.NewServer(t, bin), sshd.Config(), nil)
		m := newMux(t, manager)
		_, p := remoteSession(t, m, "stty -echo; echo over-$((40+2)); exec cat")
		shows(t, p, "over-42")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		p.Input([]byte("it's \"quoted\" $HOME\r"))
		shows(t, p, `it's "quoted" $HOME`)
		assert.Contains(t, manager.Describe("t"), "t · ssh t · tmux ")
	})
}

func TestTheHostKeyQuestionIsAnsweredInThePane(t *testing.T) {
	sshd := sshtest.Start(t)
	empty := filepath.Join(sshd.Dir, "empty")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	config := sshd.Config("StrictHostKeyChecking ask", "UserKnownHostsFile "+empty)
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), config, nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo trusted; exec cat")

	require.Eventually(t, func() bool {
		info := frame(p)
		return info.State == mux.LinkWaiting && info.Prompt
	}, wait, tick, "ssh's question never reached the pane")
	console := frame(p).Console
	require.NotNil(t, console)
	var text string
	require.Eventually(t, func() bool {
		console.Draw(func(f mux.Frame) { text = f.Screen.String() })
		return strings.Contains(text, "continue connecting")
	}, wait, tick)

	// Keys typed in the pane answer ssh.
	p.Paste("yes\r")
	shows(t, p, "trusted")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	known, err := os.ReadFile(empty)
	require.NoError(t, err)
	assert.Contains(t, string(known), "127.0.0.1", "ssh kept the host key it was told to trust")
}

func TestARefusedKeyIsADownHostThatTriesAgain(t *testing.T) {
	sshd := sshtest.Start(t)
	config := sshd.Config("IdentityFile "+sshd.Stranger(), "BatchMode yes")
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), config, nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "exec cat")
	// The pane and the host list say why. sshd can then penalize the tries and reset them, so the reason is read once.
	require.Eventually(t, func() bool {
		info, status := p.Info(), manager.Status()
		return info.Link == mux.LinkStale && strings.Contains(info.Message, "Permission denied") &&
			len(status) == 1 && strings.Contains(status[0].Message, "Permission denied")
	}, wait, tick)
	require.Never(t, func() bool { return p.Info().Link != mux.LinkStale }, time.Second, tick, "a refused key stopped trying")
}

func TestAStalledControlMasterIsStoppedAndTheLinkComesBack(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		sshd := sshtest.Start(t)
		// %C makes a path too long for a Mac under its temporary directory, and the port tells this master apart.
		config := sshd.Config("ControlMaster auto", "ControlPath "+filepath.Join(sshd.Dir, "cm-%p"), "ControlPersist 30")
		manager, l := sshManager(t, tmuxtest.NewServer(t, bin), config, func(_ *Host, o *Options) {
			o.BeatLimit, o.MasterWait = time.Second, time.Second
		})
		m := newMux(t, manager)
		_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
		shows(t, p, "ready")
		require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
		before := p.Info().Since

		// The connection through the master goes silent. Without the stop, the next try rides the same master.
		require.NotEmpty(t, sshd.Freeze())
		require.Eventually(t, func() bool {
			info := p.Info()
			return info.Link == mux.LinkUp && info.Since.After(before)
		}, wait, tick, "the link never came back over a new connection")
		assert.True(t, l.said("takes no new channel"), "gmux stopped the master")
		p.Input([]byte("back\r"))
		shows(t, p, "back")
	})
}

func TestAMasterStaysWhileItsHostIsOutOfReach(t *testing.T) {
	sshd := sshtest.Start(t)
	config := sshd.Config("ControlMaster auto", "ControlPath "+filepath.Join(sshd.Dir, "cm-%p"), "ControlPersist 30")
	manager, l := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), config, func(_ *Host, o *Options) {
		o.BeatLimit, o.MasterWait, o.ReachWait = time.Second, time.Second, time.Second
	})
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	before := p.Info().Since

	// Nothing of the host answers: not the master's connection, and not a new one.
	wake := sshd.Stall()
	require.Eventually(t, func() bool { return l.said("no answer either") }, wait, tick,
		"gmux never found that the host is out of reach")
	wake()
	require.Eventually(t, func() bool {
		info := p.Info()
		return info.Link == mux.LinkUp && info.Since.After(before)
	}, wait, tick, "the link never came back through the master: %s", p.Info().Message)
	assert.False(t, l.said("takes no new channel"), "gmux stopped the master of a host that was out of reach")
	assert.Equal(t, 1, sshd.Logins(), "the link signed in again")
	p.Input([]byte("back\r"))
	shows(t, p, "back")
}

func TestOneSignInServesEveryConnectionToAHostWhoseSSHKeepsNoMaster(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	manager, l := sshManager(t, srv, sshd.Config(), nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo kept; exec cat")
	shows(t, p, "kept")
	assert.True(t, l.said("so gmux keeps one"))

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

func TestTheUsersMasterIsLeftToTheUser(t *testing.T) {
	assert.True(t, userMaster("controlmaster auto\ncontrolpath /tmp/cm\ncontrolpersist yes\n"))
	assert.True(t, userMaster("controlmaster auto\ncontrolpath /tmp/cm\ncontrolpersist 120\n"))
	assert.False(t, userMaster("controlmaster auto\ncontrolpath /tmp/cm\ncontrolpersist 10\n"), "a master that ends in ten seconds")
	assert.False(t, userMaster("controlmaster auto\ncontrolpath /tmp/cm\ncontrolpersist no\n"))
	assert.False(t, userMaster("controlmaster false\ncontrolpath /tmp/cm\ncontrolpersist yes\n"))
	assert.False(t, userMaster("controlmaster auto\ncontrolpersist yes\n"), "no path, so no master")

	sshd := sshtest.Start(t)
	config := sshd.Config("ControlMaster auto", "ControlPath "+filepath.Join(sshd.Dir, "cm-%p"), "ControlPersist 120")
	control := filepath.Join(sshd.Dir, "gm")
	manager, l := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), config, func(_ *Host, o *Options) {
		o.ControlDir = control
	})
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "exec cat")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	assert.False(t, l.said("so gmux keeps one"))
	assert.NoDirExists(t, control)
}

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

func TestAMasterThatStillOpensAChannelIsKept(t *testing.T) {
	sshd := sshtest.Start(t)
	config := sshd.Config("ControlMaster auto", "ControlPath "+filepath.Join(sshd.Dir, "cm-%p"), "ControlPersist 30")
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	manager, l := sshManager(t, srv, config, func(_ *Host, o *Options) { o.BeatLimit = time.Second })
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	before := p.Info().Since
	// The key is gone, as a security key nobody touches is: only the master reaches the host.
	require.NoError(t, os.Remove(sshd.Key))

	wake := silence(t, srv)
	require.Eventually(t, func() bool { return l.said("the control master stays") }, wait, tick,
		"gmux never found that the master still works")
	wake()
	require.Eventually(t, func() bool {
		info := p.Info()
		return info.Link == mux.LinkUp && info.Since.After(before)
	}, wait, tick, "the link never came back through the master: %s", p.Info().Message)
	assert.False(t, l.said("takes no new channel"), "gmux stopped a master that works")
	assert.Equal(t, 1, sshd.Logins(), "the link signed in again")
	p.Input([]byte("back\r"))
	shows(t, p, "back")
}

func TestAHostWithNoMasterHasNothingToStop(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	manager, l := sshManager(t, srv, sshd.Config(), func(_ *Host, o *Options) {
		o.BeatLimit = time.Second
		// A socket path that is too long leaves the host with no master: ssh keeps none, and gmux can keep none.
		o.ControlDir = filepath.Join(sshd.Dir, strings.Repeat("d", maxMasterSocket))
	})
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ready; exec cat")
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	before := p.Info().Since

	wake := silence(t, srv)
	require.Eventually(t, func() bool { return l.said("refused at once") }, wait, tick,
		"the channel with no sign-in was never refused")
	assert.Equal(t, 1, sshd.Logins(), "the channel with no sign-in signed in")
	wake()
	require.Eventually(t, func() bool {
		info := p.Info()
		return info.Link == mux.LinkUp && info.Since.After(before)
	}, wait, tick, "the link never came back")
	assert.False(t, l.said("takes no new channel"))
}

func TestLinksToOneHostThatStartTogetherSignInOnce(t *testing.T) {
	sshd := sshtest.Start(t)
	config := sshd.Config("ControlMaster auto", "ControlPath "+filepath.Join(sshd.Dir, "cm-%p"), "ControlPersist 30")
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	manager, _ := sshManager(t, srv, config, nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo kept; exec cat")
	s, err := manager.Mirror(m, "t", "work")
	require.NoError(t, err)
	shows(t, p, "kept")
	require.Eventually(t, func() bool { return len(m.View(s).Panes) == 2 }, wait, tick, "the mirror never showed its panes")
	shows(t, m.View(s).Panes[0].Pane, "left-pane")
	assert.Equal(t, 1, sshd.Logins(), "each link signed in on its own")
}

func TestTheLinkRidesAMasterTheUserOpened(t *testing.T) {
	sshd := sshtest.Start(t)
	config := sshd.Config("ControlMaster auto", "ControlPath "+filepath.Join(sshd.Dir, "cm-%p"), "ControlPersist 120")
	out, err := exec.Command("ssh", "-F", config, "-Nf", "t").CombinedOutput()
	require.NoError(t, err, "%s", out)
	// The key is gone, as a security key nobody touches is: only the master reaches the host.
	require.NoError(t, os.Remove(sshd.Key))
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), config, nil)
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "stty -echo; echo ridden; exec cat")
	showsOr(t, p, "ridden", func() string { return p.Info().Message })
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
}

func TestGmuxKeepsAMasterForAHostThatAsksForOne(t *testing.T) {
	sshd := sshtest.Start(t)
	control := filepath.Join(sshd.Dir, "cm")
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), sshd.Config(), func(h *Host, o *Options) {
		h.OwnMaster = true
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
	room := maxMasterSocket - len(masterSocket(sshd.Dir, "t")) - 1
	require.Positive(t, room, "the directory of the test leaves no room for a longer one")
	control := filepath.Join(sshd.Dir, strings.Repeat("d", room))
	require.Len(t, masterSocket(control, "t"), maxMasterSocket)
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), sshd.Config(), func(h *Host, o *Options) {
		h.OwnMaster = true
		o.ControlDir = control
	})
	m := newMux(t, manager)
	_, p := remoteSession(t, m, "exec cat")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	entries, err := os.ReadDir(control)
	require.NoError(t, err)
	require.Len(t, entries, 1, "ssh made the master's socket at that path")
}

func TestAMasterSocketThatIsTooLongIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("d", maxMasterSocket))
	manager, _ := sshManager(t, tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0]), filepath.Join(dir, "config"), func(h *Host, o *Options) {
		h.OwnMaster = true
		o.ControlDir = dir
	})
	_, err := newMux(t, manager).NewSession(mux.SessionOptions{
		Cols: 60, Rows: 20, Spawn: mux.Spawn{Host: "t", Command: []string{"cat"}},
	})
	require.ErrorContains(t, err, "XDG_RUNTIME_DIR")
	_, statErr := os.Stat(dir)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "gmux made no directory for a socket it refused")
}

func TestAListingOverSSHMakesNothingAndAsksNothing(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	manager, _ := sshManager(t, srv, sshd.Config(), nil)
	names, err := manager.Sessions("t")
	require.NoError(t, err)
	assert.Equal(t, []string{"work"}, names)
	require.NoError(t, manager.Connect("t"))
	assert.Equal(t, []string{"work"}, sessionsOn(srv), "nothing was made on the host")
	assert.Empty(t, manager.Status())

	// ssh has no terminal to ask on, so a question fails at once and says where to answer it.
	empty := filepath.Join(sshd.Dir, "empty")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	unknown, _ := sshManager(t, srv, sshd.Config("StrictHostKeyChecking ask", "UserKnownHostsFile "+empty), nil)
	start := time.Now()
	_, err = unknown.Sessions("t")
	require.ErrorContains(t, err, "Host key verification failed")
	assert.ErrorContains(t, err, "open a pane on t")
	assert.Less(t, time.Since(start), sessionsWait, "ssh waited for an answer")
	known, err := os.ReadFile(empty)
	require.NoError(t, err)
	assert.Empty(t, known, "nobody answered the question")

	stranger, _ := sshManager(t, srv, sshd.Config("IdentityFile "+sshd.Stranger()), nil)
	_, err = stranger.Sessions("t")
	require.ErrorContains(t, err, "Permission denied")
	assert.ErrorContains(t, err, "open a pane on t")
	assert.ErrorContains(t, stranger.Connect("t"), "Permission denied")
	assert.Equal(t, []string{"work"}, sessionsOn(srv))
}
