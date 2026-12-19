package tmuxctl

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
)

// TestReaderOfPointerReports is the program of a pane, and does nothing as a test of its own.
func TestReaderOfPointerReports(t *testing.T) { ttytest.ReadReports() }

func TestAPointerReportIsOneCommand(t *testing.T) {
	cmds := Keys("%2", []byte("\x1b[<35;10;5M"))
	require.Len(t, cmds, 1, "an escape sent apart from its report reads as the escape key")
	assert.Equal(t, Cmd{"send-keys", "-t", "%2", "-H", "1b", "5b", "3c", "33", "35", "3b", "31", "30", "3b", "35", "4d"}, cmds[0])
}

// A program on a host reads each report of the pointer in one piece.
func TestAProgramUnderTmuxReadsEachPointerReportWhole(t *testing.T) {
	eachTmux(t, func(t *testing.T, bin string) {
		l := start(t, bin)
		_, pane := l.window(ttytest.ReaderScript())
		number := paneNumber(t, pane)
		require.Eventually(t, func() bool { return strings.Contains(l.rec.out(number), "reader-ready") }, wait, 10*time.Millisecond)

		// Few enough that the terminal of the program holds them all: only a report sent in parts is read in parts.
		const reports = 300
		for i := range reports {
			report := "\x1b[<35;" + strconv.Itoa(1+i%50) + ";" + strconv.Itoa(1+i%15) + "M"
			for _, r := range l.do(Keys(pane, []byte(report))...) {
				require.False(t, r.Err, r.Error())
			}
		}
		l.do(Keys(pane, []byte("Q"))...)
		want := "reports=" + strconv.Itoa(reports) + " cut="
		require.Eventually(t, func() bool { return strings.Contains(l.rec.out(number), want) }, wait, 10*time.Millisecond)
		assert.Contains(t, l.rec.out(number), want+"0.", "every read of the program ended at the end of a report")
	})
}
