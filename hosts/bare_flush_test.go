package hosts

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// flushConn is a keeper connection with no keeper: the test takes the commands and gives the answers.
func flushConn() *bareConn {
	h := &host{m: &Manager{o: Options{Logf: func(string, ...any) {}}}}
	return &bareConn{h: h, cmds: make(chan string, bareQueue), heard: make(chan struct{})}
}

// The keeper answers a list that came before a kill while the kill still waits its turn. A flush that took that
// answer for its own let the link go before the keeper ended the program.
func TestAFlushWaitsForTheAnswerToItsOwnList(t *testing.T) {
	b := flushConn()
	_, sent := b.list()
	require.True(t, sent)
	b.send("kill one")

	done := make(chan bool, 1)
	go func() { done <- b.flush(wait) }()
	require.Eventually(t, func() bool { return len(b.cmds) == 3 }, wait, tick, "the flush never sent its list")

	b.listAnswered()
	select {
	case <-done:
		require.FailNow(t, "the flush took the answer to the list before the kill for its own")
	case <-time.After(20 * tick):
	}

	b.listAnswered()
	select {
	case took := <-done:
		assert.True(t, took, "the keeper took every command")
	case <-time.After(wait):
		require.FailNow(t, "the flush never heard the answer to its own list")
	}
}

func TestAFlushThatHearsNoAnswerSaysSo(t *testing.T) {
	b := flushConn()
	assert.False(t, b.flush(20*tick), "no keeper answered")
}

func TestAFlushToAKeeperThatTakesNoCommandSaysSo(t *testing.T) {
	b := flushConn()
	for range bareQueue {
		b.send("size one 80 24")
	}
	assert.False(t, b.flush(wait), "the list was never sent")
}
