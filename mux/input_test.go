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

// TestReaderOfPointerReports is the program of a pane in
// TestAProgramReadsEachPointerReportWhole, and does nothing as a test of its
// own. It reads its terminal the way a program's input library does: as much
// as there is, into a buffer of a fixed size. A read that did not fill the
// buffer is all the input there was. The library then takes an escape with
// nothing after it as the escape key. So the reader counts each such read
// that ends inside a report. It says how much it has read after each, so that
// the test sends no more than the program has read.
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
			fmt.Printf("\rreports=%d cut=%d.\r\n", reports, cut)
			// The pane goes with its program, so the program stays until the test has read the line.
			time.Sleep(time.Hour)
			os.Exit(0)
		}
		if n < len(buf) && last != 'M' {
			cut++
		}
		// One line, rewritten: the count is what the test waits for before it sends the next reports.
		fmt.Printf("\rread=%d cut=%d", reports, cut)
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
	// The pointer moves in bursts, with the program reading between them.
	const burst = 32
	for sent := 0; sent < reports; {
		more := min(burst, reports-sent)
		for i := range more {
			pane.Input(keys.Mouse(move, (sent+i)%200, (sent+i)%50, modes))
		}
		sent += more
		waitsRead(t, m, s, sent)
	}
	pane.Input([]byte("Q"))
	shows(t, m, s, "reports="+strconv.Itoa(reports)+" cut=")
	require.Contains(t, screenText(m, s), "reports="+strconv.Itoa(reports)+" cut=0.",
		"every read of the program ended at the end of a report")
}

// waitsRead waits until the program of the pane has read count pointer reports.
func waitsRead(t *testing.T, m *Mux, s *Session, count int) {
	t.Helper()
	want := "read=" + strconv.Itoa(count) + " "
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(200 * time.Microsecond) {
		if strings.Contains(screenText(m, s), want) {
			return
		}
	}
	t.Fatalf("the program read no %d reports. It shows:\n%s", count, screenText(m, s))
}
