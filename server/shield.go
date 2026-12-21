// shield.go holds the command a client's menu runs to keep the out-of-memory killer of Linux off this server.

package server

import (
	"os"

	"github.com/wow-look-at-my/go-tmux/pty"
)

// executable is the path of this program. A test replaces it.
var executable = os.Executable

// risk says what can end this server and all its sessions at once, for the cell that warns of it.
func (s *Server) risk() string { return pty.Stand(os.Getpid()).Risk }

// shield is the command that has root keep off what ends this server: `gmux server shield` in a window. This holds
// where sudo can ask for the password. It is nil on a system with no such killer, and once nothing ends the server.
func (s *Server) shield() []string {
	if _, passed, ok := pty.Score(); !ok || passed && pty.Stand(os.Getpid()).Free() {
		return nil
	}
	exe, err := executable()
	if err != nil {
		return nil
	}
	// The window stays until a key, so the answer of the command can be read.
	line := `"$0" -S "$1" server shield; printf '\nEnter closes this window. '; read line`
	return []string{"/bin/sh", "-c", line, exe, s.opts.Socket}
}
