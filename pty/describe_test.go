package pty

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDescribeStartsNoProgram(t *testing.T) {
	// The server asks for each pane every second.
	const asks = 500
	began := time.Now()
	for range asks {
		_, err := Describe(os.Getpid())
		require.NoError(t, err)
		_, err = Args(os.Getpid())
		require.NoError(t, err)
	}
	assert.Less(t, time.Since(began)/asks, time.Millisecond, "a question about a process costs as much as a program")
}

func TestNoPackageRunsAProgramThatDescribesProcesses(t *testing.T) {
	files, err := filepath.Glob("../*/*.go")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		text, err := os.ReadFile(file)
		require.NoError(t, err)
		for _, program := range []string{`"ps"`, `/ps"`, `lsof"`, `sysctl"`, `pgrep"`} {
			assert.NotContains(t, string(text), program, "%s names a program for what the kernel answers in this process", file)
		}
	}
}

func TestProcArgsReadsTheArgumentsAndNotTheEnvironment(t *testing.T) {
	raw := func(count uint32, text string) []byte {
		return append(binary.LittleEndian.AppendUint32(nil, count), text...)
	}
	assert.Equal(t, []string{"-zsh"}, procArgs(raw(1, "/bin/zsh\x00\x00\x00\x00-zsh\x00HOME=/Users/me\x00")))
	assert.Equal(t, []string{"ssh", "", "my box"}, procArgs(raw(3, "/usr/bin/ssh\x00\x00ssh\x00\x00my box\x00TERM=x\x00")),
		"an empty argument and one with a blank stay as they are")
	assert.Empty(t, procArgs(nil))
	assert.Empty(t, procArgs(raw(2, "")))
}

func TestKinfoNameIsTheNameOfThatProcess(t *testing.T) {
	raw := make([]byte, kinfoSize)
	binary.LittleEndian.PutUint32(raw[kinfoPid:], 42)
	copy(raw[kinfoComm:], "sudo\x00junk")
	assert.Equal(t, "sudo", kinfoName(raw, 42))
	assert.Empty(t, kinfoName(raw, 43))
	assert.Empty(t, kinfoName(nil, 42), "the kernel gives no bytes for a process that is gone")
}
