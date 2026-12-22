// server_log.go keeps the log of a server to a size.

package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
)

const (
	// logLimit is the size the log of a server stays under.
	logLimit = 1 << 20
	// logKeep is how much of the end of the log a cut leaves.
	logKeep = 256 << 10
)

// serverLog writes to the log file a client started the server with, and cuts
// a file that grows past its limit. It cuts in place.
type serverLog struct {
	file        *os.File
	path        string
	limit, keep int64
	// failed is set after a cut that did not work, which the log says one time.
	failed bool
}

// newServerLog is the writer of a server's log lines. It cuts only the file at path, and never a file the user sent
// the output to.
func newServerLog(out io.Writer, path string) io.Writer {
	file, ok := out.(*os.File)
	if !ok {
		return out
	}
	return &serverLog{file: file, path: path, limit: logLimit, keep: logKeep}
}

// Write implements io.Writer. The logger calls it for one line at a time.
func (l *serverLog) Write(line []byte) (int, error) {
	if err := l.cut(int64(len(line))); err != nil && !l.failed {
		l.failed = true
		fmt.Fprintf(l.file, "error: cannot cut the log %s: %v\n", l.path, err)
	}
	return l.file.Write(line)
}

// cut leaves the end of a file that more bytes would take past the limit.
func (l *serverLog) cut(more int64) error {
	info, err := l.file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size()+more <= l.limit {
		return nil
	}
	named, err := os.Stat(l.path)
	if os.IsNotExist(err) || (err == nil && !os.SameFile(info, named)) {
		return nil
	}
	if err != nil {
		return err
	}
	in, err := os.Open(l.path)
	if err != nil {
		return err
	}
	defer in.Close()
	end, err := io.ReadAll(io.NewSectionReader(in, max(0, info.Size()-l.keep), l.keep))
	if err != nil {
		return err
	}
	// The first line that stays is whole.
	if at := bytes.IndexByte(end, '\n'); at >= 0 {
		end = end[at+1:]
	}
	if err := l.file.Truncate(0); err != nil {
		return err
	}
	// A file that is not open for append writes on from its old end without this.
	if _, err := l.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err = fmt.Fprintf(l.file, "the log passed %d bytes: its oldest %d bytes are gone\n%s", l.limit, info.Size()-int64(len(end)), end)
	return err
}
