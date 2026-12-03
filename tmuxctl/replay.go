// replay.go holds the half of control mode that a gmux host speaks: reading a command line. That replay.go is
// escaping output, and the replay that reads a pane whole.

package tmuxctl

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Replay is the command that reads a pane of a gmux host whole.
func Replay(pane string) []Cmd { return []Cmd{{"capture-pane", "-p", "-X", "-t", pane}} }

// rawReplay marks a replay whose bytes are not base64.
const rawReplay = " raw"

// ReplayLines is the answer to Replay. A packed stream carries the bytes as they are.
func ReplayLines(cols, rows int, data []byte, packed bool) []string {
	size := strconv.Itoa(cols) + " " + strconv.Itoa(rows)
	if packed {
		return []string{size + rawReplay, string(data)}
	}
	return []string{size, base64.StdEncoding.EncodeToString(data)}
}

// ParseReplay reads the answer to Replay.
func ParseReplay(results []Result) (Screen, error) {
	if len(results) != 1 || results[0].Err || len(results[0].Lines) != 2 {
		return Screen{}, fmt.Errorf("the host did not replay the pane: %v", results)
	}
	lines := results[0].Lines
	var s Screen
	if _, err := fmt.Sscanf(lines[0], "%d %d", &s.Cols, &s.Rows); err != nil {
		return Screen{}, fmt.Errorf("the host replayed a pane of no size: %q", lines[0])
	}
	if strings.HasSuffix(lines[0], rawReplay) {
		s.Bytes = []byte(lines[1])
		return s, nil
	}
	data, err := base64.StdEncoding.DecodeString(lines[1])
	if err != nil {
		return Screen{}, err
	}
	s.Bytes = data
	return s, nil
}

// Escape writes output the way %output carries it: a byte below a space, and the backslash, as octal digits.
func Escape(data []byte) string {
	var b strings.Builder
	for _, c := range data {
		if c < ' ' || c == '\\' {
			fmt.Fprintf(&b, "\\%03o", c)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// ParseLine reads one command line the way tmux does: words, quotes, and a lone semicolon between commands.
func ParseLine(line string) ([]Cmd, error) {
	var (
		cmds []Cmd
		cmd  Cmd
		word strings.Builder
		have bool
	)
	end := func() {
		if have {
			cmd = append(cmd, word.String())
		}
		word.Reset()
		have = false
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == ' ' || c == '\t':
			end()
		case c == ';' && !have:
			end()
			if len(cmd) > 0 {
				cmds = append(cmds, cmd)
			}
			cmd = nil
		case c == '\'':
			j := strings.IndexByte(line[i+1:], '\'')
			if j < 0 {
				return nil, errors.New("a single quote has no end")
			}
			word.WriteString(line[i+1 : i+1+j])
			have = true
			i += j + 1
		case c == '"':
			have = true
			for i++; ; i++ {
				if i >= len(line) {
					return nil, errors.New("a double quote has no end")
				}
				if line[i] == '"' {
					break
				}
				if line[i] == '\\' && i+1 < len(line) {
					i++
				}
				word.WriteByte(line[i])
			}
		case c == '\\' && i+1 < len(line):
			i++
			word.WriteByte(line[i])
			have = true
		default:
			word.WriteByte(c)
			have = true
		}
	}
	end()
	if len(cmd) > 0 {
		cmds = append(cmds, cmd)
	}
	return cmds, nil
}
