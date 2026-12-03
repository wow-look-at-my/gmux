// pack.go holds the packed stream: what a gmux host writes after its client asked for compression.

package tmuxctl

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const (
	// packWindow is how far back a packed stream can point. Both ends hold this much.
	packWindow = 8 << 20
	// binMark starts the header of a line that is sent by length.
	binMark = "%bin "
	// maxBin is the longest line a client reads by length.
	maxBin = 256 << 20
)

// PackCmd asks a gmux host to compress all it writes after the answer.
func PackCmd() Cmd { return Cmd{"compress", "zstd"} }

// NewPacker returns the writer of a packed stream. It is one zstd frame: a Flush ends a block, and each block
// can point at all the blocks before it inside the window.
func NewPacker(w io.Writer) (*zstd.Encoder, error) {
	return zstd.NewWriter(w,
		zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(packWindow))
}

// newUnpacker returns the reader of a packed stream.
func newUnpacker(r io.Reader) (*zstd.Decoder, error) {
	return zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(packWindow))
}

// Pack makes a line safe for a packed stream. A line that a line reader cannot read whole goes by length.
func Pack(line string) string {
	if strings.HasPrefix(line, binMark) || strings.ContainsAny(line, "\r\n") {
		return binMark + strconv.Itoa(len(line)) + "\n" + line
	}
	return line
}

// PackOutput is the line that carries a pane's output in a packed stream. The bytes are not escaped.
func PackOutput(pane string, data []byte) string {
	return Pack("%data " + pane + " " + string(data))
}

// readBin reads a line that came by its length, and the newline after it.
func readBin(r io.Reader, size string) (string, error) {
	n, err := strconv.Atoi(size)
	if err != nil || n < 0 || n > maxBin {
		return "", fmt.Errorf("the host wrote a line of no length: %.40q", size)
	}
	buf := make([]byte, n+1)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	if buf[n] != '\n' {
		return "", errors.New("the host wrote a line longer than it said")
	}
	return string(buf[:n]), nil
}

// parseData reads the pane and the bytes of a %data line.
func parseData(rest string) (pane int, data []byte, ok bool) {
	id, rest, _ := strings.Cut(rest, " ")
	pane, ok = PaneID(id)
	return pane, []byte(rest), ok
}
