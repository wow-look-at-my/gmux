// auto.go holds a host that says for itself what keeps its programs: a gmux when it has one, else tmux. One shell
// line on the host picks, on the same connection that then speaks control mode.

package hosts

import (
	"github.com/wow-look-at-my/go-containers/set"
	"strings"
)

// auto reports a host whose user named neither a gmux nor a tmux command for it.
func (h Host) auto() bool { return !h.Gmux && len(h.Tmux) == 0 }

// The shell lines have no line break and no exclamation mark: a login shell that is csh reads both in its own way.
const (
	// hasGmux is true on a host whose PATH has a gmux.
	hasGmux = "command -v gmux >/dev/null 2>&1"
	hasTmux = "command -v tmux >/dev/null 2>&1"
	// gmuxNamesFunc prints the sessions a user made in the gmux of the host. An older gmux has only its plain listing.
	gmuxNamesFunc = `names() { gmux session list --names 2>/dev/null || gmux session list 2>/dev/null | ` +
		`sed -n 's/^\(.*\): [0-9][0-9]* windows (created .*/\1/p'; }; `
	gmuxMark, tmuxMark = "g ", "t "
)

// sh is the argv that runs a shell line on a host.
func sh(line string) []string { return []string{"sh", "-c", line} }

// shQuote makes a word one word of a shell line.
func shQuote(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

// autoKeeper starts the keeper of a host. The gmux there keeps the programs, unless tmux there holds the session
// of an earlier keeper.
func autoKeeper(session string) []string {
	return sh("if " + hasGmux + "; then tmux has-session -t =" + session + " 2>/dev/null || exec gmux server control; fi; " +
		"exec tmux -u -C new-session -A -s " + session + " -n gmux tmux wait-for gmux-anchor")
}

// autoMirror attaches to a session of a host: the session of that name in its gmux, else the one in its tmux.
func autoMirror(target string) []string {
	return sh(gmuxNamesFunc + "if " + hasGmux + " && names | grep -Fxq -- " + shQuote(target) +
		"; then exec gmux server control --attach " + shQuote(target) + "; fi; " +
		"exec tmux -u -C attach-session -t " + shQuote("="+target))
}

// autoSessions prints the sessions of a host, a line each: those of its gmux after gmuxMark, those of its tmux
// after tmuxMark. A host with neither program fails.
func autoSessions() []string {
	return sh(gmuxNamesFunc + "found=; " +
		"if " + hasGmux + `; then found=1; names | sed "s/^/` + gmuxMark + `/"; fi; ` +
		"if " + hasTmux + `; then found=1; tmux list-sessions -F "#{session_name}" 2>/dev/null | sed "s/^/` + tmuxMark + `/"; fi; ` +
		`test -n "$found" || { echo "the host has no gmux and no tmux on its PATH" >&2; exit 127; }`)
}

// autoProbe prints gmux on a host with a gmux, else the version of its tmux.
func autoProbe() []string {
	return sh("if " + hasGmux + "; then echo gmux; else exec tmux -V; fi")
}

// autoWindows prints the tag of each window of gmux's session in the tmux of a host. A host with no tmux has none.
func autoWindows(session string) []string {
	return sh(hasTmux + " || exit 0; exec tmux list-windows -t =" + session + ` -F "#{` + tagOption + `}"`)
}

// autoNames reads what autoSessions printed. A name the gmux and the tmux of a host both have is listed once. keeper
// is the tmux session that holds gmux's own windows, which is no session of the user's.
func autoNames(out, keeper string) []string {
	var names []string
	seen := set.New[string]()
	for _, line := range strings.Split(out, "\n") {
		name, ok := strings.CutPrefix(line, gmuxMark)
		if !ok {
			if name, ok = strings.CutPrefix(line, tmuxMark); !ok || name == keeper {
				continue
			}
		}
		if name != "" && !seen.Contains(name) {
			seen.Add(name)
			names = append(names, name)
		}
	}
	return names
}
