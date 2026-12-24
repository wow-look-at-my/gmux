package link

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
)

const (
	// wait is how long a test waits for a link to get somewhere.
	wait = 10 * time.Second
	tick = 5 * time.Millisecond
	// retry is the time between starts in a test.
	retry = 20 * time.Millisecond
	// calm is how long a test watches for something that must not happen.
	calm = 300 * time.Millisecond
)

// script is the command that runs a script of testdata with its arguments.
func script(t *testing.T, name string, args ...string) []string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", name))
	require.NoError(t, err)
	return append([]string{"sh", path}, args...)
}

// starts counts the lines a script appended to the counter in dir.
func starts(dir string) int {
	data, _ := os.ReadFile(filepath.Join(dir, "starts"))
	return strings.Count(string(data), "\n")
}

// gone reports whether no process has the id.
func gone(pid int) bool { return syscall.Kill(pid, 0) == syscall.ESRCH }

// pid is the process id of the running transport, or zero when none runs.
func (l *Link) pid() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cur == nil || !l.cur.running {
		return 0
	}
	return l.cur.pid
}

// settled reports whether every attempt is over.
func (l *Link) settled() bool {
	l.mu.Lock()
	last := l.last
	l.mu.Unlock()
	if last == nil {
		return true
	}
	select {
	case <-last.finished:
		return true
	default:
		return false
	}
}

// lineDriver reads lines from the remote command. The first line is the other side's answer.
type lineDriver struct {
	argv []string
	// send is what the driver writes to the remote command once it answers.
	send string

	mu    sync.Mutex
	lines []string
}

func (d *lineDriver) Command() []string { return d.argv }

func (d *lineDriver) Run(ctx context.Context, in io.Reader, out io.Writer, up func()) error {
	scanner := bufio.NewScanner(in)
	for first := true; scanner.Scan(); first = false {
		if first {
			up()
			if _, err := io.WriteString(out, d.send); err != nil {
				return err
			}
		}
		d.mu.Lock()
		d.lines = append(d.lines, scanner.Text())
		d.mu.Unlock()
		if ctx.Err() != nil {
			return nil
		}
	}
	return nil
}

func (d *lineDriver) read() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.lines)
}

// rig is a link under test, and every state it reported.
type rig struct {
	t    *testing.T
	link *Link

	mu     sync.Mutex
	states []State
}

func newRig(t *testing.T, argv []string, o Options) *rig {
	r := &rig{t: t}
	o.Transport = Transport{Kind: "local"}
	o.Driver = &lineDriver{argv: argv, send: "hello\n"}
	o.Notify = func(s State) {
		r.mu.Lock()
		r.states = append(r.states, s)
		r.mu.Unlock()
	}
	if o.Retry == 0 {
		o.Retry = retry
	}
	r.link = New(o)
	t.Cleanup(r.link.Close)
	return r
}

func (r *rig) driver() *lineDriver { return r.link.o.Driver.(*lineDriver) }

// reported is every state the link reported, in order.
func (r *rig) reported() []State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.states)
}

// first is the first reported state that matches, and whether there is one.
func (r *rig) first(match func(State) bool) (State, bool) {
	for _, s := range r.reported() {
		if match(s) {
			return s, true
		}
	}
	return State{}, false
}

// count is how many reported states match.
func (r *rig) count(match func(State) bool) int {
	n := 0
	for _, s := range r.reported() {
		if match(s) {
			n++
		}
	}
	return n
}

// waitFor waits until the link's state matches.
func (r *rig) waitFor(what string, match func(State) bool) {
	r.t.Helper()
	require.EventuallyWithT(r.t, func(c *assert.CollectT) {
		s := r.link.State()
		assert.True(c, match(s), "the link is not %s: it is %+v, and its console shows %q", what, s, r.link.Console().Text())
	}, wait, tick)
}

func phase(p Phase) func(State) bool { return func(s State) bool { return s.Phase == p } }

func prompting(s State) bool { return s.Phase == Connecting && s.Prompt }

func TestTransportCommand(t *testing.T) {
	remote := []string{"tmux", "-C", "new-session", "-s", "my work", "it's", ""}
	assert.Equal(t, remote, Transport{Kind: "local"}.Command(remote))
	assert.Equal(t,
		[]string{"docker", "exec", "-i", "box", "tmux", "-C", "new-session", "-s", "my work", "it's", ""},
		Transport{Kind: "command", Argv: []string{"docker", "exec", "-i", "box"}}.Command(remote))
	assert.Equal(t,
		append(sshAlone(), "-T", "user@box", "--", "tmux", "-C", "new-session", "-s", "'my work'", `'it'\''s'`, "''"),
		Transport{Kind: "ssh", Dest: "user@box"}.Command(remote))
	assert.Equal(t, append(sshAlone(), "-T", "box", "--", "a/b.c:d,e=f+g%h@i_j-k"),
		Transport{Kind: "ssh", Dest: "box"}.Command([]string{"a/b.c:d,e=f+g%h@i_j-k"}))
	assert.Nil(t, Transport{Kind: "carrier pigeon"}.Command(remote))
}

// sshOwn is what every ssh of gmux starts with, after the words given. It opens no port forward of the user's
// config, gives up on a host out of reach, and ends when its host stops answering.
func sshOwn(first ...string) []string {
	return append(first, "-o", "ClearAllForwardings=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=2", "-o", "ServerAliveCountMax=4")
}

// sshAlone is the start of an ssh that no master carries.
func sshAlone() []string { return append(sshOwn("ssh"), "-o", "ControlPath=none") }

func TestAnSSHTransportTakesTheUsersSSHCommand(t *testing.T) {
	own := Transport{Kind: "ssh", Dest: "box", SSH: []string{"ssh", "-F", "/etc/work"}, Master: "/run/gm/1", Persist: time.Minute}
	master := append(sshOwn("ssh", "-F", "/etc/work"), "-o", "ControlMaster=auto", "-o", "ControlPath=/run/gm/1", "-o", "ControlPersist=60")
	assert.Equal(t, append(slices.Clone(master), "-T", "box", "--", "tmux", "-V"), own.Command([]string{"tmux", "-V"}),
		"every connection rides the master gmux owns, and none the master of the user's config")
	assert.Equal(t, append(slices.Clone(master), "-O", "check", "box"), own.CheckMaster())
	assert.Nil(t, Transport{Kind: "ssh", Dest: "box"}.CheckMaster(), "a host with no master of gmux's has none to ask")
	assert.Nil(t, Transport{Kind: "local"}.CheckMaster())
	// A program that ends with its connection has a connection of its own, which only the user's config ends.
	assert.Equal(t, []string{"ssh", "-F", "/etc/work", "-o", "ClearAllForwardings=yes", "-o", "ConnectTimeout=10",
		"-o", "ControlPath=none", "-tt", "-e", "none", "box", "--", "top"}, own.Terminal([]string{"top"}))
	for _, argv := range [][]string{own.Command([]string{"true"}), own.CheckMaster(), own.Terminal([]string{"true"}), own.Riding().Command([]string{"true"})} {
		assert.NotContains(t, argv, "stop", "gmux tells no master to stop")
		assert.NotContains(t, argv, "exit")
	}
}

func TestAHostBehindAJumpHostHasNoLimitOnItsConnect(t *testing.T) {
	far := Transport{Kind: "ssh", Dest: "box", Proxied: true}
	for _, argv := range [][]string{far.Command([]string{"true"}), far.Terminal([]string{"true"})} {
		assert.NotContains(t, argv, "ConnectTimeout=10", "the sign-in at the jump host is part of the connect, and it can wait for a person")
		assert.Contains(t, argv, "ConnectTimeout=120", "a connect that hangs behind the jump host still ends")
		assert.Contains(t, argv, "ClearAllForwardings=yes")
	}
	assert.Contains(t, far.Command([]string{"true"}), "ServerAliveInterval=2", "a connection that is up still ends when its host stops answering")
	assert.Contains(t, Transport{Kind: "ssh", Dest: "box"}.Command([]string{"true"}), "ConnectTimeout=10")

	// ssh is asked how it reaches the host by the try that connects, and each try asks again.
	asked := 0
	jumps := false
	box := Transport{Kind: "ssh", Dest: "box", Probe: func() bool { asked++; return jumps }}
	assert.Contains(t, box.Command([]string{"true"}), "ConnectTimeout=10")
	assert.Zero(t, asked, "building a command asks nothing: its caller can hold a lock")
	assert.Contains(t, box.resolved().Command([]string{"true"}), "ConnectTimeout=10")
	jumps = true
	assert.Contains(t, box.resolved().Command([]string{"true"}), "ConnectTimeout=120", "the network of the moment can put a jump host in the way")
	assert.Equal(t, 2, asked)
	assert.False(t, Transport{Kind: "local", Probe: func() bool { return true }}.resolved().Proxied)
}

func TestTheDirectoryOfTheMasterIsMadeAgainWhenItIsGone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gmux", "ssh")
	own := Transport{Kind: "ssh", Dest: "box", Master: filepath.Join(dir, "1")}
	own.Ready()
	require.DirExists(t, dir)
	require.NoError(t, os.RemoveAll(dir))
	own.Ready()
	assert.DirExists(t, dir, "a cleaner of temporary files took the directory while the server ran")
	Transport{Kind: "local"}.Ready()
}

func TestALinkComesUpAndCarriesTheProtocol(t *testing.T) {
	r := newRig(t, script(t, "up.sh"), Options{})
	assert.Equal(t, Idle, r.link.State().Phase)
	r.link.Connect()
	r.waitFor("up", phase(Up))

	require.Eventually(t, func() bool { return slices.Contains(r.driver().read(), "hello") }, wait, tick,
		"what the driver wrote never came back through cat")
	assert.Equal(t, "ready", r.driver().read()[0])
	s := r.link.State()
	assert.True(t, s.EverUp)
	assert.False(t, s.Prompt)
	assert.Equal(t, None, s.Failure)
	phases := []Phase{}
	for _, s := range r.reported() {
		phases = append(phases, s.Phase)
	}
	assert.Equal(t, []Phase{Connecting, Up}, phases)

	pid := r.link.pid()
	require.Positive(t, pid)
	r.link.Close()
	require.Eventually(t, func() bool { return gone(pid) }, wait, tick, "the transport outlived Close")
	assert.Equal(t, Idle, r.link.State().Phase)
	r.link.Connect()
	assert.Equal(t, Idle, r.link.State().Phase, "a closed link started again")
}

func TestThePromptTakesWhatTheUserTypes(t *testing.T) {
	dir := t.TempDir()
	var wakes atomic.Int32
	r := newRig(t, script(t, "prompt.sh", dir), Options{Wake: func() { wakes.Add(1) }})
	r.link.Connect()
	r.waitFor("prompting", prompting)
	assert.Contains(t, r.link.Console().Text(), "Password:")
	assert.Positive(t, wakes.Load())

	r.link.Console().Input([]byte("secret\r"))
	r.waitFor("up", phase(Up))
	s := r.link.State()
	assert.False(t, s.Prompt)
	assert.True(t, s.EverUp)
	assert.Equal(t, 1, starts(dir))
	assert.Equal(t, 1, r.count(func(s State) bool { return s.Prompt }), "the prompt was reported more than once")
}

func TestAWrongPasswordAsksAgain(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, script(t, "prompt.sh", dir), Options{})
	r.link.Connect()
	r.waitFor("prompting", prompting)
	r.link.Console().Input([]byte("wrong\r"))
	r.waitFor("prompting again", func(s State) bool { return prompting(s) && starts(dir) == 2 })
	retrying, ok := r.first(phase(Retrying))
	require.True(t, ok)
	assert.Equal(t, Auth, retrying.Failure)
	assert.Equal(t, "Permission denied (publickey,password).", retrying.Message)
	assert.False(t, retrying.Prompt)
	assert.Contains(t, r.link.Console().Text(), "Permission denied")

	// The next prompt waits for the user, and starts nothing more by itself.
	require.Never(t, func() bool { return starts(dir) > 2 }, calm, tick, "the link answered a prompt by itself")
	r.link.Console().Input([]byte("secret\r"))
	r.waitFor("up", phase(Up))
}

func TestEveryFailureRetriesAndKeepsItsReasonAndTime(t *testing.T) {
	r := newRig(t, script(t, "missing.sh"), Options{})
	r.link.Connect()
	require.Eventually(t, func() bool { return r.count(phase(Retrying)) >= 3 }, wait, tick, "the link stopped starting")
	states := r.reported()
	failed := slices.IndexFunc(states, phase(Retrying))
	require.Positive(t, failed)
	for _, s := range states[failed:] {
		assert.Equal(t, Missing, s.Failure)
		assert.Equal(t, "sh: 1: tmux: not found", s.Message, "an attempt after a failure shows the failure until it knows more")
		assert.Equal(t, states[0].Since, s.Since, "the link has been down since the first attempt")
	}
}

func TestARefusedConnectionRetriesForever(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, script(t, "refused.sh", dir), Options{})
	r.link.Connect()
	require.Eventually(t, func() bool { return starts(dir) >= 4 }, wait, tick, "the link stopped starting")

	assert.Contains(t, []Phase{Retrying, Connecting}, r.link.State().Phase)
	retrying, ok := r.first(phase(Retrying))
	require.True(t, ok)
	assert.Equal(t, Network, retrying.Failure)
	assert.Equal(t, "ssh: connect to host box port 22: Connection refused", retrying.Message)
	assert.False(t, retrying.EverUp)
}

func TestADroppedConnectionComesBackByItself(t *testing.T) {
	r := newRig(t, script(t, "up.sh"), Options{})
	r.link.Connect()
	r.waitFor("up", phase(Up))
	pid := r.link.pid()
	require.Positive(t, pid)

	require.NoError(t, syscall.Kill(pid, syscall.SIGKILL))
	require.Eventually(t, func() bool { _, ok := r.first(phase(Retrying)); return ok }, wait, tick,
		"the link never noticed the drop")
	r.waitFor("up again", phase(Up))
	assert.True(t, r.link.State().EverUp)
	assert.NotEqual(t, pid, r.link.pid())

	retrying, _ := r.first(phase(Retrying))
	assert.Equal(t, Network, retrying.Failure)
	assert.Equal(t, "the connection ended", retrying.Message)
	assert.True(t, retrying.EverUp)
}

func TestASilentTransportIsNoAnswer(t *testing.T) {
	r := newRig(t, script(t, "silent.sh"), Options{Patience: 50 * time.Millisecond})
	r.link.Connect()
	require.Eventually(t, func() bool { return r.count(phase(Connecting)) >= 2 }, wait, tick, "the link never retried")

	retrying, ok := r.first(phase(Retrying))
	require.True(t, ok)
	assert.Equal(t, Network, retrying.Failure)
	assert.Equal(t, "no answer", retrying.Message)
}

func TestAMissingCommandRetries(t *testing.T) {
	r := newRig(t, script(t, "missing.sh"), Options{})
	r.link.Connect()
	r.waitFor("retrying", phase(Retrying))
	s := r.link.State()
	assert.Equal(t, Missing, s.Failure)
	assert.Equal(t, "sh: 1: tmux: not found", s.Message)
	require.Eventually(t, func() bool { return r.count(phase(Connecting)) >= 2 }, wait, tick, "the link never retried")
}

// deafDriver never hears the other side, and says why once its output ends.
type deafDriver struct {
	argv []string
	err  error
}

func (d deafDriver) Command() []string { return d.argv }

func (d deafDriver) Run(_ context.Context, in io.Reader, _ io.Writer, _ func()) error {
	_, _ = io.Copy(io.Discard, in)
	return d.err
}

func TestATransportThatExitsWithNoWordShowsWhatTheDriverRead(t *testing.T) {
	r := newRig(t, nil, Options{})
	r.link.o.Driver = deafDriver{argv: []string{"sh", "-c", "exit 1"}, err: errors.New("tmux exited:\tlost server")}
	r.link.Connect()
	r.waitFor("retrying", phase(Retrying))
	s := r.link.State()
	assert.Equal(t, Unknown, s.Failure)
	assert.Equal(t, "tmux exited: lost server", s.Message)

	r.link.Disconnect()
	r.link.o.Driver = deafDriver{argv: []string{"sh", "-c", "exit 1"}}
	r.link.Connect()
	r.waitFor("retrying again", func(s State) bool { return s.Phase == Retrying && s.Message != "tmux exited: lost server" })
	assert.Equal(t, "the transport exited with status 1", r.link.State().Message)
}

func TestAHostThatCannotWaitForTheTransportEndsTheAttempt(t *testing.T) {
	r := newRig(t, script(t, "silent.sh"), Options{})
	var leader atomic.Int64
	r.link.awaitExit = func(pid int) error {
		leader.Store(int64(pid))
		return syscall.ENOSYS
	}
	r.link.Connect()
	r.waitFor("retrying", phase(Retrying))
	r.link.Disconnect()
	s, ok := r.first(phase(Retrying))
	require.True(t, ok)
	assert.Equal(t, Unknown, s.Failure)
	assert.Equal(t, "wait for the transport: function not implemented", s.Message)
	require.Eventually(t, r.link.settled, wait, tick, "the attempt never ended")
	require.NotZero(t, leader.Load())
	assert.True(t, gone(int(leader.Load())), "the transport still runs")
}

func TestStopReturnsWhenTheHostCannotWaitForTheTransport(t *testing.T) {
	p, err := start(script(t, "silent.sh"), func(int) error { return syscall.ENOSYS })
	require.NoError(t, err)
	defer p.master.Close()
	defer p.stdin.Close()
	defer p.stdout.Close()
	stopped := make(chan struct{})
	go func() {
		p.stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(wait):
		t.Fatal("stop never returned")
	}
	assert.ErrorIs(t, p.waitErr, syscall.ENOSYS)
	assert.Equal(t, -1, p.status)
}

func TestEnterOnAStoppedLinkRunsResumeInPlaceOfConnect(t *testing.T) {
	var resumed atomic.Int64
	r := newRig(t, script(t, "silent.sh"), Options{})
	r.link.o.Resume = func() { resumed.Add(1) }
	r.link.Console().Input([]byte("x"))
	assert.Zero(t, resumed.Load(), "a key that is not enter starts nothing")
	r.link.Console().Input([]byte("\r"))
	assert.EqualValues(t, 1, resumed.Load())
	assert.Equal(t, Idle, r.link.State().Phase, "the link started by itself beside Resume")
}

func TestDisconnectStopsTheRetries(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, script(t, "refused.sh", dir), Options{})
	r.link.Connect()
	require.Eventually(t, func() bool { return starts(dir) >= 2 }, wait, tick, "the link stopped starting")

	r.link.Disconnect()
	assert.Equal(t, Idle, r.link.State().Phase)
	require.Eventually(t, r.link.settled, wait, tick, "the last attempt never ended")
	stopped := starts(dir)
	require.Never(t, func() bool { return starts(dir) > stopped }, calm, tick, "the link started after Disconnect")
	assert.Equal(t, Idle, r.link.State().Phase)

	r.link.Connect()
	require.Eventually(t, func() bool { return starts(dir) > stopped }, wait, tick, "Connect did not start the link")
}

func TestLinksThatShareAGateSignInOneAtATime(t *testing.T) {
	gate := NewGate()
	dir := t.TempDir()
	first := newRig(t, script(t, "prompt.sh", dir), Options{Gate: gate})
	second := newRig(t, script(t, "up.sh"), Options{Gate: gate})
	first.link.Connect()
	first.waitFor("prompting", prompting)
	second.link.Connect()
	require.Never(t, func() bool { return second.link.pid() != 0 }, calm, tick, "the second link started while the first signed in")
	assert.Equal(t, Connecting, second.link.State().Phase)

	first.link.Console().Input([]byte("secret\r"))
	first.waitFor("up", phase(Up))
	second.waitFor("up", phase(Up))
}

func TestALinkThatAConnectionCarriesTakesNoTurnAtTheGate(t *testing.T) {
	gate := NewGate()
	first := newRig(t, script(t, "prompt.sh", t.TempDir()), Options{Gate: gate})
	second := newRig(t, script(t, "up.sh"), Options{Gate: gate})
	second.link.carried = func(context.Context) bool { return true }
	first.link.Connect()
	first.waitFor("prompting", prompting)
	second.link.Connect()
	second.waitFor("up while the first still holds the gate", phase(Up))
	assert.True(t, prompting(first.link.State()))
}

// A try that rides a master signs in nowhere. When it fails, the next try takes its turn at the gate, with a
// sign-in of its own.
func TestATryAfterARideThatFailedTakesItsTurn(t *testing.T) {
	gate := NewGate()
	dir := t.TempDir()
	holder := newRig(t, script(t, "prompt.sh", t.TempDir()), Options{Gate: gate})
	holder.link.Connect()
	holder.waitFor("prompting", prompting)

	rider := newRig(t, script(t, "refused.sh", dir), Options{Gate: gate})
	rider.link.carried = func(context.Context) bool { return true }
	rider.link.Connect()
	require.Eventually(t, func() bool { return starts(dir) == 1 }, wait, tick, "the ride never started")
	rider.waitFor("at the gate for its next try", phase(Connecting))
	require.Never(t, func() bool { return starts(dir) > 1 }, calm, tick, "the link rode again, or took no turn")
	assert.Equal(t, "the connection that carried the link is gone", rider.link.State().Message)

	assert.Equal(t, append(sshOwn("ssh", "-o", "ControlMaster=no", "-o", "PubkeyAuthentication=no", "-o", "BatchMode=yes"),
		"-o", "ControlMaster=auto", "-o", "ControlPath=/tmp/m", "-o", "ControlPersist=60", "-T", "box", "--", "true"),
		Transport{Kind: "ssh", Dest: "box", Master: "/tmp/m", Persist: time.Minute}.Riding().Command([]string{"true"}),
		"ssh keeps the first value of an option, so a ride makes no master")
	assert.Equal(t, []string{"true"}, Transport{Kind: "local"}.Riding().Command([]string{"true"}))
}

func TestALinkThatComesUpStartsTheLinksOfItsHostThatWaitToTryAgain(t *testing.T) {
	gate := NewGate()
	dir := t.TempDir()
	// The first link would wait an hour for its next try.
	first := newRig(t, script(t, "refused.sh", dir), Options{Gate: gate, Retry: time.Hour})
	second := newRig(t, script(t, "up.sh"), Options{Gate: gate})
	first.link.Connect()
	first.waitFor("retrying", phase(Retrying))
	require.Equal(t, 1, starts(dir))
	second.link.Connect()
	second.waitFor("up", phase(Up))
	require.Eventually(t, func() bool { return starts(dir) >= 2 }, wait, tick, "the first link still waits for its next try")

	// A link the user stopped stays stopped.
	first.link.Disconnect()
	stopped := starts(dir)
	gate.wake(second.link)
	require.Never(t, func() bool { return starts(dir) > stopped }, calm, tick)
}

func TestAFailedSignInGivesTheGateToTheNextLink(t *testing.T) {
	gate := NewGate()
	first := newRig(t, script(t, "refused.sh", t.TempDir()), Options{Gate: gate})
	second := newRig(t, script(t, "up.sh"), Options{Gate: gate})
	first.link.Connect()
	first.waitFor("retrying", phase(Retrying))
	second.link.Connect()
	second.waitFor("up", phase(Up))
}

func TestALinkThatWaitsAtTheGateStopsAtOnce(t *testing.T) {
	gate := NewGate()
	first := newRig(t, script(t, "prompt.sh", t.TempDir()), Options{Gate: gate})
	second := newRig(t, script(t, "up.sh"), Options{Gate: gate})
	first.link.Connect()
	first.waitFor("prompting", prompting)
	second.link.Connect()
	second.link.Disconnect()
	require.Eventually(t, second.link.settled, wait, tick, "the attempt at the gate never ended")
	assert.Equal(t, Idle, second.link.State().Phase)
}

func TestTheConsoleDrawsTheTransportsTerminal(t *testing.T) {
	r := newRig(t, script(t, "prompt.sh", t.TempDir()), Options{})
	r.link.Connect()
	r.waitFor("prompting", prompting)

	var text string
	r.link.Console().Draw(func(f mux.Frame) {
		text = f.Screen.String()
		assert.Zero(t, f.Offset)
		assert.False(t, f.Selected)
	})
	assert.Contains(t, text, "Password:")
}
