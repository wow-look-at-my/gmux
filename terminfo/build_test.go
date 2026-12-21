package terminfo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTools puts scripts on the search path, and nothing else. Each runs with the directory in $bin.
func fakeTools(t *testing.T, scripts map[string]string) string {
	t.Helper()
	t.Serial("the test replaces the search path of the process")
	dir := t.TempDir()
	for name, script := range scripts {
		body := "#!/bin/sh\nbin=\"${0%/*}\"\n" + script + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o700))
	}
	t.Setenv("PATH", dir)
	return dir
}

const hostEntry = `#	Reconstructed via infocmp from file: /usr/share/terminfo/x/xterm-256color
xterm-256color|xterm with 256 colors,
	am, XT,
	colors#0x100,
	Ms=\E]52;host\007, smxx=\E[9m,
`

func TestSourceAddsWhatTheHostsEntryLacks(t *testing.T) {
	source := Source(hostEntry)
	assert.True(t, strings.HasPrefix(source, Name+"|"), "the entry keeps the name every host knows: %q", source)
	assert.NotContains(t, source, "Reconstructed", "a comment of infocmp is no part of the entry")
	assert.Contains(t, source, "\tSmulx=\\E[4:%p1%dm,\n")
	assert.Contains(t, source, "\tTc,\n")
	assert.Contains(t, source, "\tSync=")
	assert.Equal(t, 1, strings.Count(source, "Ms="), "a capability the host has stays as the host wrote it")
	assert.Contains(t, source, `Ms=\E]52;host\007`)
	assert.Equal(t, 1, strings.Count(source, "XT,"))
	// Each added line is one whole capability.
	for _, line := range strings.Split(strings.TrimSpace(source), "\n")[1:] {
		assert.True(t, strings.HasPrefix(line, "\t") && strings.HasSuffix(line, ","), "line %q", line)
	}
}

func TestBuildReadsTheHostsEntryAndHandsTheRicherOneToTic(t *testing.T) {
	bin := fakeTools(t, map[string]string{
		"infocmp": `echo "$*" > "$bin/infocmp-args"; echo "${TERMINFO-unset}" > "$bin/infocmp-env"
printf 'xterm-256color|fake,\n\tam,\n'`,
		"tic": `echo "$1 $2" > "$bin/tic-args"; /bin/cp "$4" "$bin/source"
/bin/mkdir "$3/x" && echo compiled > "$3/x/xterm-256color"`,
	})
	t.Setenv("TERMINFO", "/an/earlier/build")
	parent := filepath.Join(t.TempDir(), "made")
	out := filepath.Join(parent, "here")
	// An entry an earlier server built is there already.
	require.NoError(t, os.MkdirAll(filepath.Join(out, "x"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(out, "x", "xterm-256color"), []byte("old"), 0o600))
	require.NoError(t, Build(out))

	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(bin, name))
		require.NoError(t, err)
		return strings.TrimSpace(string(b))
	}
	assert.Equal(t, "-x "+Name, read("infocmp-args"))
	assert.Equal(t, "unset", read("infocmp-env"), "the entry read is the host's own, not one an earlier server built")
	assert.Equal(t, "-x -o", read("tic-args"), "the capabilities past the standard are kept")
	assert.Equal(t, strings.TrimSpace(Source("xterm-256color|fake,\n\tam,\n")), read("source"))
	compiled, err := os.ReadFile(filepath.Join(out, "x", "xterm-256color"))
	require.NoError(t, err)
	assert.Equal(t, "compiled\n", string(compiled), "the new entry took the place of the old one")
	left, err := os.ReadDir(parent)
	require.NoError(t, err)
	assert.Len(t, left, 1, "nothing of the build stays beside the directory")
}

func TestBuildSaysWhyItCouldNot(t *testing.T) {
	fakeTools(t, nil)
	require.ErrorContains(t, Build(t.TempDir()), "infocmp is not installed")

	fakeTools(t, map[string]string{"infocmp": "exit 0"})
	require.ErrorContains(t, Build(t.TempDir()), "tic is not installed")

	fakeTools(t, map[string]string{"infocmp": `echo "no such entry" >&2; exit 1`, "tic": "exit 0"})
	require.ErrorContains(t, Build(t.TempDir()), "infocmp "+Name+": exit status 1: no such entry")

	fakeTools(t, map[string]string{"infocmp": `echo 'x|y,'`, "tic": `echo refused >&2; exit 1`})
	require.ErrorContains(t, Build(t.TempDir()), "tic: exit status 1: refused")

	fakeTools(t, map[string]string{"infocmp": `echo 'x|y,'`, "tic": `exit 0`})
	require.ErrorContains(t, Build(t.TempDir()), "tic compiled no entry")
}

// The real tools are the only check that the richer entry is one, and that a program reads it under the name
// every host knows.
func TestTheRicherEntryCompilesAndReadsBack(t *testing.T) {
	t.Serial("the test sets where the process keeps its terminfo entries")
	dir := t.TempDir()
	require.NoError(t, Build(dir))

	read := exec.Command("infocmp", "-x", Name)
	read.Env = append(without(os.Environ(), "TERMINFO"), "TERMINFO="+dir)
	out, err := read.Output()
	require.NoError(t, err)
	entry := string(out)
	assert.Contains(t, entry, dir, "the entry read is the one this test built")
	for _, capability := range []string{"Smulx=", "Setulc=", "Sync=", "setrgbf=", "Ss=", "Ms=", "Tc", "Su"} {
		assert.True(t, has(entry, strings.TrimSuffix(capability, "=")), "the entry has %s", capability)
	}
	assert.True(t, has(entry, "smcup"), "what the host's entry says is all still there")
}

func TestInstallBuildsInTheUsersCache(t *testing.T) {
	t.Serial("the test sets XDG_CACHE_HOME, which every test of this process reads")
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)
	dir, err := Install()
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(dir, cache), "%s is under %s", dir, cache)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.NotEmpty(t, entries, "tic wrote the compiled entry")
}
