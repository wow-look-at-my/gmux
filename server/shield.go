// shield.go holds the command a client's menu runs to keep the out-of-memory killer of Linux off this server.

package server

import (
	"os"

	"github.com/wow-look-at-my/go-tmux/pty"
)

// executable is the path of this program. A test replaces it.
var executable = os.Executable

// shield is the command that has root tell the kernel never to take this server: `gmux server shield` in a
// window. This holds where sudo can ask for the password. It is nil on a system with no such killer, and once
// the killer passes this server over.
func (s *Server) shield() []string {
	if _, shielded, ok := pty.Score(); !ok || shielded {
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
