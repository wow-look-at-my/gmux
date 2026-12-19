package mux

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/keys"
	"github.com/wow-look-at-my/tml/input"
)

// readerEnv marks the process that is the reader of TestAProgramReadsEachPointerReportWhole.
const readerEnv = "GMUX_TEST_READER"

// TestReaderOfPointerReports is the program of a pane in TestAProgramReadsEachPointerReportWhole, and does nothing
// as a test of its own. It reads its terminal the way a program's input library does: as much as there is, into a
// buffer of a fixed size. A read that did not fill the buffer is all the input there was. The library then takes
// an escape with nothing after it as the escape key. So the reader counts each such read that ends inside a report.
func TestReaderOfPointerReports(t *testing.T) {
	if os.Getenv(readerEnv) == "" {
		return
	}
	raw := exec.Command("stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	if err := raw.Run(); err != nil {
		fmt.Printf("stty failed: %v\r\n", err)
		os.Exit(1)
	}
	fmt.Print("reader-ready\r\n")
	buf := make([]byte, 1024)
	cut, reports := 0, 0
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil || n == 0 {
			fmt.Printf("read failed: %v\r\n", err)
			os.Exit(1)
		}
		reports += strings.Count(string(buf[:n]), "M")
		last := buf[n-1]
		if last == 'Q' {
			fmt.Printf("reports=%d cut=%d.\r\n", reports, cut)
			// The pane goes with its program, so the program stays until the test has read the line.
			time.Sleep(time.Hour)
			os.Exit(0)
		}
		if n < len(buf) && last != 'M' {
			cut++
		}
	}
}

// A pointer that moves over a pane sends its program a report for each cell. A report that reaches the program in
// halves reads as the escape key and then as text, which ends what the program was doing.
func TestAProgramReadsEachPointerReportWhole(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{
		Env:   append(os.Environ(), readerEnv+"=1"),
		Spawn: Spawn{Command: []string{os.Args[0], "-test.run=^TestReaderOfPointerReports$"}},
	})
	shows(t, m, s, "reader-ready")
	pane := m.ActivePane(s)

	const reports = 20000
	modes := keys.Modes{MouseSGR: true}
	move := input.Mouse{Action: input.Motion, Button: input.ButtonNone}
	for i := range reports {
		pane.Input(keys.Mouse(move, i%200, i%50, modes))
		if i%500 == 0 {
			// The pointer moves in bursts, with the program reading between them.
			time.Sleep(time.Millisecond)
		}
	}
	pane.Input([]byte("Q"))
	shows(t, m, s, "reports="+strconv.Itoa(reports)+" cut=")
	require.Contains(t, screenText(m, s), "reports="+strconv.Itoa(reports)+" cut=0.",
		"every read of the program ended at the end of a report")
}
