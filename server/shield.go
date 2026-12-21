// shield.go holds the command a client's menu runs to keep the out-of-memory killer of Linux off this server.

package server

import (
	"os"
	"strings"

	"github.com/wow-look-at-my/go-tmux/pty"
)

// executable is the path of this program. A test replaces it.
var executable = os.Executable

// risk says what can end this server and all its sessions at once, for the cell that warns of it.
func (s *Server) risk() string { return stand().Risk }

// stand says where this server stands with what ends a whole control group. A test replaces it.
var stand = func() pty.Standing { return pty.Stand(os.Getpid()) }

// shield is the command that has root keep off what ends this server: `gmux server shield` in a window. This holds
// where sudo can ask for the password. It is nil on a system with no such killer, and once nothing ends the server.
func (s *Server) shield() []string {
	if _, passed, ok := pty.Score(); !ok || passed && stand().Free() {
		return nil
	}
	exe, err := executable()
	if err != nil {
		return nil
	}
	return []string{"/bin/sh", "-c", shieldLine, "sh", exe, s.opts.Socket}
}

// shieldLine runs the command for a gmux and its socket. The window stays until a key, so the answer can be read.
const shieldLine = `"$1" -S "$2" server shield; printf '\nEnter closes this window. '; read line`

// Format variables a gmux on another host reads of this server: the risk, and the shell line that ends it here.
const (
	riskVar   = "gmux_risk"
	shieldVar = "gmux_shield"
)

// word makes a text one word of a shell line.
func word(text string) string { return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'" }

// standing adds where this server stands to the variables of a format, for a gmux on another host that shows it.
func (s *Server) standing(vars map[string]string) map[string]string {
	risk := s.risk()
	if argv := s.shield(); risk != "" && argv != nil {
		vars[riskVar] = risk
		vars[shieldVar] = "set -- " + word(argv[4]) + " " + word(argv[5]) + "; " + shieldLine
	}
	return vars
}
