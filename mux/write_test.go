package mux

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What carries joined inputs to a program cuts them again, at any byte. A report cut in reads as the escape key.
func TestEachInputIsAWriteOfItsOwn(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{})
	b := newFake(false)
	p := fakePane(m, s, b)

	// The writer waits for the lock of the backend, so the inputs queue up behind one write.
	b.mu.Lock()
	sent := [][]byte{[]byte("\x1b[<35;10;5M"), []byte("\x1b[<35;11;5M"), []byte("a"), []byte("\x1b[<35;12;6M")}
	for _, one := range sent {
		p.Input(one)
	}
	b.mu.Unlock()

	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.writes) == len(sent)
	}, wait, 10*time.Millisecond, "the backend got the input in other pieces")
	b.mu.Lock()
	defer b.mu.Unlock()
	assert.Equal(t, sent, b.writes)
}
