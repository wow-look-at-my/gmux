package terminfo

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTic puts a tic on the path that runs a script, and nothing else.
func fakeTic(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tic"), []byte("#!/bin/sh\n"+script+"\n"), 0o700))
	t.Setenv("PATH", dir)
	return dir
}

func TestInstallHandsTheEntryToTic(t *testing.T) {
	t.Serial("the test replaces the search path of the process")
	dir := fakeTic(t, `echo "$1" > "$(dirname "$0")/flag"; /bin/cp "$2" "$(dirname "$0")/source"`)
	name, err := Install()
	require.NoError(t, err)
	assert.Equal(t, "gmux-256color", name)
	flag, err := os.ReadFile(filepath.Join(dir, "flag"))
	require.NoError(t, err)
	assert.Equal(t, "-x\n", string(flag), "the capabilities past the standard are kept")
	got, err := os.ReadFile(filepath.Join(dir, "source"))
	require.NoError(t, err)
	assert.Equal(t, source, string(got))
	assert.Contains(t, source, Name+"|")
	assert.Contains(t, source, "use=xterm-256color")
}

func TestInstallSaysWhyItCouldNot(t *testing.T) {
	t.Serial("the test replaces the search path of the process")
	fakeTic(t, `echo "no such entry" >&2; exit 1`)
	_, err := Install()
	require.ErrorContains(t, err, "no such entry")

	t.Setenv("PATH", t.TempDir())
	_, err = Install()
	require.ErrorContains(t, err, "tic is not installed")
}

// The real compiler is the only check that the entry is one. A host without it runs the tests above and no more.
func TestTheEntryCompiles(t *testing.T) {
	t.Serial("the test sets where the process keeps its terminfo entries")
	if _, err := exec.LookPath("tic"); err != nil {
		t.Skip("this host has no tic to compile the entry with")
	}
	dir := t.TempDir()
	t.Setenv("TERMINFO", dir)
	name, err := Install()
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, name[:1], name))
	if err != nil {
		// Some hosts name the directory by the letter's code.
		_, err = os.Stat(filepath.Join(dir, "67", name))
	}
	assert.NoError(t, err, "tic wrote the compiled entry")
}
