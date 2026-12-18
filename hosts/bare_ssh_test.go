package hosts

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// bareSSH starts an sshd whose sessions have the PATH given and directories of the test's own, as a machine. This is
// with neither a gmux nor a tmux has. It returns a maker of managers that reach it as host t, and its temporary
// directory.
func bareSSH(t *testing.T, path string) (manager func() *Manager, tmp string) {
	t.Helper()
	outsideBinDirs(t)
	tmp = t.TempDir()
	sshd := sshtest.Start(t, strings.Join([]string{
		"SetEnv PATH=" + path, "TMPDIR=" + tmp, "HOME=" + t.TempDir(), "TMUX_TMPDIR=" + tmp, "XDG_RUNTIME_DIR=" + tmp,
	}, " "))
	config := sshd.Config()
	return func() *Manager {
		m := New(Options{
			Registry: func() (Registry, error) {
				return Registry{Hosts: []Host{{Name: "t", SSH: []string{"ssh", "-F", config}}}}, nil
			},
			Owner: "one", Retry: 100 * time.Millisecond, Logf: t.Logf, ControlDir: filepath.Join(sshd.Dir, "gm"),
		})
		t.Cleanup(func() { m.Shutdown(time.Second) })
		return m
	}, tmp
}

// keptIn are the directories of the programs a host keeps for the server one under its temporary directory.
func keptIn(t *testing.T, tmp string) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(tmp, "gmux-"+strconv.Itoa(os.Getuid()), "kept", "one", "*"))
	require.NoError(t, err)
	return dirs
}

// under lists the files under a directory, for the message of a test that fails. A small file is with its text.
func under(dir string) []string {
	var files []string
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		line := strings.TrimPrefix(path, dir)
		if info.Mode().IsRegular() && info.Size() < 200 {
			text, _ := os.ReadFile(path)
			line += "=" + strconv.Quote(string(text))
		}
		files = append(files, line)
		return nil
	})
	return files
}

func TestScriptKeepsAProgramOverSSHWhileNoConnectionIsThere(t *testing.T) {
	manager, _ := bareSSH(t, barePath(t, nil))
	first := manager()
	rec := &recorder{}
	// An sshd of a Mac gives its sessions a temporary directory of its own, so the program says which it has.
	b, err := first.Spawn("t", spawnOn(`stty -echo; echo "tmp=${TMPDIR:-/tmp}="; echo before $TERM $(stty size); while read l; do echo "got-$l"; done`), rec)
	require.NoError(t, err)
	says(t, rec, "before xterm-256color 20 60")
	said := regexp.MustCompile(`tmp=(.*?)=`).FindStringSubmatch(rec.text())
	require.NotNil(t, said, "the program never said its temporary directory: %q", rec.text())
	tmp := said[1]
	assert.Contains(t, first.Describe("t"), "t · ssh t · no gmux and no tmux: script keeps the programs")
	b.Release()
	first.Shutdown(time.Second)

	dirs := keptIn(t, tmp)
	require.Len(t, dirs, 1, "a released program stays on its host: it wrote %q, and the host has %v", rec.text(), under(tmp))
	holder, err := os.ReadFile(filepath.Join(dirs[0], "holder"))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(holder)))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)
	require.NoError(t, syscall.Kill(pid, 0), "what keeps the program outlives every connection of the server")

	second := manager()
	again := &recorder{}
	back, err := second.Adopt("t", b.Key(), mux.RemoteSpawn{Cols: 60, Rows: 20}, again)
	require.NoError(t, err)
	says(t, again, "before xterm-256color 20 60")
	require.NoError(t, back.Write([]byte("after\n")))
	says(t, again, "got-after")
	back.Close()
	ended(t, back)
	require.Eventually(t, func() bool { return len(keptIn(t, tmp)) == 0 }, wait, tick, "the host still keeps the program")
}

func TestAKeptProgramOverSSHWritesMoreThanOneFileHolds(t *testing.T) {
	manager, _ := bareSSH(t, barePath(t, nil))
	m := manager()
	rec := &recorder{}
	const size = 20 << 20
	b, err := m.Spawn("t", spawnOn(`stty -echo -onlcr; head -c `+strconv.Itoa(size)+` /dev/zero | tr '\0' x; echo the-end; exec cat`), rec)
	require.NoError(t, err)
	t.Cleanup(b.Close)
	// sshd holds the connection that started the program open while the holder runs. The reader has to end it.
	require.Eventually(t, func() bool { return strings.HasSuffix(strings.TrimSpace(rec.text()), "the-end") }, 6*wait, tick,
		"the program never wrote all of its output")
	assert.Equal(t, size, strings.Count(rec.text(), "x"), "every byte came one time")
	require.Eventually(t, func() bool {
		_ = b.Write([]byte("more\n"))
		return strings.Contains(rec.text(), "more")
	}, wait, 20*tick, "the program takes no input after its output went on to a next file")
}

func TestAPlainShellOverSSHRunsOnATerminalOfTheHost(t *testing.T) {
	manager, tmp := bareSSH(t, barePath(t, nil, "script"))
	m := manager()
	rec := &recorder{}
	b, err := m.Spawn("t", spawnOn(`stty -echo; echo up $TERM $(stty size); while read l; do echo "got-$l $(stty size)"; done`), rec)
	require.NoError(t, err)
	says(t, rec, "up xterm-256color 20 60")
	assert.Contains(t, m.Describe("t"), "a program ends with its connection")
	assert.Empty(t, keptIn(t, tmp), "the host keeps nothing")
	b.Resize(90, 30)
	require.Eventually(t, func() bool {
		_ = b.Write([]byte("sized\r"))
		return strings.Contains(rec.text(), "got-sized 30 90")
	}, wait, 20*tick, "the terminal on the host never took the size of the pane: %q", rec.text())
	b.Close()
	ended(t, b)
}
