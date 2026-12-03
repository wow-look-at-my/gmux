// Scratch measurement, not for commit.
package zbench

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
	"github.com/wow-look-at-my/go-tmux/vt"
)

type flusher interface {
	io.Writer
	Flush() error
}

type codec struct {
	name   string
	binary bool
	make   func(w io.Writer) flusher
}

func zs(level zstd.EncoderLevel) func(io.Writer) flusher {
	return func(w io.Writer) flusher {
		e, err := zstd.NewWriter(w, zstd.WithEncoderLevel(level), zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(8<<20))
		if err != nil {
			panic(err)
		}
		return e
	}
}

func zl(w io.Writer) flusher {
	e, _ := zlib.NewWriterLevel(w, 6)
	return e
}

func TestMeasure(t *testing.T) {
	codecs := []codec{
		{"zlib6 (ssh -C)", false, zl},
		{"zstd text", false, zs(zstd.SpeedDefault)},
		{"zstd fastest text", false, zs(zstd.SpeedFastest)},
		{"zstd binary", true, zs(zstd.SpeedDefault)},
	}
	for _, path := range strings.Fields(os.Getenv("ZBENCH_FILES")) {
		raw, err := os.ReadFile(path)
		if err != nil {
			panic(err)
		}
		screen := vt.New(160, 50, vt.Options{})
		_, _ = screen.Write(raw)
		replay := screen.Replay()
		for _, chunk := range []int{4096, 128} {
			var msgs [][]byte
			for i := 0; i < len(raw); i += chunk {
				msgs = append(msgs, raw[i:min(i+chunk, len(raw))])
			}
			plain := 0
			for _, m := range msgs {
				plain += len("%output %1 \n") + len(tmuxctl.Escape(m))
			}
			replayText := "%begin 1 1 1\n160 50\n" + base64.StdEncoding.EncodeToString(replay) + "\n%end 1 1 1\n"
			t.Logf("\n%s chunk=%d: raw=%d plain-protocol=%d msgs=%d replay raw=%d text=%d\n",
				filepath.Base(path), chunk, len(raw), plain, len(msgs), len(replay), len(replayText))
			for _, c := range codecs {
				var out bytes.Buffer
				w := c.make(&out)
				start := time.Now()
				for _, m := range msgs {
					if c.binary {
						_, _ = w.Write([]byte{'o', 1, byte(len(m) >> 16), byte(len(m) >> 8), byte(len(m))})
						_, _ = w.Write(m)
					} else {
						_, _ = io.WriteString(w, "%output %1 "+tmuxctl.Escape(m)+"\n")
					}
					_ = w.Flush()
				}
				took := time.Since(start)
				stream := out.Len()
				if c.binary {
					_, _ = w.Write([]byte{'r', 1, 160, 50})
					_, _ = w.Write(replay)
				} else {
					_, _ = io.WriteString(w, replayText)
				}
				_ = w.Flush()
				t.Logf("  %-18s stream=%8d (%5.1f%% of plain, %5.1f B/msg) %6.0f MB/s  replay=+%d\n",
					c.name, stream, 100*float64(stream)/float64(plain), float64(stream)/float64(len(msgs)),
					float64(plain)/1e6/took.Seconds(), out.Len()-stream)
			}
		}
	}
}
