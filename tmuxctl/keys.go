// keys.go holds the commands that type bytes into a pane.

package tmuxctl

import "encoding/hex"

// keyChunk bounds the bytes one send-keys command carries.
const keyChunk = 256

// Keys is the send-keys commands that type b into a pane, in order. A run of printable ASCII goes as literal
// text. Every other byte goes as hex, so tmux passes it on unchanged.
func Keys(pane string, b []byte) []Cmd {
	var cmds []Cmd
	for len(b) > 0 {
		n := 0
		if printable(b[0]) {
			for n < len(b) && n < keyChunk && printable(b[n]) {
				n++
			}
			cmds = append(cmds, Cmd{"send-keys", "-t", pane, "-l", "--", string(b[:n])})
		} else {
			for n < len(b) && n < keyChunk && !printable(b[n]) {
				n++
			}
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
