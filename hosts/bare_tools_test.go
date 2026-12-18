package hosts

import _ "embed"

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheHolderOfAKeptProgramLeadsAGroupOfItsOwnOnAHostWithNoSetsid(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	_, err := systemTool("perl")
	require.NoError(t, err, "the test needs perl on this machine")
	manager := bareManager(t, barePath(t, nil, "setsid"))
	rec := &recorder{}
	b, err := manager.Spawn("far", spawnOn(`echo up; exec sleep 1000`), rec)
	require.NoError(t, err)
	says(t, rec, "up")
	dirs := keptPrograms(t)
	require.Len(t, dirs, 1)
	holder, err := os.ReadFile(filepath.Join(dirs[0], "holder"))
	require.NoError(t, err)
	pid := strings.TrimSpace(string(holder))
	ps, err := systemTool("ps")
	require.NoError(t, err)
	group, err := exec.Command(ps, "-o", "pgid=", "-p", pid).Output()
	require.NoError(t, err)
	assert.Equal(t, pid, strings.TrimSpace(string(group)), "the end of the connection's session does not reach the holder")
	b.Close()
	ended(t, b)
	keepsNothing(t)
}

func TestAHostKeepsAProgramWithAScriptThatTakesItsCommandAfterTheFile(t *testing.T) {
	t.Serial("the test sets the PATH of the process, which is the PATH of the host")
	if _, err := os.Stat("/proc/self/fd/0"); err != nil {
		t.Skip("the stand-in for a script of BSD reads /proc, and a machine with no /proc has that script itself")
	}
	path := barePath(t, map[string]string{"script": bsdScript}, "script")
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

// bsdScript is a script that takes its command after the file. It does not start on a named pipe, as the script of
// a Mac does not. It runs the command with the script of this machine.
//
//go:embed testdata/bsd-script.sh
var bsdScript string
