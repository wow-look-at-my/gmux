package mux

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/vt"
)

func TestATapFromTheStartMissesNoOutput(t *testing.T) {
	m := newPlainMux(t)
	s := newSession(t, m, SessionOptions{
		Cols: 60, Rows: 10, Spawn: Spawn{Command: []string{"sh", "-c", "stty -echo; echo early; exec cat"}},
	})
	// The program wrote before any reader asked for its output.
	shows(t, m, s, "early")
	pane := m.ActivePane(s)

	var (
		mu     sync.Mutex
		reader *vt.Screen
	)
	pane.Snapshot(func(screen *vt.Screen) {
		cols, rows := screen.Size()
		reader = vt.New(cols, rows, vt.Options{})
	})
	text := func() string {
		mu.Lock()
		defer mu.Unlock()
		return reader.String()
	}
	stop := pane.TapFromStart(func(b []byte) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = reader.Write(b)
	})
	defer stop()
	assert.Contains(t, text(), "early", "the replay comes before the call returns")

	typeLine(m, s, "later")
	require.Eventually(t, func() bool { return strings.Contains(text(), "later") }, wait, 5*time.Millisecond)

	// A plain tap starts with nothing.
	got := 0
	stopPlain := pane.Tap(func(b []byte) { got += len(b) })
	stopPlain()
	assert.Zero(t, got)
}
