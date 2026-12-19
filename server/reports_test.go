package server

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// TestReaderOfPointerReports is the program of a pane, and does nothing as a test of its own.
func TestReaderOfPointerReports(t *testing.T) { ttytest.ReadReports() }

// A gmux on another host types the pointer's reports into a program here. The program reads each in one piece.
func TestAProgramOfAControlSessionReadsEachPointerReportWhole(t *testing.T) {
	_, path := startServer(t)
	c, h := controlClient(t, path)
	r := ask(t, c,
		tmuxctl.Cmd{"set-option", "-t", "$0", "default-size", "70x15"},
		tmuxctl.Cmd{"new-window", "-d", "-t", "$0:", "-P", "-F", "#{pane_id}", "--", "sh", "-c", ttytest.ReaderScript()},
	)
	require.False(t, r[1].Err, r[1].Error())
	pane := r[1].Lines[0]
	number, ok := tmuxctl.PaneID(pane)
	require.True(t, ok)
	require.Eventually(t, func() bool { return strings.Contains(h.of(number), "reader-ready") }, wait, tick)

	// Few enough that the terminal of the program holds them all: only a report sent in parts is read in parts.
	const reports = 300
	for i := range reports {
		report := "\x1b[<35;" + strconv.Itoa(1+i%50) + ";" + strconv.Itoa(1+i%15) + "M"
		ask(t, c, tmuxctl.Keys(pane, []byte(report))...)
	}
	ask(t, c, tmuxctl.Keys(pane, []byte("Q"))...)
	want := "reports=" + strconv.Itoa(reports) + " cut="
	require.Eventually(t, func() bool { return strings.Contains(h.of(number), want) }, wait, tick)
	assert.Contains(t, h.of(number), want+"0.", "every read of the program ended at the end of a report")
}
