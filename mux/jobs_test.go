package mux

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJobsAreWhatTheLocalPanesRunInTheirForegrounds(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	typeLine(m, s, "echo up-$((6*7))")
	shows(t, m, s, "up-42")
	assert.Empty(t, m.Jobs(), "a shell at its prompt runs no job")

	typeLine(m, s, "sleep 600")
	require.Eventually(t, func() bool {
		jobs := m.Jobs()
		return len(jobs) == 1 && len(jobs[0]) == 2 && jobs[0][0] == "sleep" && jobs[0][1] == "600"
	}, wait, 5*time.Millisecond, "the job of the pane never showed: %v", m.Jobs())

	m.ActivePane(s).Type([]byte{3})
	require.Eventually(t, func() bool { return len(m.Jobs()) == 0 }, wait, 5*time.Millisecond, "the job ended, and the pane has none")
}
