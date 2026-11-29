package mux

import (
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
	require.Eventually(t, func() bool { return len(m.Running(s, -1)) == 1 }, wait, 10*time.Millisecond)
	assert.Equal(t, []string{"sleep"}, m.Running(s, 0))

	// Each program is named one time, whatever number of panes run it.
	require.NoError(t, m.Split(s, layout.Columns, Spawn{Command: []string{"sleep", "600"}}))
	require.NoError(t, m.Split(s, layout.Columns, Spawn{Command: []string{"cat"}}))
	require.Eventually(t, func() bool { return len(m.Running(s, 0)) == 2 }, wait, 10*time.Millisecond)
	assert.Equal(t, []string{"sleep", "cat"}, m.Running(s, 0))
	assert.Equal(t, []string{"cat"}, m.Running(s, -1), "the pane in focus alone")
}
