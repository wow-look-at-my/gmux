package mux

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAProgramReadsTheClipboard(t *testing.T) {
	m := newMux(t)
	asked := make(chan *Pane, 4)
	defer m.Watch(func(e Event) {
		if e.Kind != ClipboardAsk {
			return
		}
		// A watcher never blocks, and the test below asks more often than it listens.
		select {
		case asked <- e.Pane:
		default:
		}
	})()
	s := newSession(t, m, SessionOptions{})
	pane := m.ActivePane(s)
	assert.False(t, pane.AnswerClipboard("nobody asked"), "an answer to no question goes nowhere")

	// The answer ends with no line end, so the program reads its terminal byte by byte.
	typeLine(m, s, `stty raw -echo; printf '\033]52;c;?\007\033]52;p;?\033\\'; cat -v`)
	for range 2 {
		select {
		case from := <-asked:
			assert.Same(t, pane, from, "the clients hear which pane asks")
		case <-time.After(wait):
			t.Fatal("the program's question never reached a client")
		}
	}

	// Each question gets one answer, in the form it was asked in. The first terminal to answer is the heard.
	require.True(t, pane.AnswerClipboard("held"))
	require.True(t, pane.AnswerClipboard("né"))
	assert.False(t, pane.AnswerClipboard("a second terminal"))
	shows(t, m, s, `^[]52;c;aGVsZA==^G^[]52;p;bsOp^[\`)
	assert.NotContains(t, screenText(m, s), "nobody")

	// A question no terminal answered in its time is gone.
	pane.mu.Lock()
	pane.askClipboard("c", "\x07")
	pane.clipAsks[0].at = time.Now().Add(-2 * clipAskLife)
	pane.mu.Unlock()
	assert.False(t, pane.AnswerClipboard("late"))

	// A pane keeps a bounded count of questions.
	pane.mu.Lock()
	for range maxClipAsks + 3 {
		pane.askClipboard("c", "\x07")
	}
	waiting := len(pane.clipAsks)
	pane.mu.Unlock()
	assert.Equal(t, maxClipAsks, waiting)
}
