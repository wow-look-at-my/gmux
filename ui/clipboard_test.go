package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
)

func TestTheTerminalAnswersAProgramThatReadsTheClipboard(t *testing.T) {
	r := newRig(t, 70, 12)
	asked := make(chan *mux.Pane, 4)
	defer r.mux.Watch(func(e mux.Event) {
		if e.Kind == mux.ClipboardAsk {
			asked <- e.Pane
		}
	})()
	r.typeLine(`stty raw -echo; printf '\033]52;c;?\007'; cat -v`)
	var pane *mux.Pane
	select {
	case pane = <-asked:
	case <-time.After(wait):
		t.Fatal("the program never asked")
	}

	// The client asks its terminal, and the answer goes to the pane that asked.
	r.send(clipAskMsg{pane: pane})
	require.Len(t, r.client.clipAsks, 1)
	r.send(tml.ClipboardReport{Text: "held"})
	r.shows("^[]52;c;aGVsZA==^G")
	assert.Empty(t, r.client.clipAsks)

	// An answer nobody waits for reaches no program, and neither does one that comes too late.
	r.send(tml.ClipboardReport{Text: "unasked"})
	r.send(clipAskMsg{pane: pane})
	r.now = r.now.Add(clipAskLife + time.Second)
	r.send(tml.ClipboardReport{Text: "late"})
	assert.Empty(t, r.client.clipAsks)
	assert.Equal(t, 1, strings.Count(strings.Join(r.window(), ""), "^[]52;"), "one answer reached the program")
}
