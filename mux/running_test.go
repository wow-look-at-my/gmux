package mux

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

func TestAProcessIsBusyUnlessItIsAShellAtItsPrompt(t *testing.T) {
	for process, busy := range map[Process]bool{
		{}:                           false,
		{Name: "zsh"}:                false,
		{Name: "-bash"}:              false,
		{Name: "vim"}:                true,
		{Name: "bash", Job: true}:    true,
		{Name: "sleep", Job: true}:   true,
		{Name: "tmux: server"}:       true,
		{Name: "sh", Dir: "/tmp"}:    false,
		{Name: "htop", Dir: "/root"}: true,
	} {
		assert.Equal(t, busy, process.Busy(), "%+v", process)
	}
}

func TestRunningNamesWhatACloseWouldEnd(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	typeLine(m, s, "echo at-the-$((1+1))")
	shows(t, m, s, "at-the-2")
	require.Eventually(t, func() bool { return len(m.Running(s, -1)) == 0 }, wait, 10*time.Millisecond,
		"a shell at its prompt loses nothing")
	assert.Empty(t, m.Running(s, 0))
	assert.Empty(t, m.Running(s, 7), "a window that is not there runs nothing")

	typeLine(m, s, "sleep 600")
	// The shell forks before it runs sleep, so for a moment the job is a copy of sh.
	require.Eventually(t, func() bool { return slices.Equal(m.Running(s, 0), []string{"sleep"}) }, wait,
		10*time.Millisecond, "the job is named, not the shell")
	assert.Equal(t, []string{"sleep"}, m.Running(s, -1))

	// A shell nobody typed into runs only its own start, which a close loses nothing of.
	untouched := newSession(t, m, SessionOptions{Name: "untouched"})
	pane := m.ActivePane(untouched)
	pane.mu.Lock()
	pane.process = Process{Name: "id", Job: true}
	pane.mu.Unlock()
	assert.False(t, pane.typed.Load())
	process, shell := pane.process, shells.Contains(pane.command)
	assert.True(t, process.Busy() && shell, "the job would count in a pane somebody typed into")

	// Each program is named one time, whatever number of panes run it.
	require.NoError(t, m.Split(s, layout.Columns, Spawn{Command: []string{"sleep", "600"}}))
	require.NoError(t, m.Split(s, layout.Columns, Spawn{Command: []string{"cat"}}))
	require.Eventually(t, func() bool { return len(m.Running(s, 0)) == 2 }, wait, 10*time.Millisecond)
	assert.Equal(t, []string{"sleep", "cat"}, m.Running(s, 0))
	assert.Equal(t, []string{"cat"}, m.Running(s, -1), "the pane in focus alone")
}
