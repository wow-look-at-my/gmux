// keys.go holds the commands that type bytes into a pane.

package tmuxctl

import "encoding/hex"

// keyChunk bounds the bytes one send-keys command carries.
const keyChunk = 256

// Keys is the send-keys commands that type b into a pane, in order. Printable ASCII alone goes as literal text.
// Input with any other byte goes whole as hex, so tmux passes it on unchanged and in one piece. An escape typed
// by a command of its own reaches the program apart from its sequence, and the program reads the escape key.
func Keys(pane string, b []byte) []Cmd {
	literal := true
	for _, c := range b {
		literal = literal && printable(c)
	}
	var cmds []Cmd
	for len(b) > 0 {
		n := min(len(b), keyChunk)
		if literal {
			cmds = append(cmds, Cmd{"send-keys", "-t", pane, "-l", "--", string(b[:n])})
		} else {
			cmd := Cmd{"send-keys", "-t", pane, "-H"}
			for _, c := range b[:n] {
				cmd = append(cmd, hex.EncodeToString([]byte{c}))
			}
			cmds = append(cmds, cmd)
		}
		b = b[n:]
	}
	return cmds
}

func printable(b byte) bool { return b >= 0x20 && b < 0x7f }
