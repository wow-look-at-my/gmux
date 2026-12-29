package hosts

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// farPath makes the PATH of a host: the tools a shell line needs, and a script for each program given. A script
// writes its arguments to the file said, then runs its body.
func farPath(t *testing.T, programs map[string]string) (dir, said string) {
	t.Helper()
	dir = t.TempDir()
	said = filepath.Join(dir, "said")
	for _, tool := range []string{"sh", "sed", "grep", "id", "awk", "ls", "readlink"} {
		path, err := systemTool(tool)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(path, filepath.Join(dir, tool)))
	}
	for name, body := range programs {
		script := "#!/bin/sh\necho \"" + name + " $*\" >>" + said + "\n" + body + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700))
	}
	return dir, said
}

// farGmux is a gmux with sessions of a user. farTmux is a tmux with the session a server marked as its own, and
// sessions of a user. One of those is named gmux and holds an anchor window.
const (
	farGmux = `case "$*" in "session list --names") echo work; echo both;; esac`
	farTmux = `case "$*" in *"list-windows -a -F #{?"*) echo "k 1 w gmux-two-7"; echo "- 0 w both"; echo "- 0 wtwo/abc logs"; ` +
		`echo "- 1 w gmux"; echo "- 0 w gmux";; "has-session -t =both"|"has-session -t =logs") exit 0;; ` +
		`*has-session*) exit 1;; *new-session*) echo '$5';; -V) echo tmux 3.4;; esac`
)

// outsideBinDirs keeps the machine-wide directories a line searches for a
// program out of the host of a test.
func outsideBinDirs(t *testing.T, dirs ...string) {
	t.Helper()
	restore := binDirs
	binDirs = dirs
	t.Cleanup(func() { binDirs = restore })
}

// autoManager is a manager whose host far is this machine, with nothing said about what runs there.
func autoManager(t *testing.T, path string) *Manager {
	t.Helper()
	t.Setenv("PATH", path)
	outsideBinDirs(t)
	// The default directories of tmux and gmux hold no server or binary of the host running the test.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("GMUX_SOCKET", "")
	return New(Options{
		Registry: func() (Registry, error) { return Registry{Hosts: []Host{{Name: "far", Kind: "local"}}}, nil },
		Owner:    "one", Logf: t.Logf,
	})
}

func TestAHostNobodyDescribedListsTheSessionsOfItsGmuxAndOfItsTmux(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	both, _ := farPath(t, map[string]string{"gmux": farGmux, "tmux": farTmux})
	names, err := autoManager(t, both).Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"work", "both", "logs", "gmux"}, names,
		"a name is listed once. A session a server marked is not a user's. A session of a user is, whatever its name")
	require.NoError(t, autoManager(t, both).Connect("far"))

	onlyTmux, _ := farPath(t, map[string]string{"tmux": farTmux})
	names, err = autoManager(t, onlyTmux).Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"both", "logs", "gmux"}, names)
	require.NoError(t, autoManager(t, onlyTmux).Connect("far"))

	onlyGmux, _ := farPath(t, map[string]string{"gmux": farGmux})
	names, err = autoManager(t, onlyGmux).Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"work", "both"}, names)
	require.NoError(t, autoManager(t, onlyGmux).Connect("far"), "a host with a gmux needs no tmux")

	neither, _ := farPath(t, nil)
	names, err = autoManager(t, neither).Sessions("far")
	require.NoError(t, err)
	assert.Empty(t, names, "a host with neither has no sessions")
	require.NoError(t, autoManager(t, neither).Connect("far"), "a host with neither still runs a program")
}

func TestAHostNobodyDescribedListsNoMirrorOfAnOlderGmux(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	plain := `*--names*) echo "unknown flag: --names" >&2; exit 1;; "session list") ` +
		`echo "work: 1 windows (created Thu Dec  3 10:00:00 2026) [80x24]"; ` +
		`echo "view: 1 windows (created Thu Dec  3 10:00:00 2026) [80x24] @web"; ` +
		`echo "seen: 1 windows (created Thu Dec  3 10:00:00 2026) [80x24] (attached) @web";; esac`
	for name, script := range map[string]string{
		"a gmux with no --names":         `case "$*" in ` + plain,
		"a gmux with no --unless-server": `case "$*" in *--unless-server*) echo "unknown flag" >&2; exit 1;; *--names*) echo work;; esac`,
	} {
		path, _ := farPath(t, map[string]string{"gmux": script})
		manager := autoManager(t, path)
		manager.o.ID = "me"
		names, err := manager.Sessions("far")
		require.NoError(t, err, name)
		assert.Equal(t, []string{"work"}, names, name)
	}
}

// runs is what the programs of a host were started with when a host's command ran there.
func runs(t *testing.T, path, said string, argv []string) []string {
	t.Helper()
	outsideBinDirs(t)
	require.NoError(t, os.RemoveAll(said))
	cmd := exec.Command(filepath.Join(path, argv[0]), argv[1:]...)
	cmd.Env = []string{
		"PATH=" + path,
		"HOME=" + t.TempDir(),
		"TMUX_TMPDIR=" + t.TempDir(),
		"XDG_RUNTIME_DIR=" + t.TempDir(),
		"TMPDIR=" + t.TempDir(),
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	data, err := os.ReadFile(said)
	require.NoError(t, err)
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestAHostNobodyDescribedPicksItsGmuxOverItsTmux(t *testing.T) {
	keeper := (&host{m: &Manager{o: Options{Owner: "one"}}, cfg: Host{Name: "far"}}).Command()
	mirror := func(target string) []string {
		return (&host{m: &Manager{}, cfg: Host{Name: "far"}, mirror: &mirrorTarget{target: target}}).Command()
	}

	both, said := farPath(t, map[string]string{"gmux": farGmux, "tmux": farTmux})
	last := func(lines []string) string { return lines[len(lines)-1] }
	assert.Equal(t, "gmux server control", last(runs(t, both, said, keeper)), "the gmux there keeps the programs")
	assert.Equal(t, "gmux server control --attach work", last(runs(t, both, said, mirror("work"))))
	assert.Equal(t, "gmux server control --attach both", last(runs(t, both, said, mirror("both"))))
	assert.Equal(t, "tmux -u -C attach-session -t =logs", last(runs(t, both, said, mirror("logs"))), "a session only tmux has is tmux's")
	// A session that ended with its gmux server is no session of tmux. The gmux says so, and tmux is not asked to show it.
	assert.Equal(t, "gmux server control --attach gone", last(runs(t, both, said, mirror("gone"))), "the gmux answers for a session neither holds")
	assert.Equal(t, "gmux server control --attach it's", last(runs(t, both, said, mirror("it's"))), "a name reaches the host whole")

	// Each tmux here holds programs of the server in one place: its own socket, the shared one, the user's.
	windows := `"-L $L list-windows -a -F #{session_id} k#{@gmux_keeper} w#{@gmux}") echo "$W";; `
	for place, c := range map[string]struct{ socket, window, want string }{
		"its own session":       {"gmux-one", "\\$3 kone w", "tmux -L gmux-one -u -C attach-session -d -t $3"},
		"the socket all shared": {"gmux", "\\$1 k wone/abc", "tmux -L gmux -u -C attach-session -t $1"},
		"a session of the user": {"default", "\\$7 k wone/abc", "tmux -L default -u -C attach-session -t $7"},
	} {
		fake := `L=` + c.socket + `; W="` + c.window + `"; case "$*" in ` + windows + `-V) echo tmux 3.4;; esac`
		kept, said := farPath(t, map[string]string{"gmux": farGmux, "tmux": fake})
		assert.Equal(t, c.want, last(runs(t, kept, said, autoKeeper("gmux", "one", 0, []string{"abc"}, true, false))),
			"tmux keeps the programs of this server that are in %s", place)
	}
	// The user's socket holds a window of this server that no pane holds. It stays the user's, and the gmux keeps.
	stray := `case "$*" in "-L default list-windows"*) echo "\$7 k wone/abc";; -V) echo tmux 3.4;; esac`
	other, said := farPath(t, map[string]string{"gmux": farGmux, "tmux": stray})
	assert.Equal(t, "gmux server control", last(runs(t, other, said, keeper)))

	onlyTmux, said := farPath(t, map[string]string{"tmux": farTmux})
	made := runs(t, onlyTmux, said, keeper)
	require.GreaterOrEqual(t, len(made), 2)
	made = made[len(made)-2:]
	// One command makes the session and marks it, so no moment has a session with no mark or no client to hold it.
	assert.Regexp(t, `^tmux -L gmux-one new-session -d -P -F #\{session_id\} -s (gmux-one-\d+) -n gmux tmux wait-for gmux-anchor ; `+
		`set-option -s exit-unattached off ; set-option -t gmux-one-\d+ destroy-unattached off ; `+
		`set-option -t gmux-one-\d+ @gmux_keeper one ; set-option -w -t gmux-one-\d+: @gmux_internal 1$`, made[0],
		"the session is on the socket of this server alone, and no name of it is one a user picks")
	assert.Equal(t, "tmux -L gmux-one -u -C attach-session -t $5", made[1], "the keeper attaches to the session it made")
	assert.Equal(t, []string{"tmux -V", "tmux -u -C attach-session -t =logs"}, runs(t, onlyTmux, said, mirror("logs")),
		"the line asks the tmux whether it starts, then runs it")
	assert.Equal(t, "tmux -u -C attach-session -t =gone", last(runs(t, onlyTmux, said, mirror("gone"))), "tmux answers for a host with no gmux")
}

func TestAShellLineOfAHostIsOneLineWithNoExclamationMark(t *testing.T) {
	lines := map[string][]string{
		"keeper": autoKeeper("gmux", "one", 0, []string{"abc"}, true, false), "mirror": autoMirror("me", "it's"), "sessions": autoSessions("me"),
		"probe": autoProbe(), "windows": autoWindows("one"),
		"unanchor": autoUnanchor("one", "$1", anchorGuard("one"), "kill-session -t '$1'"),
		"carrier":  autoCarrier("me"), "named": tmuxKeeper([]string{"tmux", "-L", "it's"}, "gmux", "one", nil, true),
	}
	for name, argv := range lines {
		require.Equal(t, []string{"sh", "-c"}, argv[:2], name)
		assert.NotContains(t, argv[2], "\n", "%s: a login shell that is csh ends the command at a line break", name)
		assert.NotContains(t, argv[2], "!", "%s: a login shell that is csh reads its history at an exclamation mark", name)
	}
}

func TestATmuxThatFailsIsAnErrorAndATmuxWithNoServerHasNoSessions(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	broken := `case "$*" in *list-windows*) echo "server exited unexpectedly" >&2; exit 1;; esac`
	idle := `case "$*" in *list-windows*) echo "no server running on /tmp/tmux-1/default" >&2; exit 1;; esac`

	path, _ := farPath(t, map[string]string{"tmux": broken})
	_, err := autoManager(t, path).Sessions("far")
	require.ErrorContains(t, err, "server exited unexpectedly", "a tmux that fails is not a tmux with no sessions")

	path, _ = farPath(t, map[string]string{"gmux": farGmux, "tmux": broken})
	manager := autoManager(t, path)
	var log []string
	manager.o.Logf = func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) }
	for range 2 {
		names, err := manager.Sessions("far")
		require.NoError(t, err, "the gmux of a host comes first")
		assert.Equal(t, []string{"work", "both"}, names)
		require.NoError(t, manager.Connect("far"))
	}
	assert.Equal(t, []string{"far: its tmux did not answer, so gmux shows no session of that tmux: server exited unexpectedly"}, log, "the log says it one time")

	path, _ = farPath(t, map[string]string{"tmux": idle})
	names, err := autoManager(t, path).Sessions("far")
	require.NoError(t, err)
	assert.Empty(t, names)

	path, _ = farPath(t, map[string]string{"gmux": farGmux, "tmux": idle})
	names, err = autoManager(t, path).Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"work", "both"}, names, "the gmux there still lists its own")
}

// A tmux session the user closed here is still there while its tmux gives no answer.
func TestAViewTheUserClosedStaysClosedWhileTheTmuxOfItsHostIsSilent(t *testing.T) {
	t.Serial("the fake tmux of the host fails while a file exists, and the shell lines find that tmux by the PATH of the process")
	broken := filepath.Join(t.TempDir(), "broken")
	path, _ := farPath(t, map[string]string{
		"gmux": farGmux,
		"tmux": `case "$*" in *list-windows*) if [ -e ` + broken + ` ]; then echo "server exited unexpectedly" >&2; exit 1; fi; echo "- 0 w logs";; esac`,
	})
	manager := autoManager(t, path)
	m := newMux(t, manager)
	targets := func() []string {
		t.Helper()
		made, err := manager.Follow(m, "far")
		require.NoError(t, err)
		var names []string
		for _, s := range made {
			info, ok := m.Info(s)
			require.True(t, ok)
			names = append(names, info.Target)
			m.KillSession(s)
		}
		return names
	}
	assert.Equal(t, []string{"work", "both", "logs"}, targets())
	require.NoError(t, os.WriteFile(broken, nil, 0o600))
	assert.Empty(t, targets(), "the tmux went silent")
	require.NoError(t, os.Remove(broken))
	assert.Empty(t, targets(), "the tmux answers again, with a session the user closed")
}

// The programs of a server are where its keeper last found them. A tmux that fails there does not keep it from them.
func TestAKeeperWhoseProgramsAreInTheGmuxAsksNoTmux(t *testing.T) {
	path, said := farPath(t, map[string]string{"gmux": farGmux, "tmux": `echo "server exited unexpectedly" >&2; exit 1`})
	outsideBinDirs(t)
	manager := New(Options{Owner: "one", Logf: t.Logf})
	h := &host{m: manager, cfg: Host{Name: "far", Kind: "local"}, inGmux: true, remotes: []*remote{{key: "abc", started: true}}}
	assert.Equal(t, []string{"gmux server control"}, runs(t, path, said, h.Command())[1:], "the first call asks the gmux whether it starts")
}

func TestAHostWithACommandOfItsOwnRunsThatCommand(t *testing.T) {
	assert.False(t, Host{Name: "db", Tmux: []string{"tmux", "-L", "x"}}.auto())
	assert.False(t, Host{Name: "db", Gmux: true}.auto())
	assert.Equal(t, []string{"gmux", "server", "control"}, (&host{cfg: Host{Name: "db", Gmux: true}}).Command())
}

func TestAHostFindsGmuxOutsideItsNonInteractivePath(t *testing.T) {
	t.Serial("the test sets the PATH and HOME of the process, which are those of the host")
	path, _ := farPath(t, map[string]string{
		"tmux": `case "$*" in *list-windows*) echo "no server running on /tmp/tmux-1/default" >&2; exit 1;; esac`,
	})
	home := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	require.NoError(t, os.MkdirAll(localBin, 0o700))
	said := filepath.Join(home, "said")
	script := "#!/bin/sh\necho \"gmux $*\" >>" + said + "\n" + farGmux + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(localBin, "gmux"), []byte(script), 0o700))

	m := autoManager(t, path)
	t.Setenv("HOME", home)
	names, err := m.Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"work", "both"}, names, "a gmux in ~/.local/bin is found even when ssh leaves it off PATH")
	require.NoError(t, m.Connect("far"))

	cmd := exec.Command(filepath.Join(path, "sh"), autoMirror("", "work")[1:]...)
	cmd.Env = []string{
		"PATH=" + path,
		"HOME=" + home,
		"TMUX_TMPDIR=" + t.TempDir(),
		"XDG_RUNTIME_DIR=" + t.TempDir(),
		"TMPDIR=" + t.TempDir(),
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	data, err := os.ReadFile(said)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	assert.Equal(t, "gmux server control --attach work", lines[len(lines)-1])
}

// A session that the gmux of a host does not list is looked for in its tmux. A host with a gmux and no tmux has
// its gmux say why it shows none. A host with neither says what was found.
func TestAMirrorOfASessionNothingListsSaysWhatTheHostHas(t *testing.T) {
	t.Serial("the test sets the bin directories a line searches")
	outsideBinDirs(t)
	mirror := func(path string) (string, error) {
		cmd := exec.Command(filepath.Join(path, "sh"), autoMirror("", "gone")[1:]...)
		cmd.Env = []string{
			"PATH=" + path, "HOME=" + t.TempDir(), "TMUX_TMPDIR=" + t.TempDir(),
			"XDG_RUNTIME_DIR=" + t.TempDir(), "TMPDIR=" + t.TempDir(),
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	gone := `case "$*" in "server control --attach gone") echo "the gmux server that held the session is gone" >&2; exit 1;; esac`
	onlyGmux, _ := farPath(t, map[string]string{"gmux": farGmux + "\n" + gone})
	out, err := mirror(onlyGmux)
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "the gmux server that held the session is gone", "the words are the gmux's own")
	assert.NotContains(t, out, "tmux")
	neither, _ := farPath(t, nil)
	out, err = mirror(neither)
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "no gmux was found on the host, and no tmux was found on the host")
}

func TestAHostFindsGmuxInACommonBinDirectoryOutsideItsPath(t *testing.T) {
	t.Serial("the test sets the PATH of the process and the bin directories a line of it searches")
	path, _ := farPath(t, nil)
	bin := t.TempDir()
	script := "#!/bin/sh\n" + farGmux + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gmux"), []byte(script), 0o700))

	m := autoManager(t, path)
	outsideBinDirs(t, bin)
	names, err := m.Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"work", "both"}, names, "a gmux in a common bin directory is found even when ssh leaves it off PATH")
	require.NoError(t, m.Connect("far"), "the host has no tmux and needs none")
}

func TestAHostFindsARunningGmuxSocketWhenXDGIsUnset(t *testing.T) {
	t.Serial("the test sets the environment of the process, which is that of the host")
	if _, err := os.Stat("/proc/net/unix"); err != nil {
		t.Skip("only Linux lists listening unix sockets in /proc/net/unix")
	}
	dir, err := os.MkdirTemp("", "gm")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })

	sockDir := filepath.Join(dir, "gmux-"+strconv.Itoa(os.Getuid()))
	require.NoError(t, os.MkdirAll(sockDir, 0o700))
	sockPath := filepath.Join(sockDir, "default.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })

	// The fake gmux answers only when GMUX_SOCKET names the listening socket.
	checkSock := `if [ "$GMUX_SOCKET" = "` + sockPath + `" ]; then ` + farGmux + `; fi`
	path, _ := farPath(t, map[string]string{"gmux": checkSock})
	m := autoManager(t, path)
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("GMUX_SOCKET", "")

	names, err := m.Sessions("far")
	require.NoError(t, err)
	assert.Equal(t, []string{"work", "both"}, names, "the running gmux socket is found and exported as GMUX_SOCKET")
}

// far runs a shell line of a host whose home, temporary and runtime directories are the test's own. It returns
// what the programs of the host were started with, and those directories.
func far(t *testing.T, path, said, home string, argv []string) (calls []string, dirs []string) {
	t.Helper()
	outsideBinDirs(t)
	dirs = []string{home, t.TempDir(), t.TempDir(), t.TempDir()}
	cmd := exec.Command(filepath.Join(path, argv[0]), argv[1:]...)
	cmd.Env = []string{"PATH=" + path, "HOME=" + dirs[0], "TMUX_TMPDIR=" + dirs[1], "XDG_RUNTIME_DIR=" + dirs[2], "TMPDIR=" + dirs[3]}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	data, _ := os.ReadFile(said)
	return strings.Split(strings.TrimSpace(string(data)), "\n"), dirs
}

func TestAHostRunsTheNewestGmuxItHas(t *testing.T) {
	version := func(release string) string {
		return `case "$1" in version) echo "gmux version ` + release + ` (0123abc)";; esac`
	}
	path, said := farPath(t, map[string]string{"gmux": version("283")})
	keeper := autoKeeper("gmux", "one", 0, nil, true, false)

	// The server there started from the gmux on the PATH. A newer one is installed where the PATH does not look.
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	require.NoError(t, os.MkdirAll(bin, 0o700))
	newer := "#!/bin/sh\necho \"newer $*\" >>" + said + "\n" + version("309") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gmux"), []byte(newer), 0o700))
	calls, _ := far(t, path, said, home, keeper)
	assert.Equal(t, "newer server control", calls[len(calls)-1],
		"the newest gmux of the host speaks to its server, and brings an older server up to its release")

	// A host with one gmux runs that one, and asks it for no release.
	require.NoError(t, os.Remove(said))
	calls, _ = far(t, path, said, t.TempDir(), keeper)
	assert.Equal(t, "gmux server control", calls[len(calls)-1])
	assert.NotContains(t, calls, "gmux version")

	// A gmux with no release is still a gmux. Beside one with a release, the release is the newer.
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gmux"), []byte("#!/bin/sh\necho \"plain $*\" >>"+said+"\ncase \"$1\" in version) exit 1;; esac\n"), 0o700))
	require.NoError(t, os.Remove(said))
	calls, _ = far(t, path, said, home, keeper)
	assert.Equal(t, "gmux server control", calls[len(calls)-1])
}

// The tmux a keeper starts holds every program of this server on its host. On a host with systemd-oomd it starts in
// a scope of the user's systemd, in a group with no memory figures. This happens when the user has a scope that
// lasts.
func TestATmuxTheKeeperStartsKeepsApartFromSystemdOomd(t *testing.T) {
	keeper := autoKeeper("gmux", "one", 0, nil, true, false)
	// This systemd-run gives no scope: it runs the command where it is, which is the group of the test.
	scope := `case "$*" in *" true") exit 0;; esac; for a in "$@"; do shift; if [ "$a" = "--" ]; then break; fi; done; exec "$@"`
	host := func(oomd, lingers string) (calls []string, said string, groups string) {
		dir := t.TempDir()
		groups = filepath.Join(dir, "groups")
		path, log := farPath(t, map[string]string{
			"tmux":        `case "$*" in *new-session*) sed -n "s/^0:://p" /proc/self/cgroup >>` + groups + `;; esac` + "\n" + farTmux,
			"systemd-run": scope, "systemctl": "exit " + oomd, "loginctl": farLogin(lingers, "KillUserProcesses=no"),
		})
		mkdir, err := systemTool("mkdir")
		require.NoError(t, err)
		require.NoError(t, os.Symlink(mkdir, filepath.Join(path, "mkdir")))
		outsideBinDirs(t)
		cmd := exec.Command(filepath.Join(path, keeper[0]), keeper[1:]...)
		cmd.Env = []string{"PATH=" + path, "HOME=" + t.TempDir(), "TMUX_TMPDIR=" + t.TempDir(), "XDG_RUNTIME_DIR=" + t.TempDir(), "TMPDIR=" + t.TempDir()}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		data, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(data)), "\n"), string(out), groups
	}
	started := func(calls []string) bool {
		for _, call := range calls {
			if strings.HasPrefix(call, "tmux -L gmux-one new-session -d") {
				return true
			}
		}
		return false
	}
	scoped := func(calls []string) bool {
		for _, call := range calls {
			if strings.HasPrefix(call, "systemd-run --user --scope --quiet --collect -p Delegate=yes -- sh -c") {
				return true
			}
		}
		return false
	}

	calls, said, _ := host("3", "yes")
	assert.True(t, started(calls))
	assert.NotContains(t, strings.Join(calls, "\n"), "systemd-run", "a host with no systemd-oomd starts its tmux as it is")
	assert.NotContains(t, said, "systemd-oomd")

	calls, said, _ = host("0", "no")
	assert.True(t, started(calls), "the tmux starts all the same")
	assert.False(t, scoped(calls), "a scope of a user who does not linger ends at the last sign-out, with every program")
	assert.Contains(t, said, "systemd-oomd can end the tmux of this host", "the console of the link says what can still end it")

	calls, said, groups := host("0", "yes")
	assert.True(t, started(calls))
	require.True(t, scoped(calls), "the tmux starts in a scope of the user's systemd")
	data, _ := os.ReadFile(groups)
	group, _, _ := strings.Cut(string(data), "\n")
	if strings.HasSuffix(group, "/gmux-server") {
		// The group of the test took a group inside it, and the tmux started there.
		assert.NotContains(t, said, "systemd-oomd")
		for _, mount := range []string{"/sys/fs/cgroup", "/sys/fs/cgroup/unified"} {
			_ = os.Remove(filepath.Join(mount, group))
		}
	} else {
		// This user may make no group here, so the tmux starts where it is and the console says so.
		assert.Contains(t, said, "systemd-oomd can end the tmux of this host")
	}
}

// farLogin is a loginctl. Its user lingers or not, and its manager says the lines given.
func farLogin(lingers string, manager ...string) string {
	said := ""
	for _, line := range manager {
		said += "echo " + shQuote(line) + "; "
	}
	return `case "$*" in show-user*) echo Linger=` + lingers + `;; show-session*) ` + said + `;; esac`
}

// Some hosts end the processes of a user who signs out. A tmux started over a connection would end with it.
func TestATmuxTheKeeperStartsOutlastsASignOutThatEndsProcesses(t *testing.T) {
	keeper := autoKeeper("gmux", "one", 0, nil, true, false)
	me, err := user.Current()
	require.NoError(t, err)
	// This systemd-run gives no scope: it runs the command where it is.
	scope := `case "$*" in *" true") exit 0;; esac; for a in "$@"; do shift; if [ "$a" = "--" ]; then break; fi; done; exec "$@"`
	host := func(lingers string, manager ...string) (calls string, said string) {
		path, log := farPath(t, map[string]string{
			"tmux": farTmux, "systemd-run": scope, "systemctl": "exit 3", "loginctl": farLogin(lingers, manager...),
		})
		outsideBinDirs(t)
		cmd := exec.Command(filepath.Join(path, keeper[0]), keeper[1:]...)
		cmd.Env = []string{"PATH=" + path, "HOME=" + t.TempDir(), "TMUX_TMPDIR=" + t.TempDir(), "XDG_RUNTIME_DIR=" + t.TempDir(), "TMPDIR=" + t.TempDir()}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		data, _ := os.ReadFile(log)
		return string(data), string(out)
	}
	const scoped, started = "systemd-run --user --scope --quiet --collect -- tmux -L gmux-one new-session -d", "\ntmux -L gmux-one new-session -d"

	calls, said := host("yes", "KillOnlyUsers=", "KillExcludeUsers=root-of-another-host", "KillUserProcesses=yes")
	assert.Contains(t, calls, scoped, "the tmux starts in a scope of the user's systemd, which a sign-out leaves")
	assert.Contains(t, calls, started)
	assert.NotContains(t, said, "signs out")

	calls, said = host("no", "KillUserProcesses=yes")
	assert.NotContains(t, calls, scoped, "a scope of a user who does not linger ends at the last sign-out too")
	assert.Contains(t, calls, started, "the tmux starts all the same")
	assert.Contains(t, said, "when its user signs out", "the console of the link says what ends it")

	for name, manager := range map[string][]string{
		"a host that ends no processes at a sign-out":    {"KillUserProcesses=no"},
		"a host that says nothing":                       nil,
		"a host that leaves this user's processes":       {"KillUserProcesses=yes", "KillExcludeUsers=root " + me.Username},
		"a host that ends only another user's processes": {"KillUserProcesses=yes", "KillOnlyUsers=somebody-else"},
	} {
		calls, said = host("yes", manager...)
		assert.NotContains(t, calls, "systemd-run", "%s starts its tmux as it is", name)
		assert.Contains(t, calls, started, name)
		assert.NotContains(t, said, "signs out", name)
	}

	calls, _ = host("yes", "KillUserProcesses=yes", "KillOnlyUsers=somebody-else "+me.Username)
	assert.Contains(t, calls, scoped, "a host that ends the processes of this user among others")
}

func TestALineLeavesNoFileOnAHost(t *testing.T) {
	path, said := farPath(t, map[string]string{"tmux": farTmux})
	for name, argv := range map[string][]string{
		"keeper": autoKeeper("gmux", "one", 0, nil, true, false), "sessions": autoSessions("me"), "probe": autoProbe(), "windows": autoWindows("one"),
		"mirror": autoMirror("me", "logs"), "unanchor": autoUnanchor("one", "$1", anchorGuard("one"), "kill-session -t '$1'"),
	} {
		calls, dirs := far(t, path, said, t.TempDir(), argv)
		for _, dir := range dirs {
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Empty(t, entries, "%s: the line left a file on the host", name)
		}
		for _, call := range calls {
			assert.NotContains(t, call, "gmux server", "%s: a host with no gmux was asked for one", name)
			for _, banned := range []string{"kill-server", "kill-window", "kill-pane", "respawn", "send-keys", "rename-session", "new-session -A"} {
				assert.NotContains(t, call, banned, "%s: the line ran a command that changes what the user has", name)
			}
		}
	}
}
