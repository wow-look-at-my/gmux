package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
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
