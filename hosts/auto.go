// auto.go holds a host that says for itself what keeps its programs: a gmux when it has one, else tmux. One shell
// line on the host picks, on the same connection that then speaks control mode.

package hosts

import (
	"github.com/wow-look-at-my/go-containers/set"
	"strconv"
	"strings"
)

// auto reports a host whose user named neither a gmux nor a tmux command for it.
func (h Host) auto() bool { return !h.Gmux && len(h.Tmux) == 0 }

// binDirs are the directories a line searches for a program that the PATH of a non-interactive ssh session leaves out.
var binDirs = []string{"/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin"}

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
		`" ]; then ` + program + `runs "$d/` + program + `" && return 0; fi; done; `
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
		// A program that a loader runs has the loader as its executable.
		`if [ -n "$p" ]; then e=$(tr '\000' '\n' <"/proc/$p/cmdline" 2>/dev/null | sed -n 1p); ` +
		`case "$e" in /*) if [ -f "$e" ] && [ -x "$e" ]; then printf %s "$e"; return 0; fi ;; esac; ` +
		`e=$(readlink "/proc/$p/exe" 2>/dev/null); ` +
		`if [ -n "$e" ] && [ -x "$e" ]; then printf %s "$e"; return 0; fi; ` +
		// A program whose file is gone still runs from its process.
		`if [ -x "/proc/$p/exe" ]; then printf %s "/proc/$p/exe"; return 0; fi; fi; fi; fi; return 1; }; `

	// keeperSocket names the tmux socket of gmux's own session. The default socket stays the user's.
	keeperSocket = "gmux"

	// tmuxFunc is the shell function tmuxbin short of its closing brace: tmuxBin and keeperBin add the search of
	// binDirs and close it. It prints the tmux of the socket it is given. This covers the program of the server on
	// that socket, else the tmux on the PATH, else the one in a user bin directory. Only a client of the server's
	// own version is sure to speak to it. Linux alone names the program of a socket, in /proc.
	// A tmux that is there and does not start is no tmux of the host: the line goes on to the next one.
	tmuxFunc = `tmuxruns() { if "$1" -V >/dev/null 2>&1 </dev/null; then printf %s "$1"; return 0; fi; ` +
		`echo "tmux: $1 does not start" >&2; return 1; }; ` +
		`tmuxbin() { u=$(id -u 2>/dev/null); d=${TMUX_TMPDIR:-/tmp}; ` +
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
		`if command -v tmux >/dev/null 2>&1; then tmuxruns tmux && return 0; fi; ` +
		`if [ -n "$HOME" ]; then for d in "$HOME/.local/bin" "$HOME/bin"; do ` +
		`if [ -x "$d/tmux" ]; then tmuxruns "$d/tmux" && return 0; fi; done; fi; `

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
		// A gmux that is there and does not start is no gmux of the host. The console of the link says why.
		`gmuxruns() { if e=$("$1" --help 2>&1 >/dev/null </dev/null); then printf %s "$1"; return 0; fi; ` +
		`echo "gmux: $1 does not start: $e" >&2; return 1; }; ` +
		`gmuxbin() { if command -v gmux >/dev/null 2>&1; then gmuxruns gmux && return 0; fi; ` +
		`if [ -n "$gs" ]; then b=$(sockbin "$gs") && gmuxruns "$b" && return 0; fi; ` +
		`if [ -n "$HOME" ]; then for d in "$HOME/.local/bin" "$HOME/bin" "$HOME/go/bin"; do ` +
		`if [ -x "$d/gmux" ]; then gmuxruns "$d/gmux" && return 0; fi; done; fi; `

	// gmuxNamesFunc prints the sessions a user made in the gmux of the host. An older gmux has only its plain listing.
	gmuxNamesFunc = `names() { "$g" session list --names 2>/dev/null || "$g" session list 2>/dev/null | ` +
		`sed -n 's/^\(.*\): [0-9][0-9]* windows (created .*/\1/p'; }; `
	gmuxMark, tmuxMark = "g ", "t "

	// needTmux ends a line on a host with no tmux. w says what the line found before it looked for one.
	needTmux = `if [ -z "$t" ]; then echo "${w:+$w, and }no tmux was found on the host" >&2; exit 127; fi; `
)

// sh is the argv that runs a shell line on a host.
func sh(line string) []string { return []string{"sh", "-c", line} }

// shQuote makes a word one word of a shell line.
func shQuote(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

// gmuxBin makes the line that sets g to the gmux of the host, and exports GMUX_SOCKET with it.
func gmuxBin() string { return gmuxBinShell + inBinDirs("gmux") + `}; g=$(gmuxbin); ` }

// tmuxBin makes the line that sets t to the tmux of the user's sessions on the host.
func tmuxBin() string { return tmuxFunc + inBinDirs("tmux") + `}; t=$(tmuxbin default); ` }

// autoKeeper starts the keeper of a host. The gmux there keeps the programs, unless tmux there holds the session
// of an earlier keeper.
// A host with neither keeps the programs with script, and a host with no script keeps none. A host that still
// keeps a program with script stays with it. The first argument of the line names the server.
// skip is how many of them the line passes by: the gmux, then the tmux too. The client counts up when one of them
// started and did not come up.
func autoKeeper(session, owner string, skip int) []string {
	tmux := `exec "$t" -L "$L" -u -C new-session -A -s ` + session + ` -n gmux "$t" wait-for gmux-anchor`
	// A tmux that holds the session of an earlier keeper is tried on every connection: its programs are there.
	return append(sh(shLib+gmuxBin()+keeperBin(session)+
		`if [ -n "$t" ] && "$t" -L "$L" has-session -t =`+session+` 2>/dev/null; then `+tmux+`; fi; `+
		`case "$2" in 1) g= ;; 2) g=; t= ;; esac; `+keptAny+
		`if [ -z "$kp" ]; then if [ -n "$g" ]; then exec "$g" server control; fi; if [ -n "$t" ]; then `+tmux+`; fi; fi; `+
		oneLine(keeperSh)), "gmux", owner, strconv.Itoa(min(skip, len(keeperKinds))))
}

// keptAny sets kp on a host that keeps a program of the server with script.
const keptAny = `keptdir "$1"; kp=; for d in "$b"/*/; do if [ -d "$d" ]; then k=${d%/}; k=${k##*/}; case $k in *.*) ;; *) ` +
	`if holds "$d"; then kp=1; else rm -rf "$d"; fi ;; esac; fi; done; `

// keeperBin sets L to the socket of gmux's session on a host, and t to the
// tmux of that socket. The session is on a socket of its own, so the tmux a
// user runs in a pane meets no server of gmux.
func keeperBin(session string) string {
	return tmuxBin() + `if [ -n "$t" ] && "$t" has-session -t =` + session +
		// A socket with no server names no tmux. The tmux of the user's sessions then stays.
		` 2>/dev/null; then L=default; else L=` + keeperSocket + `; k=$(tmuxbin "$L"); if [ -n "$k" ]; then t=$k; fi; fi; `
}

// autoCarrier attaches to the gmux of a host for the sessions this server shows of it, and keeps nothing there. It
// starts nothing: a host with no gmux, or whose gmux lists no session, fails, and each mirror takes its own way.
func autoCarrier() []string {
	return sh(gmuxBin() + gmuxNamesFunc + `if [ -n "$g" ] && [ -n "$(names)" ]; then exec "$g" server control; fi; ` +
		`if [ -n "$g" ]; then echo "the gmux of the host lists no session" >&2; ` +
		`else echo "no gmux was found on the host" >&2; fi; exit 127`)
}

// autoMirror attaches to a session of a host: the session of that name in its gmux, else the one its tmux holds.
// A host with a gmux that neither holds the session asks its gmux, which says why it shows none. tmux answers
// only for a host with no gmux.
func autoMirror(target string) []string {
	attach := `exec "$g" server control --attach ` + shQuote(target) + `; `
	return sh(gmuxBin() + gmuxNamesFunc + tmuxBin() +
		`if [ -n "$g" ]; then if names | grep -Fxq -- ` + shQuote(target) + `; then ` + attach + `fi; ` +
		`if [ -n "$t" ] && "$t" has-session -t ` + shQuote("="+target) + ` 2>/dev/null; then :; else ` + attach + `fi; fi; ` +
		`w="no gmux was found on the host"; ` + needTmux +
		`exec "$t" -u -C attach-session -t ` + shQuote("="+target))
}

// autoSessions prints the sessions of a host, a line each: those of its gmux after gmuxMark, those of its tmux
// after tmuxMark. A host with neither program fails. A tmux that fails ends the line with its status, and its
// own words stay on the standard error.
func autoSessions() []string {
	return sh(gmuxBin() + gmuxNamesFunc + tmuxBin() + "found=; " +
		`if [ -n "$g" ]; then found=1; names | sed "s/^/` + gmuxMark + `/"; fi; ` +
		`if [ -n "$t" ]; then found=1; if out=$("$t" list-sessions -F "#{session_name}"); then ` +
		`if [ -n "$out" ]; then printf "%s\n" "$out" | sed "s/^/` + tmuxMark + `/"; fi; else exit $?; fi; fi`)
}

// probedShell is what autoProbe prints on a host with no gmux and no tmux.
const probedShell = "shell"

// autoProbe prints gmux on a host with a gmux, else the version of the tmux that keeps gmux's session, else
// probedShell.
func autoProbe(session string) []string {
	return sh(gmuxBin() + `if [ -n "$g" ]; then echo gmux; else ` + keeperBin(session) +
		`if [ -n "$t" ]; then v=$("$t" -V) || exit $?; echo "tmux ${v#* }"; else echo ` + probedShell + `; fi; fi`)
}

// autoWindows prints the tag of each window of gmux's session in the tmux of a host. Then one for each program
// the host keeps with script. A tmux that fails ends the line with its status. The first argument of the line
// names the server.
func autoWindows(session, owner string) []string {
	return append(sh(shLib+keeperBin(session)+
		`r=0; if [ -n "$t" ]; then "$t" -L "$L" list-windows -t =`+session+` -F "#{`+tagOption+`}" || r=$?; fi; `+
		`keptdir "$1"; for d in "$b"/*/; do if [ -d "$d" ]; then k=${d%/}; k=${k##*/}; `+
		`case $k in *.*) ;; *) echo "$1/$k" ;; esac; fi; done; exit $r`), "gmux", owner)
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
