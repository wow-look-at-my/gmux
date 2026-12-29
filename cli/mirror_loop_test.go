package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/server"
)

// loopRounds is how many times each server looks at its host. A loop grows in each.
const loopRounds = 3

// looped is a server with one session of its own, named after it.
type looped struct {
	name string
	dir  string
	srv  *server.Server
}

func (l *looped) socket() string { return filepath.Join(l.dir, "s.sock") }

// host describes this server as a host. An auto host picks the gmux of its PATH, as a host nobody described does.
func (l *looped) host(t *testing.T, auto bool) hosts.Host {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	asGmux := gmuxEnv + "=1"
	if !auto {
		return hosts.Host{Name: l.name, Kind: "local", Gmux: true, Tmux: []string{"env", asGmux, exe, "-S", l.socket()}}
	}
	bin := filepath.Join(l.dir, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gmux"), []byte("#!/bin/sh\nexec '"+exe+"' \"$@\"\n"), 0o700))
	return hosts.Host{Name: l.name, Kind: "command", Via: []string{
		"env", asGmux, "GMUX_SOCKET=" + l.socket(), "PATH=" + bin + ":" + os.Getenv("PATH"),
		"HOME=" + l.dir, "TMUX_TMPDIR=" + l.dir, "TMPDIR=" + l.dir,
	}}
}

// loop starts a server for each name. Each knows the next as its only host,
// and the last knows the first.
func loop(t *testing.T, auto bool, names ...string) []*looped {
	t.Helper()
	servers := make([]*looped, len(names))
	for i, name := range names {
		// A socket path has a limit, so the directory is short.
		dir, err := os.MkdirTemp("", "gl")
		require.NoError(t, err)
		t.Cleanup(func() { os.RemoveAll(dir) })
		servers[i] = &looped{name: name, dir: dir}
	}
	for i, l := range servers {
		file := filepath.Join(l.dir, "hosts.json")
		next := servers[(i+1)%len(servers)]
		require.NoError(t, hosts.Registry{Hosts: []hosts.Host{next.host(t, auto)}}.Save(file))
		l.srv = server.New(server.Options{
			Socket: l.socket(), NoStats: true, NoPRs: true, HostsFile: file, Mux: mux.Config{Shell: "/bin/sh"},
			// The test makes each look itself.
			FollowEvery: time.Hour, Logf: t.Logf,
		})
		require.NoError(t, l.srv.Listen())
		go l.srv.Serve()
		t.Cleanup(l.srv.Close)
		_, err := server.Ask(l.socket(), server.Request{
			Op: server.OpNew, Name: "of-" + l.name, Env: os.Environ(),
			Command: []string{"sh", "-c", "echo runs-on-" + l.name + "; exec cat"},
		})
		require.NoError(t, err)
	}
	return servers
}

// shown is each session the server shows of another host, as TARGET@HOST.
func (l *looped) shown() []string {
	var out []string
	for _, info := range l.srv.Mux().List() {
		if info.Host != "" {
			out = append(out, info.Target+"@"+info.Host)
		}
	}
	sort.Strings(out)
	return out
}

// lookAround has every server look at its host, round after round.
func lookAround(t *testing.T, servers []*looped) {
	t.Helper()
	for range loopRounds {
		for i, l := range servers {
			_, err := l.srv.Hosts().Follow(l.srv.Mux(), servers[(i+1)%len(servers)].name)
			require.NoError(t, err)
		}
	}
}

// eachKind runs a test for a host whose user named its gmux, and for one that picks for itself.
func eachKind(t *testing.T, run func(t *testing.T, auto bool)) {
	_, err := exec.LookPath("tmux")
	require.NoError(t, err)
	t.Run("named", func(t *testing.T) { run(t, false) })
	t.Run("auto", func(t *testing.T) { run(t, true) })
}

// showsOnlyTheNext checks that each server shows the session its host has of
// its own, with its program in it.
func showsOnlyTheNext(t *testing.T, servers []*looped) {
	t.Helper()
	lookAround(t, servers)
	for i, l := range servers {
		next := servers[(i+1)%len(servers)]
		want := []string{"of-" + next.name + "@" + next.name}
		assert.Equal(t, want, l.shown(), "%s shows what its host has of its own", l.name)
		require.Eventually(t, func() bool {
			s, err := l.srv.Mux().Find("of-" + next.name)
			if err != nil {
				return false
			}
			p := l.srv.Mux().ActivePane(s)
			return p != nil && strings.Contains(p.Capture(), "runs-on-"+next.name)
		}, ttytest.Wait, 20*time.Millisecond, "%s never showed the program on %s", l.name, next.name)
	}
	// The views are up now, and a look at a server with views in it still finds nothing new.
	lookAround(t, servers)
	for i, l := range servers {
		next := servers[(i+1)%len(servers)]
		assert.Equal(t, []string{"of-" + next.name + "@" + next.name}, l.shown())
		assert.Len(t, l.srv.Mux().List(), 2, "%s has its own session and the view of one", l.name)
	}
}

func TestTwoServersThatFollowEachOtherShowEachSessionOneTime(t *testing.T) {
	eachKind(t, func(t *testing.T, auto bool) { showsOnlyTheNext(t, loop(t, auto, "a", "b")) })
}

func TestServersThatFollowInARingShowEachSessionOneTime(t *testing.T) {
	eachKind(t, func(t *testing.T, auto bool) { showsOnlyTheNext(t, loop(t, auto, "a", "b", "c")) })
}

func TestAServerThatFollowsItselfShowsNothingOfItself(t *testing.T) {
	eachKind(t, func(t *testing.T, auto bool) {
		servers := loop(t, auto, "a")
		a := servers[0]
		lookAround(t, servers)
		assert.Empty(t, a.shown())

		// A view the user asks for by name closes once the host says which server it is.
		_, err := a.srv.Hosts().Mirror(a.srv.Mux(), "a", "of-a")
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(a.shown()) == 0 }, ttytest.Wait, 20*time.Millisecond,
			"the server went on to show a session of its own as a view")
		assert.Len(t, a.srv.Mux().List(), 1, "the session itself stays")
	})
}

// A state file from before servers left mirrors out of their listing can name a view of a view.
func TestAViewOfAViewCloses(t *testing.T) {
	eachKind(t, func(t *testing.T, auto bool) {
		servers := loop(t, auto, "a", "b")
		showsOnlyTheNext(t, servers)
		a := servers[0]
		_, err := a.srv.Hosts().Mirror(a.srv.Mux(), "b", "of-a")
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(a.shown()) == 1 }, ttytest.Wait, 20*time.Millisecond,
			"the server went on to show its own session through the other")
		assert.Equal(t, []string{"of-b@b"}, a.shown())
	})
}

func TestTheListingsForAnotherHostLeaveMirrorsOut(t *testing.T) {
	servers := loop(t, false, "a", "b")
	lookAround(t, servers)
	a := servers[0]
	exe, err := os.Executable()
	require.NoError(t, err)
	names := func(more ...string) string {
		cmd := exec.Command(exe, append([]string{"-S", a.socket(), "session", "list"}, more...)...)
		cmd.Env = append(os.Environ(), gmuxEnv+"=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}
	assert.Equal(t, "of-a\n", names("--names"))
	assert.Contains(t, names(), "@b", "the listing for a user has the view")

	resp, err := server.Ask(a.socket(), server.Request{Op: server.OpList})
	require.NoError(t, err)
	require.NotEmpty(t, resp.Server)
	assert.Empty(t, names("--names", "--"+hosts.UnlessFlag, resp.Server), "the server that asks is the one that answers")
	assert.Equal(t, "of-a\n", names("--names", "--"+hosts.UnlessFlag, "another"))
}
