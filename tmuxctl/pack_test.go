package tmuxctl

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// packHeard keeps the output a client reports.
type packHeard struct {
	mu     sync.Mutex
	output []byte
}

func (h *packHeard) Output(_ int, data []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.output = append(h.output, data...)
}

func (h *packHeard) Notify(string, string) {}

func (h *packHeard) got() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return string(h.output)
}

// packHost is the far side of a client in a test: it reads the client's command lines and writes answers.
type packHost struct {
	t     *testing.T
	out   *io.PipeWriter
	lines chan string
}

func newPackHost(t *testing.T) (*packHost, *Client, *packHeard) {
	fromClient, toHost := io.Pipe()
	fromHost, toClient := io.Pipe()
	h := &packHost{t: t, out: toClient, lines: make(chan string, 16)}
	go func() {
		buf := make([]byte, 4096)
		var pending string
		for {
			n, err := fromClient.Read(buf)
			pending += string(buf[:n])
			for {
				line, rest, ok := strings.Cut(pending, "\n")
				if !ok {
					break
				}
				pending = rest
				h.lines <- line
			}
			if err != nil {
				return
			}
		}
	}()
	heard := &packHeard{}
	c := New(heard)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		toClient.Close()
		fromClient.Close()
	})
	go func() { _ = c.Run(ctx, fromHost, toHost, nil) }()
	_, err := io.WriteString(h.out, "%begin 1 0 0\n%end 1 0 0\n")
	require.NoError(t, err)
	return h, c, heard
}

func (h *packHost) line() string {
	select {
	case line := <-h.lines:
		return line
	case <-time.After(5 * time.Second):
		h.t.Fatal("the client sent no command")
		return ""
	}
}

func TestAPackedStreamCarriesBytesAsTheyAre(t *testing.T) {
	host, c, heard := newPackHost(t)
	packed := make(chan bool, 1)
	require.NoError(t, c.Pack(func(ok bool) { packed <- ok }))
	assert.Equal(t, "compress zstd", host.line())

	// Plain output before the answer, the answer, and then the packed stream.
	_, err := io.WriteString(host.out, "%output %1 plain\\015\\012\n%begin 1 1 1\n%end 1 1 1\n")
	require.NoError(t, err)
	assert.True(t, <-packed)

	w, err := NewPacker(host.out)
	require.NoError(t, err)
	data := "raw \\ bytes\r\nand a second line\x1b[0m\r"
	_, err = io.WriteString(w, PackOutput("%1", []byte(data))+"\n")
	require.NoError(t, err)
	require.NoError(t, w.Flush())
	require.Eventually(t, func() bool { return heard.got() == "plain\r\n"+data }, 5*time.Second, 5*time.Millisecond, heard.got())

	// A replay keeps its bytes too, and a line that looks like the end of the answer does not end it.
	answers := make(chan []Result, 1)
	require.NoError(t, c.Send(func(r []Result) { answers <- r }, Replay("%1")...))
	host.line()
	screen := "%end 1 2 1\nrow two\r\n" + binMark + "9"
	lines := ReplayLines(80, 24, []byte(screen), true)
	_, err = io.WriteString(w, "%begin 1 2 1\n"+Pack(lines[0])+"\n"+Pack(lines[1])+"\n%end 1 2 1\n")
	require.NoError(t, err)
	require.NoError(t, w.Flush())
	got, err := ParseReplay(<-answers)
	require.NoError(t, err)
	assert.Equal(t, Screen{Cols: 80, Rows: 24, Bytes: []byte(screen)}, got)
}

func TestAHostThatDoesNotCompressStaysPlain(t *testing.T) {
	host, c, heard := newPackHost(t)
	packed := make(chan bool, 1)
	require.NoError(t, c.Pack(func(ok bool) { packed <- ok }))
	host.line()
	_, err := io.WriteString(host.out, "%begin 1 1 1\nunknown command: compress\n%error 1 1 1\n%output %1 still plain\n")
	require.NoError(t, err)
	assert.False(t, <-packed)
	require.Eventually(t, func() bool { return heard.got() == "still plain" }, 5*time.Second, 5*time.Millisecond)
}

func TestALaterUpdatePointsAtAnEarlierOne(t *testing.T) {
	var wire bytes.Buffer
	w, err := NewPacker(&wire)
	require.NoError(t, err)
	// Bytes that do not compress by themselves: the second copy can only be small through the first.
	noise := make([]byte, 4096)
	state := uint32(1)
	for i := range noise {
		state = state*1664525 + 1013904223
		noise[i] = byte(state >> 24)
	}
	line := PackOutput("%1", noise) + "\n"
	_, err = io.WriteString(w, line)
	require.NoError(t, err)
	require.NoError(t, w.Flush())
	first := wire.Len()
	_, err = io.WriteString(w, line)
	require.NoError(t, err)
	require.NoError(t, w.Flush())
	second := wire.Len() - first
	assert.Greater(t, first, len(noise), "the first copy has nothing to point at")
	assert.Less(t, second, 64, "the second copy points at the first")
}
