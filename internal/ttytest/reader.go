// reader.go holds ReaderEnv.

package ttytest

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ReaderEnv marks the process that is a reader of pointer reports.
const ReaderEnv = "GMUX_TEST_READER"

// ReaderTest is the name of the test function that each package with a reader has. It calls ReadReports.
const ReaderTest = "TestReaderOfPointerReports"

// ReaderScript is the shell line that runs this test binary as a reader of pointer reports.
func ReaderScript() string {
	return ReaderEnv + "=1 exec " + os.Args[0] + " -test.run='^" + ReaderTest + "$'"
}

// ReadReports reads the terminal the way a program's input library does: all the input there is, into a buffer of
// a fixed size. A read that did not fill the buffer is all there was, and the library then takes an escape with
// nothing after it. This holds for the escape key. So the reader counts each such read that ends inside a report.
// It prints the counts when it reads a Q. In a process that is no reader it does nothing.
func ReadReports() {
	if os.Getenv(ReaderEnv) == "" {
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
		}
		if n < len(buf) && last != 'M' {
			cut++
		}
	}
}
