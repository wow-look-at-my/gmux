//go:build linux

package hosts

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bsdScript is a script that takes its command after the file. It does not start on a named pipe, as the script of
// a Mac does not. It runs the command with the script of this machine.
func bsdScript(t *testing.T) string {
	t.Helper()
	script, err := systemTool("script")
	require.NoError(t, err)
	return `[ "$1" = -q ] && [ "$2" = /dev/null ] && [ "$3" = sh ] && [ "$4" = -c ] || { echo "script: illegal option"; exit 1; }
case $(readlink /proc/$$/fd/0) in pipe:*) ;; *) echo "script: tcgetattr/ioctl: Operation not supported on socket"; exit 1 ;; esac
SHELL=/bin/sh exec ` + script + ` -qfec "$5" /dev/null`
}

func TestAHostKeepsAProgramWithAScriptThatTakesItsCommandAfterTheFile(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	path := barePath(t, map[string]string{"script": bsdScript(t)}, "script")
	manager := bareManager(t, path)
	m := newMux(t, manager)
	_, p := bareSession(t, m, `stty -echo; echo up; read l; echo "got-$l"; exit 7`)
	shows(t, p, "up")
	said, err := os.ReadFile(filepath.Join(path, "said"))
	require.NoError(t, err)
	assert.Contains(t, string(said), "script -q /dev/null sh -c ", "the holder gives the command after the file")
	assert.Contains(t, manager.Describe("far"), "script keeps the programs")

	p.Input([]byte("typed\r"))
	shows(t, p, "got-typed")
	keepsNothing(t)

	rec := &recorder{}
	b, err := manager.Spawn("far", spawnOn(`echo done; exit 7`), rec)
	require.NoError(t, err)
	status, why := ended(t, b)
	assert.Equal(t, 7, status, "the holder ends when the program does, and keeps its status")
	assert.Empty(t, why)
	keepsNothing(t)
}
