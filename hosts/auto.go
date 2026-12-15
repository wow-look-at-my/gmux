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
	// gmuxNamesFunc prints the sessions a user made in the gmux of the host. An older gmux has only its plain listing.
	gmuxNamesFunc = `names() { gmux session list --names 2>/dev/null || gmux session list 2>/dev/null | ` +
		`sed -n 's/^\(.*\): [0-9][0-9]* windows (created .*/\1/p'; }; `
	gmuxMark, tmuxMark = "g ", "t "

	// keeperSocket names the tmux socket of gmux's own session. The default socket stays the user's.
	keeperSocket = "gmux"

	// tmuxBin sets t to the tmux of the user's sessions on the host.
	tmuxBin = tmuxFunc + `t=$(tmuxbin default); `

	// tmuxFunc is the shell function tmuxbin. It prints the tmux of the socket it is given. This covers the
	// program of the server on that socket, else the tmux on the PATH, else nothing. Only a client of the
	// server's own version is sure to speak to it. Linux alone names the program of a socket, in /proc.
	tmuxFunc = `tmuxbin() { u=$(id -u 2>/dev/null); d=${TMUX_TMPDIR:-/tmp}; ` +
		`d=$(cd "$d" 2>/dev/null && pwd -P) || d=${TMUX_TMPDIR:-/tmp}; s=${d%/}/tmux-$u/$1; ` +
		`if [ -n "$u" ] && [ -S "$s" ] && [ -r /proc/net/unix ]; then ` +
		// Its line ends in its path.
		`n=$(awk -v s=" $s" '$4 == "00010000" && substr($0, length($0) - length(s) + 1) == s { print $7; exit }' /proc/net/unix 2>/dev/null); ` +
		`if [ -n "$n" ]; then set -- /proc/self/fd; for p in /proc/[0-9]*; do if [ -O "$p" ]; then set -- "$@" "$p/fd"; fi; done; ` +
		`p=$(ls -l "$@" 2>/dev/null | awk -v n="socket:[$n]" '/^\/proc\/.*:$/ { split($0, a, "/"); p = a[3] } ` +
		`$NF == n && p ~ /^[0-9]+$/ { print p; exit }'); ` +
		`if [ -n "$p" ]; then e=$(readlink "/proc/$p/exe" 2>/dev/null); ` +
		`if [ -n "$e" ] && [ -x "$e" ]; then printf %s "$e"; return 0; fi; ` +
		// A program whose file is gone still runs from its process.
		`if [ -x "/proc/$p/exe" ]; then printf %s "/proc/$p/exe"; return 0; fi; fi; fi; fi; ` +
		`if command -v tmux >/dev/null 2>&1; then printf tmux; fi; }; `
	// needTmux ends a line on a host with no tmux.
	needTmux = `if [ -z "$t" ]; then echo "the host has no tmux on its PATH" >&2; exit 127; fi; `
)

// sh is the argv that runs a shell line on a host.
func sh(line string) []string { return []string{"sh", "-c", line} }

// shQuote makes a word one word of a shell line.
func shQuote(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

// autoKeeper starts the keeper of a host. The gmux there keeps the programs, unless tmux there holds the session
// of an earlier keeper.
func autoKeeper(session string) []string {
	return sh(keeperBin(session) + "if " + hasGmux + `; then if [ -n "$t" ] && "$t" -L "$L" has-session -t =` + session +
		" 2>/dev/null; then :; else exec gmux server control; fi; fi; " + needTmux +
		`exec "$t" -L "$L" -u -C new-session -A -s ` + session + ` -n gmux "$t" wait-for gmux-anchor`)
}

// keeperBin sets L to the socket of gmux's session on a host, and t to the
// tmux of that socket. The session is on a socket of its own, so the tmux a
// user runs in a pane meets no server of gmux.
func keeperBin(session string) string {
	return tmuxFunc + `t=$(tmuxbin default); if [ -n "$t" ] && "$t" has-session -t =` + session +
		` 2>/dev/null; then L=default; else L=` + keeperSocket + `; t=$(tmuxbin "$L"); fi; `
}

// autoMirror attaches to a session of a host: the session of that name in its gmux, else the one in its tmux.
func autoMirror(target string) []string {
	return sh(gmuxNamesFunc + "if " + hasGmux + " && names | grep -Fxq -- " + shQuote(target) +
		"; then exec gmux server control --attach " + shQuote(target) + "; fi; " + tmuxBin + needTmux +
		`exec "$t" -u -C attach-session -t ` + shQuote("="+target))
}

// autoSessions prints the sessions of a host, a line each: those of its gmux after gmuxMark, those of its tmux
// after tmuxMark. A host with neither program fails. A tmux that fails ends the line with its status, and its
// own words stay on the standard error.
func autoSessions() []string {
	return sh(gmuxNamesFunc + tmuxBin + "found=; " +
		"if " + hasGmux + `; then found=1; names | sed "s/^/` + gmuxMark + `/"; fi; ` +
		`if [ -n "$t" ]; then found=1; if out=$("$t" list-sessions -F "#{session_name}"); then ` +
		`if [ -n "$out" ]; then printf "%s\n" "$out" | sed "s/^/` + tmuxMark + `/"; fi; else exit $?; fi; fi; ` +
		`test -n "$found" || { echo "the host has no gmux and no tmux on its PATH" >&2; exit 127; }`)
}

// autoProbe prints gmux on a host with a gmux, else the version of the tmux that keeps gmux's session.
func autoProbe(session string) []string {
	return sh("if " + hasGmux + "; then echo gmux; else " + keeperBin(session) + needTmux + `v=$("$t" -V) || exit $?; echo "tmux ${v#* }"; fi`)
}

// autoWindows prints the tag of each window of gmux's session in the tmux of a host. A host with no tmux has none.
func autoWindows(session string) []string {
	return sh(keeperBin(session) + `[ -n "$t" ] || exit 0; exec "$t" -L "$L" list-windows -t =` + session + ` -F "#{` + tagOption + `}"`)
}

// autoUnanchor runs kill in the tmux of a host when guard is true in the session target names. A host with no
// tmux has no session to take away.
func autoUnanchor(session, target, guard, kill string) []string {
	return sh(keeperBin(session) + `[ -n "$t" ] || exit 0; exec "$t" -L "$L" if-shell -F -t ` + shQuote(target+":") + " " + shQuote(guard) + " " + shQuote(kill))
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
