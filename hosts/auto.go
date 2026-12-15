// auto.go holds a host that says for itself what keeps its programs: a gmux when it has one, else tmux. One shell
// line on the host picks, on the same connection that then speaks control mode.

package hosts

import (
	"github.com/wow-look-at-my/go-containers/set"
	"strings"
)

// auto reports a host whose user named neither a gmux nor a tmux command for it.
func (h Host) auto() bool { return !h.Gmux && len(h.Tmux) == 0 }

// binDirs are the directories a line searches for a program that the PATH of a non-interactive ssh session leaves out.
var binDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}

// inBinDirs makes the shell snippet that prints the program of the first of binDirs that holds one. It is nothing
// when there is no directory to search.
func inBinDirs(program string) string {
	if len(binDirs) == 0 {
		return ""
	}
	dirs := make([]string, len(binDirs))
	for i, dir := range binDirs {
		dirs[i] = shQuote(dir)
	}
	return `for d in ` + strings.Join(dirs, " ") + `; do if [ -x "$d/` + program +
		`" ]; then printf %s "$d/` + program + `"; return 0; fi; done; `
}

// The shell lines have no line break and no exclamation mark: a login shell that is csh reads both in its own way.
const (
	// sockBin prints the executable of the process listening on a unix socket path, when Linux's /proc names it.
	sockBin = `sockbin() { if [ -n "$1" ] && [ -S "$1" ] && [ -r /proc/net/unix ]; then ` +
		`d=${1%/*}; b=${1##*/}; d=$(cd "$d" 2>/dev/null && pwd -P) || d=${1%/*}; s=${d%/}/$b; ` +
		// Its line ends in its path.
		`n=$(awk -v s=" $s" '$4 == "00010000" && substr($0, length($0) - length(s) + 1) == s { print $7; exit }' /proc/net/unix 2>/dev/null); ` +
		`if [ -n "$n" ]; then set -- /proc/self/fd; for p in /proc/[0-9]*; do if [ -O "$p" ]; then set -- "$@" "$p/fd"; fi; done; ` +
		`p=$(ls -l "$@" 2>/dev/null | awk -v n="socket:[$n]" '/^\/proc\/.*:$/ { split($0, a, "/"); p = a[3] } ` +
		`$NF == n && p ~ /^[0-9]+$/ { print p; exit }'); ` +
		`if [ -n "$p" ]; then e=$(readlink "/proc/$p/exe" 2>/dev/null); ` +
		`if [ -n "$e" ] && [ -x "$e" ]; then printf %s "$e"; return 0; fi; ` +
		// A program whose file is gone still runs from its process.
		`if [ -x "/proc/$p/exe" ]; then printf %s "/proc/$p/exe"; return 0; fi; fi; fi; fi; return 1; }; `

	// gmuxBinShell sets g to the gmux of the host and exports GMUX_SOCKET. The server listens on a socket whose
	// directory a non-interactive ssh session often leaves out, such as /run/user/$UID. When XDG_RUNTIME_DIR is
	// unset. The program is often outside that PATH too, in a user bin directory like ~/.local/bin.
	gmuxBinShell = sockBin + `gmuxsock() { if [ -n "$GMUX_SOCKET" ]; then printf %s "$GMUX_SOCKET"; return 0; fi; ` +
		`if [ -n "$XDG_RUNTIME_DIR" ] && [ -S "$XDG_RUNTIME_DIR/gmux/default.sock" ]; then printf %s "$XDG_RUNTIME_DIR/gmux/default.sock"; return 0; fi; ` +
		`u=$(id -u 2>/dev/null); if [ -n "$u" ]; then ` +
		`for s in "/run/user/$u/gmux/default.sock" "${TMPDIR:+${TMPDIR%/}/gmux-$u/default.sock}" "/tmp/gmux-$u/default.sock"; do ` +
		`if [ -n "$s" ] && [ -S "$s" ]; then printf %s "$s"; return 0; fi; done; ` +
		`if [ -r /proc/net/unix ]; then ` +
		`for s in $(awk -v u="/gmux-$u/default.sock" '$4 == "00010000" && substr($0, length($0) - length(u) + 1) == u { print $NF }' /proc/net/unix 2>/dev/null); do ` +
		`if [ -S "$s" ]; then printf %s "$s"; return 0; fi; done; fi; fi; }; ` +
		`gs=$(gmuxsock); if [ -n "$gs" ] && [ -z "$GMUX_SOCKET" ]; then GMUX_SOCKET=$gs; export GMUX_SOCKET; fi; ` +
		`gmuxbin() { if command -v gmux >/dev/null 2>&1; then printf gmux; return 0; fi; ` +
		`if [ -n "$gs" ]; then b=$(sockbin "$gs") && { printf %s "$b"; return 0; }; fi; ` +
		`if [ -n "$HOME" ]; then for d in "$HOME/.local/bin" "$HOME/bin" "$HOME/go/bin"; do ` +
		`if [ -x "$d/gmux" ]; then printf %s "$d/gmux"; return 0; fi; done; fi; `

	// gmuxNamesFunc prints the sessions a user made in the gmux of the host. An older gmux has only its plain listing.
	gmuxNamesFunc = `names() { "$g" session list --names 2>/dev/null || "$g" session list 2>/dev/null | ` +
		`sed -n 's/^\(.*\): [0-9][0-9]* windows (created .*/\1/p'; }; `
	gmuxMark, tmuxMark = "g ", "t "

	// tmuxBinShell sets t to the tmux of the host: the program of the server. That server listens on the default
	// socket, else the tmux on the PATH, else nothing. Only a client of the server's own version is sure to speak
	// to it. Linux alone names the program of a socket, in /proc.
	tmuxBinShell = `tmuxbin() { u=$(id -u 2>/dev/null); d=${TMUX_TMPDIR:-/tmp}; ` +
		`if [ -n "$u" ]; then b=$(sockbin "${d%/}/tmux-$u/default") && { printf %s "$b"; return 0; }; fi; ` +
		`if command -v tmux >/dev/null 2>&1; then printf tmux; return 0; fi; ` +
		`if [ -n "$HOME" ]; then for d in "$HOME/.local/bin" "$HOME/bin"; do ` +
		`if [ -x "$d/tmux" ]; then printf %s "$d/tmux"; return 0; fi; done; fi; `
	// needTmux ends a line on a host with no tmux.
	needTmux = `if [ -z "$t" ]; then echo "the host has no tmux on its PATH" >&2; exit 127; fi; `
)

// gmuxBin makes the line that sets g to the gmux of the host, and exports GMUX_SOCKET with it.
func gmuxBin() string { return gmuxBinShell + inBinDirs("gmux") + `}; g=$(gmuxbin); ` }

// tmuxBin makes the line that sets t to the tmux of the host.
func tmuxBin() string { return tmuxBinShell + inBinDirs("tmux") + `}; t=$(tmuxbin); ` }

// sh is the argv that runs a shell line on a host.
func sh(line string) []string { return []string{"sh", "-c", line} }

// shQuote makes a word one word of a shell line.
func shQuote(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

// autoKeeper starts the keeper of a host. The gmux there keeps the programs, unless tmux there holds the session
// of an earlier keeper.
func autoKeeper(session string) []string {
	return sh(gmuxBin() + tmuxBin() + `if [ -n "$g" ]; then if [ -n "$t" ] && "$t" has-session -t =` + session +
		` 2>/dev/null; then :; else exec "$g" server control; fi; fi; ` + needTmux +
		`exec "$t" -u -C new-session -A -s ` + session + ` -n gmux "$t" wait-for gmux-anchor`)
}

// autoMirror attaches to a session of a host: the session of that name in its gmux, else the one in its tmux.
func autoMirror(target string) []string {
	return sh(gmuxBin() + gmuxNamesFunc + `if [ -n "$g" ] && names | grep -Fxq -- ` + shQuote(target) +
		`; then exec "$g" server control --attach ` + shQuote(target) + `; fi; ` + tmuxBin() + needTmux +
		`exec "$t" -u -C attach-session -t ` + shQuote("="+target))
}

// autoSessions prints the sessions of a host, a line each: those of its gmux after gmuxMark, those of its tmux
// after tmuxMark. A host with neither program fails. A tmux that fails ends the line with its status, and its
// own words stay on the standard error.
func autoSessions() []string {
	return sh(gmuxBin() + gmuxNamesFunc + tmuxBin() + "found=; " +
		`if [ -n "$g" ]; then found=1; names | sed "s/^/` + gmuxMark + `/"; fi; ` +
		`if [ -n "$t" ]; then found=1; if out=$("$t" list-sessions -F "#{session_name}"); then ` +
		`if [ -n "$out" ]; then printf "%s\n" "$out" | sed "s/^/` + tmuxMark + `/"; fi; else exit $?; fi; fi; ` +
		`test -n "$found" || { echo "the host has no gmux and no tmux on its PATH" >&2; exit 127; }`)
}

// autoProbe prints gmux on a host with a gmux, else the version of its tmux.
func autoProbe() []string {
	return sh(gmuxBin() + `if [ -n "$g" ]; then echo gmux; else ` + tmuxBin() + needTmux + `v=$("$t" -V) || exit $?; echo "tmux ${v#* }"; fi`)
}

// autoWindows prints the tag of each window of gmux's session in the tmux of a host. A host with no tmux has none.
func autoWindows(session string) []string {
	return sh(sockBin + tmuxBin() + `[ -n "$t" ] || exit 0; exec "$t" list-windows -t =` + session + ` -F "#{` + tagOption + `}"`)
}

// autoUnanchor runs kill in the tmux of a host when guard is true in the session target names. A host with no
// tmux has no session to take away.
func autoUnanchor(target, guard, kill string) []string {
	return sh(sockBin + tmuxBin() + `[ -n "$t" ] || exit 0; exec "$t" if-shell -F -t ` + shQuote(target+":") + " " + shQuote(guard) + " " + shQuote(kill))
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
