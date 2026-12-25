package hosts

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml/input"
)

// plainTools are the programs of a plain machine that the lines of a host with no tmux run. optionalTools are
// those only some machines have.
var (
	plainTools    = []string{"script", "mkfifo", "split", "tail", "stty", "cat", "wc", "sleep", "rm", "mkdir", "mv", "tty", "ps", "head", "tr"}
	optionalTools = []string{"setsid", "perl"}
)

// systemTool is a program in a system directory of this machine. A stand-in earlier on the PATH is not the host's.
func systemTool(name string) (string, error) {
	for _, dir := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return path, nil
		}
	}
	return exec.LookPath(name)
}

// barePath makes the PATH of a host with neither a gmux nor a tmux, but for the programs given. It has the tools
// of a plain machine, less those named in without.
func barePath(t *testing.T, programs map[string]string, without ...string) string {
	t.Helper()
	dir, _ := farPath(t, programs)
	for _, tool := range append(append([]string(nil), plainTools...), optionalTools...) {
		if slices.Contains(without, tool) {
			continue
		}
		path, err := systemTool(tool)
		if err != nil && slices.Contains(optionalTools, tool) {
			continue
		}
		require.NoError(t, err, "the test needs %s on this machine", tool)
		require.NoError(t, os.Symlink(path, filepath.Join(dir, tool)))
	}
	return dir
}

// bareManager is a manager whose host far is this machine with the PATH given. The server is named one.
func bareManager(t *testing.T, path string) *Manager {
	t.Helper()
	m := autoManager(t, path)
	// This runs after the server of the test is over, and before the directories of the test go.
	t.Cleanup(endKept)
	t.Cleanup(func() { m.Shutdown(time.Second) })
	return m
}

// endKept ends each program the host of a test still keeps. A host keeps a program past the end of its server.
// The holder of one writes into the directory of the test while that directory is taken away.
func endKept() {
	var pids []int
	for _, name := range []string{"holder", "spid", "pid", "feed"} {
		files, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "gmux-"+strconv.Itoa(os.Getuid()), "kept", "*", "*", name))
		for _, file := range files {
			said, _ := os.ReadFile(file)
			if pid, err := strconv.Atoi(strings.TrimSpace(string(said))); err == nil && pid > 1 {
				pids = append(pids, pid)
				// The holder leads a group of its own, and what it started is in that group.
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	}
	deadline := time.Now().Add(wait)
	for _, pid := range pids {
		for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
			time.Sleep(tick)
		}
	}
}

// sameHost is a second manager for the host of bareManager, as a later server of the same name sees it.
func sameHost(t *testing.T, orphans func(host string, orphans []mux.Orphan)) *Manager {
	t.Helper()
	m := New(Options{
		Registry: func() (Registry, error) { return Registry{Hosts: []Host{{Name: "far", Kind: "local"}}}, nil },
		Owner:    "one", Logf: t.Logf, Orphans: orphans,
	})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	return m
}

func bareSession(t *testing.T, m *mux.Mux, script string) (*mux.Session, *mux.Pane) {
	t.Helper()
	s, err := m.NewSession(mux.SessionOptions{
		Cols: 60, Rows: 20, Spawn: mux.Spawn{Host: "far", Command: []string{"sh", "-c", script}},
	})
	require.NoError(t, err)
	return s, m.ActivePane(s)
}

// keptPrograms are the directories of the programs the host of a test keeps for the server one.
func keptPrograms(t *testing.T) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "gmux-"+strconv.Itoa(os.Getuid()), "kept", "one", "*"))
	require.NoError(t, err)
	return dirs
}

// keepsNothing waits until the host of a test keeps no program for the server one.
func keepsNothing(t *testing.T) {
	t.Helper()
	if !assert.Eventually(t, func() bool { return len(keptPrograms(t)) == 0 }, wait, tick) {
		files, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "gmux-"+strconv.Itoa(os.Getuid()), "kept", "one", "*", "*"))
		require.FailNow(t, "the host still keeps a program", "%v", files)
	}
}

// keptOf is the carrier of the program a manager keeps on the host far.
func keptOf(t *testing.T, m *Manager) *kept {
	t.Helper()
	var k *kept
	require.Eventually(t, func() bool {
		m.mu.Lock()
		h := m.hosts["far"]
		m.mu.Unlock()
		if h == nil {
			return false
		}
		h.mu.Lock()
		remotes := append([]*remote(nil), h.remotes...)
		h.mu.Unlock()
		if len(remotes) != 1 {
			return false
		}
		k, _ = remotes[0].carried().(*kept)
		return k != nil
	}, wait, tick, "the program never got a connection of its own")
	return k
}

// recorder is a pane that keeps the bytes of its program.
type recorder struct {
	mu   sync.Mutex
	out  bytes.Buffer
	info mux.LinkInfo
}

func (r *recorder) Output(b []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.out.Write(b)
}

func (r *recorder) Replace(snap mux.Snapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.out.Reset()
	r.out.Write(snap.Bytes)
}

func (r *recorder) Link(info mux.LinkInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.info = info
}

func (r *recorder) Wake() {}

func (r *recorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.out.String()
}

// says waits for a text in what the program of a recorder wrote.
func says(t *testing.T, r *recorder, text string) {
	t.Helper()
	require.Eventually(t, func() bool { return strings.Contains(r.text(), text) }, wait, tick, "the program never wrote %q: %q", text, r.text())
}

// ended waits for a program to end, and returns how it did.
func ended(t *testing.T, b mux.Backend) (int, string) {
	t.Helper()
	select {
	case <-b.Done():
	case <-time.After(wait):
		require.FailNow(t, "the program never ended")
	}
	return b.Exit()
}

func spawnOn(command string) mux.RemoteSpawn {
	return mux.RemoteSpawn{Command: []string{"sh", "-c", command}, Env: []string{"TERM=xterm-256color"}, Cols: 60, Rows: 20}
}

func TestAHostWithNoGmuxAndNoTmuxKeepsAProgramWithScript(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil))
	m := newMux(t, manager)
	s, p := bareSession(t, m, `stty -echo; echo up-$((1+2)) $TERM $COLORTERM; while read l; do echo "got-$l $(stty size)"; done`)
	shows(t, p, "up-3 xterm-256color truecolor")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	assert.Equal(t, "far", p.Info().Host)
	p.Input([]byte("typed\r"))
	shows(t, p, "got-typed 20 60")
	assert.Contains(t, manager.Describe("far"), "script keeps the programs")

	m.Attach(s, 1, 90, 30)
	require.Eventually(t, func() bool {
		p.Input([]byte("sized\r"))
		return strings.Contains(p.Capture(), "got-sized 30 90")
	}, wait, 20*tick, "the terminal of the program never took the size of the pane: %q", p.Capture())
}

func TestANewServerFindsAProgramThatScriptKeptAgain(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	first := bareManager(t, barePath(t, nil))
	m := mux.New(mux.Config{Shell: "/bin/sh", Scrollback: 2000, Hosts: first})
	_, p := bareSession(t, m, `stty -echo; echo before; while read l; do echo "got-$l"; done`)
	shows(t, p, "before")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	state := m.Save()
	m.Release()
	require.Eventually(t, m.Empty, wait, tick)
	first.Shutdown(time.Second)
	require.Len(t, keptPrograms(t), 1, "a released program stays on its host")

	second := sameHost(t, nil)
	next := newMux(t, second)
	second.Hold()
	n, err := next.Restore(state, nil)
	second.Resume()
	require.NoError(t, err)
	require.Equal(t, 1, n)
	s, err := next.Find(state.Sessions[0].Name)
	require.NoError(t, err)
	p = next.ActivePane(s)
	shows(t, p, "before")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	p.Input([]byte("after\r"))
	shows(t, p, "got-after")
	assert.Len(t, keptPrograms(t), 1, "the program came back, and no second one started")
}

func TestAKeptProgramGoesOnWhereItsConnectionEnded(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil))
	m := newMux(t, manager)
	_, p := bareSession(t, m, `i=0; while sleep 0.2; do i=$((i+1)); printf 'tick-%02d.\n' $i; done`)
	shows(t, p, "tick-02.")
	k := keptOf(t, manager)
	k.link.Disconnect()
	require.Eventually(t, func() bool { return k.link.State().Phase == link.Idle }, wait, tick)
	time.Sleep(time.Second)
	k.link.Connect()
	shows(t, p, "tick-12.")
	text := p.Capture()
	for i := 1; i <= 12; i++ {
		tick := fmt.Sprintf("tick-%02d.", i)
		assert.Equal(t, 1, strings.Count(text, tick), "%s is on the screen one time: %q", tick, text)
	}
}

func TestDisconnectingAHostDropsTheConnectionOfAKeptProgramToo(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil))
	m := newMux(t, manager)
	_, p := bareSession(t, m, `stty -echo; echo ready; while read l; do echo "got-$l"; done`)
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	require.NoError(t, manager.Disconnect("far"))
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkWaiting }, wait, tick,
		"the pane never showed that its host is disconnected")
	require.Len(t, keptPrograms(t), 1, "the program stays on its host")
	require.NoError(t, manager.Connect("far"))
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	p.Input([]byte("back\r"))
	shows(t, p, "got-back")
	// The end of the test closes the pane, and only a keeper that is up takes the end of its program.
	require.Eventually(t, func() bool { return slices.Contains(manager.Up(), "far") }, wait, tick)
}

func TestEnterInAPaneOfADisconnectedHostConnectsTheWholeHost(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil))
	m := newMux(t, manager)
	_, p := bareSession(t, m, `stty -echo; echo ready; while read l; do echo "got-$l"; done`)
	shows(t, p, "ready")
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	require.NoError(t, manager.Disconnect("far"))
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkWaiting }, wait, tick)
	require.Empty(t, manager.Up())

	// The pane shows the connection of its own program. Enter there starts the link of the host too.
	p.Key(input.Key{Code: input.KeyEnter})
	require.Eventually(t, func() bool { return p.Info().Link == mux.LinkUp }, wait, tick)
	require.Eventually(t, func() bool { return slices.Contains(manager.Up(), "far") }, wait, tick,
		"enter connected the program and left its host disconnected")
	p.Input([]byte("back\r"))
	shows(t, p, "got-back")
}

func TestAKeptProgramWritesMoreThanOneFileHolds(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil))
	rec := &recorder{}
	const size = 20 << 20
	b, err := manager.Spawn("far", spawnOn(`stty -echo -onlcr; head -c `+strconv.Itoa(size)+` /dev/zero | tr '\0' x; echo the-end; exec cat`), rec)
	require.NoError(t, err)
	// The program keeps its output in the directory the test removes, so the host ends it first.
	t.Cleanup(func() {
		b.Close()
		keepsNothing(t)
	})
	require.Eventually(t, func() bool { return strings.HasSuffix(strings.TrimSpace(rec.text()), "the-end") }, 6*wait, tick,
		"the program never wrote all of its output")
	text := rec.text()
	assert.Equal(t, size, strings.Count(text, "x"), "every byte came one time")
	assert.Equal(t, int64(len(text)), keptOf(t, manager).at())
	require.NoError(t, b.Write([]byte("more\n")))
	says(t, rec, "more")
}

func TestAKeptProgramIsFoundAgainWhereAFileOfItsOutputIsFull(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil))
	rec := &recorder{}
	// The program fills one file to its last byte and waits, so the next file is not there yet.
	const size = 8 << 20
	b, err := manager.Spawn("far", spawnOn(`stty -echo -onlcr; head -c `+strconv.Itoa(size)+` /dev/zero | tr '\0' x; exec cat`), rec)
	require.NoError(t, err)
	// The program keeps its output in the directory the test removes, so the host ends it first.
	t.Cleanup(func() {
		b.Close()
		keepsNothing(t)
	})
	k := keptOf(t, manager)
	require.Eventually(t, func() bool { return k.at() == size }, 6*wait, tick, "the program never wrote all of its output")
	k.link.Disconnect()
	require.Eventually(t, func() bool { return k.link.State().Phase == link.Idle }, wait, tick)
	k.link.Connect()
	require.Eventually(t, func() bool {
		_ = b.Write([]byte("more\n"))
		return strings.Contains(rec.text(), "more")
	}, wait, 20*tick, "the program was not found again at the end of a full file")
	assert.Equal(t, size, strings.Count(rec.text(), "x"), "every byte came one time")
}

func TestAProgramWhoseHolderIsGoneEndsAndLeavesNothing(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil))
	rec := &recorder{}
	b, err := manager.Spawn("far", spawnOn(`echo up; exec sleep 1000`), rec)
	require.NoError(t, err)
	says(t, rec, "up")
	dirs := keptPrograms(t)
	require.Len(t, dirs, 1)
	// The holder writes its own process there before it starts script.
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dirs[0], "spid"))
		return err == nil
	}, wait, tick)
	said, err := os.ReadFile(filepath.Join(dirs[0], "holder"))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(said)))
	require.NoError(t, err)
	// The holder runs in a session of its own, so the end of that whole group is the end of what keeps the program.
	require.NoError(t, syscall.Kill(-pid, syscall.SIGKILL))
	_, why := ended(t, b)
	assert.Contains(t, why, "is gone")
	keepsNothing(t)
}

func TestAKeptProgramEndsWithItsStatusAndLeavesNothing(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil))
	rec := &recorder{}
	b, err := manager.Spawn("far", spawnOn(`echo done; exit 7`), rec)
	require.NoError(t, err)
	status, why := ended(t, b)
	assert.Equal(t, 7, status)
	assert.Empty(t, why)
	assert.Contains(t, rec.text(), "done")
	keepsNothing(t)
}

func TestClosingAKeptProgramEndsItOnItsHost(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil))
	rec := &recorder{}
	b, err := manager.Spawn("far", spawnOn(`echo $$ >"$HOME/pid"; echo up; exec sleep 1000`), rec)
	require.NoError(t, err)
	says(t, rec, "up")
	said, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "pid"))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(said)))
	require.NoError(t, err)
	require.NoError(t, syscall.Kill(pid, 0), "the program runs before the pane closes")
	b.Close()
	ended(t, b)
	keepsNothing(t)
	require.Eventually(t, func() bool { return syscall.Kill(pid, 0) != nil }, wait, tick, "the program still runs")
}

func TestAServerHearsOfTheKeptProgramsNoPaneHolds(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	first := bareManager(t, barePath(t, nil))
	rec := &recorder{}
	b, err := first.Spawn("far", spawnOn(`stty -echo; echo before; exec cat`), rec)
	require.NoError(t, err)
	says(t, rec, "before")
	b.Release()
	first.Shutdown(time.Second)

	heard := make(chan []mux.Orphan, 1)
	second := sameHost(t, func(host string, orphans []mux.Orphan) {
		assert.Equal(t, "far", host)
		heard <- orphans
	})
	require.NoError(t, second.Connect("far"))
	var orphans []mux.Orphan
	select {
	case orphans = <-heard:
	case <-time.After(wait):
		require.FailNow(t, "the server never heard of the program")
	}
	require.Len(t, orphans, 1)
	assert.Equal(t, b.Key(), orphans[0].Key)

	again := &recorder{}
	back, err := second.Adopt("far", orphans[0].Key, mux.RemoteSpawn{Cols: 60, Rows: 20}, again)
	require.NoError(t, err)
	t.Cleanup(back.Close)
	says(t, again, "before")
	require.NoError(t, back.Write([]byte("after\n")))
	says(t, again, "after")
}

func TestAHostWithNoScriptRunsAProgramThatEndsWithItsConnection(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	manager := bareManager(t, barePath(t, nil, "script"))
	rec := &recorder{}
	b, err := manager.Spawn("far", spawnOn(`stty -echo; echo up-$((1+2)) $TERM $COLORTERM $(stty size); read l; echo "got-$l"; exit 5`), rec)
	require.NoError(t, err)
	says(t, rec, "up-3 xterm-256color truecolor 20 60")
	require.Eventually(t, func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return rec.info.State == mux.LinkUp
	}, wait, tick)
	assert.Contains(t, manager.Describe("far"), "a program ends with its connection")
	assert.Empty(t, keptPrograms(t), "the host keeps nothing")
	require.NoError(t, b.Write([]byte("typed\r")))
	says(t, rec, "got-typed")
	status, _ := ended(t, b)
	assert.Equal(t, 5, status)

	gone := &recorder{}
	old, err := manager.Adopt("far", "0123456789ab", mux.RemoteSpawn{Cols: 60, Rows: 20}, gone)
	require.NoError(t, err)
	_, why := ended(t, old)
	assert.Contains(t, why, "far keeps no program", "a program of an earlier server ended with that server's connection")
}

func TestAHostGoesOnPastAGmuxAndATmuxThatDoNotStart(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	noLoader := `echo "APE: no apeld-linux-amd64 on this host, and nowhere to put the embedded one" >&2; exit 121`
	outsideBinDirs(t)
	keeper := (&host{m: &Manager{o: Options{Owner: "one"}}, cfg: Host{Name: "far"}}).Command()

	path, said := farPath(t, map[string]string{"gmux": noLoader, "tmux": farTmux})
	neither := barePath(t, map[string]string{"gmux": noLoader, "tmux": "exit 1"})
	last := barePath(t, map[string]string{"gmux": noLoader, "tmux": "exit 1"}, "script")
	out := line(t, path, t.TempDir(), keeper)
	assert.Contains(t, out, "gmux: "+filepath.Join(path, "gmux")+" does not start: APE: no apeld-linux-amd64",
		"the console of the link says why the gmux is passed by")
	data, err := os.ReadFile(said)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	assert.Equal(t, "tmux -L gmux-one -u -C attach-session -t $5", lines[len(lines)-1],
		"the tmux of the host keeps the programs when its gmux does not start")
	names, err := autoManager(t, path).Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"both", "logs", "gmux"}, names, "the sessions of the tmux are listed all the same")

	assert.Regexp(t, regexp.QuoteMeta(bareMark)+`(linux|bsd)\n`, line(t, neither, t.TempDir(), keeper), "script keeps the programs when no tmux starts")
	assert.Contains(t, line(t, last, t.TempDir(), keeper), bareMark+"raw the host has no script\n", "a host with no script keeps nothing, and says why")
}

func TestAHostGoesOnPastAKeeperThatStartsAndDoesNotComeUp(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	gmux := `case "$1" in --help) ;; *) echo "gmux: its server does not start" >&2; exit 1 ;; esac`
	tmux := `case "$1" in -V) echo tmux 3.4 ;; *) echo "tmux: its server does not start" >&2; exit 1 ;; esac`
	autoManager(t, barePath(t, map[string]string{"gmux": gmux, "tmux": tmux}))
	l := &logs{t: t}
	m := New(Options{
		Registry: func() (Registry, error) { return Registry{Hosts: []Host{{Name: "far", Kind: "local"}}}, nil },
		Owner:    "one", Retry: 100 * time.Millisecond, Logf: l.logf,
	})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	rec := &recorder{}
	b, err := m.Spawn("far", spawnOn(`echo up; exec cat`), rec)
	require.NoError(t, err)
	says(t, rec, "up")
	assert.True(t, l.said("started and did not come up"), "the log says which keeper the host passed by")
	assert.Contains(t, m.Describe("far"), "script keeps the programs", "the host went on to the next keeper that works")
	b.Close()
	ended(t, b)
	keepsNothing(t)
}

func TestTheScriptsOfAHostAreOneLineThatAShellReads(t *testing.T) {
	lines := map[string][]string{
		"keeper": autoKeeper("gmux", "one", 0, nil, true, false), "windows": autoWindows("one"), "kept": keptLine("one"),
		"raw": rawLine("/tmp", []string{"A=b"}, []string{"sh"}),
	}
	for name, argv := range lines {
		require.Equal(t, []string{"sh", "-c"}, argv[:2], name)
		script := argv[2]
		assert.NotContains(t, script, "\n", "%s: a login shell that is csh ends the command at a line break", name)
		for i := 0; i < len(script); i++ {
			if script[i] == '!' {
				require.Less(t, i+1, len(script), name)
				assert.Equal(t, byte(' '), script[i+1], "%s: a login shell that is csh reads its history at %q", name, script[max(0, i-20):i+2])
			}
		}
		out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput()
		assert.NoError(t, err, "%s: %s", name, out)
	}
	assert.Contains(t, keeperSh, strings.ReplaceAll(bareMark, "%", "%%"), "the keeper prints the mark the client reads")
	assert.Contains(t, keptSh, strings.ReplaceAll(keptMark, "%", "%%"), "the script prints the mark the client reads")
}

func TestAWordReachesAScriptWhole(t *testing.T) {
	for _, word := range []string{"", "plain", "it's a \"word\"", "-c", "50% off\\n", "two\nlines\n", "tab\there", "ünïcode ✓", "$HOME `id` !x"} {
		out, err := exec.Command("sh", "-c", oneLine(libSh)+`; dec "$1"; printf %s "$v"`, "gmux", encode(word)).Output()
		require.NoError(t, err)
		assert.Equal(t, word, string(out))
	}
}
