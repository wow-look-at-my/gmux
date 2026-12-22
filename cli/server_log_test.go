package cli

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openLog(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() { file.Close() })
	return file
}

// The first line a server writes also cuts a log that an older gmux let grow.
func TestTheServerLogKeepsItsEndAndAKnownSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock.log")
	const old = "Source update failed\n"
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte(old), 3*logLimit/len(old)), 0o600))
	logger := log.New(newServerLog(openLog(t, path), path), "", 0)
	logger.Print("listening")

	text, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Less(t, len(text), logKeep+200)
	lines := strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
	assert.Contains(t, lines[0], "the log passed")
	assert.Equal(t, strings.TrimSpace(old), lines[1], "the first line that stays is whole")
	assert.Equal(t, "listening", lines[len(lines)-1])

	for i := range 40000 {
		logger.Printf("line %d of a server that says a lot, for as long as it runs", i)
	}
	text, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(text), logLimit)
	assert.True(t, strings.HasSuffix(string(text), "line 39999 of a server that says a lot, for as long as it runs\n"))
	assert.NotContains(t, string(text), "\x00", "a cut leaves no hole")
}

func TestAFileTheUserSentTheOutputToIsNotCut(t *testing.T) {
	dir := t.TempDir()
	mine := filepath.Join(dir, "mine.txt")
	require.NoError(t, os.WriteFile(mine, bytes.Repeat([]byte("x"), logLimit), 0o600))
	_, err := newServerLog(openLog(t, mine), filepath.Join(dir, "s.sock.log")).Write([]byte("more\n"))
	require.NoError(t, err)
	info, err := os.Stat(mine)
	require.NoError(t, err)
	assert.Equal(t, int64(logLimit+5), info.Size())
}
