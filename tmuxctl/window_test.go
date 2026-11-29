package tmuxctl

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

func TestLayoutsOfARealWindow(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		window, first := l.window("exec sleep 600")
		second := l.one(Cmd{"split-window", "-d", "-h", "-t", first, "-P", "-F", "#{pane_id}", "--", "sleep", "600"})
		l.one(Cmd{"split-window", "-d", "-v", "-t", second, "--", "sleep", "600"})

		text := l.one(Cmd{"display-message", "-p", "-t", window, "#{window_layout}"})
		c, err := ParseLayout(text)
		require.NoError(t, err)
		assert.Equal(t, text, FormatLayout(c))
		tr, err := layout.Build(c)
		require.NoError(t, err)
		placed := map[layout.ID]layout.Rect{}
		for _, p := range tr.Layout(c.Rect()).Panes {
			placed[p.ID] = p.Rect
		}
		panes := splitLines(l.direct("list-panes", "-t", window, "-F", "#{pane_id} #{pane_left} #{pane_top} #{pane_width} #{pane_height}"))
		require.Len(t, panes, 3)
		for _, line := range panes {
			var id string
			var r layout.Rect
			_, err := fmt.Sscanf(line, "%s %d %d %d %d", &id, &r.X, &r.Y, &r.W, &r.H)
			require.NoError(t, err)
			assert.Equal(t, r, placed[layout.ID(paneNumber(t, id))], "pane %s", id)
		}

		// A layout gmux writes, with a divider moved, is one tmux takes as it is.
		divider := tr.Layout(c.Rect()).Dividers[0]
		require.True(t, tr.Drag(divider.Ref, 30, 0, c.Rect()))
		mine := FormatLayout(tr.Cells(c.Rect()))
		require.NotEqual(t, text, mine)
		l.one(Cmd{"select-layout", "-t", window, mine})
		assert.Equal(t, mine, l.one(Cmd{"display-message", "-p", "-t", window, "#{window_layout}"}))
	})
}

func TestTheKeeperCommandsOfAWindow(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		ids := strings.Fields(l.one(Cmd{"new-window", "-d", "-t", l.session + ":", "-n", "a label", "-P", "-F",
			"#{window_id} #{pane_id}", "-c", "/tmp", "-e", "COLORTERM=truecolor", "-e", "GMUX_HOST=box", "--",
			"sh", "-c", "echo $COLORTERM $GMUX_HOST; pwd; exec sleep 600"}))
		require.Len(t, ids, 2)
		window, pane := ids[0], ids[1]
		for _, r := range l.do(
			Cmd{"set-option", "-w", "-t", window, "@gmux", "owner/key"},
			Cmd{"resize-window", "-t", window, "-x", "57", "-y", "13"},
		) {
			require.False(t, r.Err, r.Error())
		}
		assert.Equal(t, "owner/key 57x13 manual", l.state(window, "#{@gmux} #{window_width}x#{window_height} #{window-size}"))
		require.Eventually(t, func() bool { return strings.Contains(l.rec.out(paneNumber(t, pane)), "/tmp") }, wait, 10*time.Millisecond)
		assert.Contains(t, l.rec.out(paneNumber(t, pane)), "truecolor box")

		l.one(Cmd{"kill-window", "-t", window})
		require.Eventually(t, func() bool {
			for _, note := range l.rec.noted() {
				if note == "unlinked-window-close "+window || note == "window-close "+window {
					return true
				}
			}
			return false
		}, wait, 10*time.Millisecond, "tmux reports the window closed")
	})
}
