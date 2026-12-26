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

// A program that takes the place of another in the same process is the job from then on. Each program a shell starts is
// one: for a moment its process is a copy of the shell.
func TestAJobIsTheProgramThatTookThePlaceOfAnother(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	typeLine(m, s, `sh -c "read line; exec sleep 600"`)
	is := func(name string) func() bool {
		return func() bool {
			jobs := m.Jobs()
			return len(jobs) == 1 && jobs[0][0] == name
		}
	}
	require.Eventually(t, is("sh"), wait, 5*time.Millisecond)
	typeLine(m, s, "go on")
	require.Eventually(t, is("sleep"), wait, 5*time.Millisecond)
}
