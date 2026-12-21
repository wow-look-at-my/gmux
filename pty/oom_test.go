package pty

import (
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusing is a system that refuses a score below floor, and records the score that stands.
func refusing(floor int, stands *int) func(int) error {
	return func(score int) error {
		if score < floor {
			return errors.New("permission denied")
		}
		*stands = score
		return nil
	}
}

func TestTheServerTakesTheLowestScoreTheSystemAllows(t *testing.T) {
	for _, c := range []struct {
		name              string
		now, floor, wants int
	}{
		{"a privileged server is never taken", 0, -1000, -1000},
		{"a server whose user raised its score goes back to the middle", 200, 0, 0},
		{"a server at the score it started with keeps it", 200, 200, 200},
		{"a server in the middle that may not go lower stays", 0, 0, 0},
	} {
		stands := c.now
		assert.Equal(t, c.wants, lowest(c.now, refusing(c.floor, &stands)), c.name)
		assert.Equal(t, c.wants, stands, c.name)
	}
}

func TestAProgramOfAPaneStandsAboveTheServer(t *testing.T) {
	assert.Equal(t, 0, offered(-1000), "a server that is never taken offers no program: its panes are ordinary programs")
	assert.Equal(t, 300, offered(0))
	assert.Equal(t, 500, offered(200))
	assert.Equal(t, 1000, offered(900), "no score is above the highest")
}

func TestTheKillerTakesAProgramOfAPaneBeforeItsServer(t *testing.T) {
	server, ok := oomScore("self")
	if !ok {
		t.Skip("this system keeps no out-of-memory score")
	}
	// The shell has its score from its first instruction, so what it starts at once has it too.
	p, err := Start(shell("read own </proc/self/oom_score_adj; echo own=$own. score=$(cat /proc/self/oom_score_adj)."))
	require.NoError(t, err)
	defer p.Close()
	want := strconv.Itoa(offered(server))
	assert.Contains(t, drain(t, p), "own="+want+". score="+want+".")
	after, _ := oomScore("self")
	assert.Equal(t, server, after, "this process has its own score again")
	assert.Greater(t, offered(server), server)
}
