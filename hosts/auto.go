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
		// Its line ends in the path the program gave, which can go through a link.
		`n=$(awk -v s=" $s" -v g=" $1" '$4 == "00010000" && (substr($0, length($0) - length(s) + 1) == s || substr($0, length($0) - length(g) + 1) == g) { print $7; exit }' /proc/net/unix 2>/dev/null); ` +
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

	// keeperPrefix starts the name of the tmux socket of this server's own session: the owner follows.
	keeperPrefix = "gmux-"
	// sharedSocket is the socket where gmux before this kept the sessions of every server.
	sharedSocket = "gmux"
	// keeperMark is the session option that names the server a keeper session belongs to.
	keeperMark, innerMark = "@gmux_keeper", "@gmux_internal"
	// anchorWait is what an anchor window runs. A window that runs it is an anchor, tagged or not.
	anchorWait = "wait-for gmux-anchor"

	// tmuxFunc holds the shell functions srvbin and tmuxbin, the second short of its closing brace: tmuxBin adds
	// the search of binDirs and closes it. srvbin prints the program of the tmux server that listens on a socket.
	// Linux alone names it, in /proc. tmuxbin prints that program, else the tmux on the PATH, else the one in a
	// user bin directory. Only a client of the server's own version is sure to speak to it.
	// A tmux that is there and does not start is no tmux of the host: the line goes on to the next one.
	tmuxFunc = `tmuxruns() { if "$1" -V >/dev/null 2>&1 </dev/null; then printf %s "$1"; return 0; fi; ` +
		`echo "tmux: $1 does not start" >&2; return 1; }; ` +
		`srvbin() { u=$(id -u 2>/dev/null); d=${TMUX_TMPDIR:-/tmp}; ` +
		`d=$(cd "$d" 2>/dev/null && pwd -P) || d=${TMUX_TMPDIR:-/tmp}; s=${d%/}/tmux-$u/$1; ` +
		`if [ -n "$u" ] && [ -S "$s" ] && [ -r /proc/net/unix ]; then ` +
		// Its line ends in the path the program gave, which can go through a link.
		`n=$(awk -v s=" $s" -v g=" $1" '$4 == "00010000" && (substr($0, length($0) - length(s) + 1) == s || substr($0, length($0) - length(g) + 1) == g) { print $7; exit }' /proc/net/unix 2>/dev/null); ` +
		`if [ -n "$n" ]; then set -- /proc/self/fd; for p in /proc/[0-9]*; do if [ -O "$p" ]; then set -- "$@" "$p/fd"; fi; done; ` +
		`p=$(ls -l "$@" 2>/dev/null | awk -v n="socket:[$n]" '/^\/proc\/.*:$/ { split($0, a, "/"); p = a[3] } ` +
		`$NF == n && p ~ /^[0-9]+$/ { print p; exit }'); ` +
		`if [ -n "$p" ]; then e=$(readlink "/proc/$p/exe" 2>/dev/null); ` +
		`if [ -n "$e" ] && [ -x "$e" ]; then printf %s "$e"; return 0; fi; ` +
		// A program whose file is gone still runs from its process.
		`if [ -x "/proc/$p/exe" ]; then printf %s "/proc/$p/exe"; return 0; fi; fi; fi; fi; return 1; }; ` +
		`tmuxbin() { srvbin "$1" && return 0; ` +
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
		// gmuxver prints the release of a gmux, as a number. A build that is no release has none.
		`gmuxver() { gr=$("$1" version 2>/dev/null </dev/null) || return 1; gr=${gr#gmux version }; gr=${gr%% *}; ` +
		`[ "$gr" -ge 0 ] 2>/dev/null || return 1; printf %s "$gr"; }; ` +
		// The gmux of the host is the newest of those it has: on the PATH, of the running server, in a bin directory.
		`gmuxbin() { set --; for c in "$(command -v gmux 2>/dev/null)" "$(sockbin "$gs")" ` +
		`"${HOME:+$HOME/.local/bin/gmux}" "${HOME:+$HOME/bin/gmux}" "${HOME:+$HOME/go/bin/gmux}" `

	gmuxMark, tmuxMark = "g ", "t "
	// gmuxHere is the line that says the host has a gmux. It comes before anything the tmux of the host is asked.
	gmuxHere = "G"

	// needTmux ends a line on a host with no tmux. w says what the line found before it looked for one.
	needTmux = `if [ -z "$t" ]; then echo "${w:+$w, and }no tmux was found on the host" >&2; exit 127; fi; `
)

// UnlessFlag is the flag of `gmux session list --names` that names a server. That server then lists nothing.
const UnlessFlag = "unless-server"

// gmuxNamesFunc prints the sessions a user made in the gmux of the host. The server id lists none of its own. A
// gmux with no such flag lists them all, and an older one has only its plain listing. A line of that listing which
// ends in @HOST is a mirror, and is no session of the host.
func gmuxNamesFunc(id string) string {
	first := ""
	if id != "" {
		first = `"$g" session list --names --` + UnlessFlag + ` ` + shQuote(id) + ` 2>/dev/null || `
	}
	return `names() { ` + first + `"$g" session list --names 2>/dev/null || "$g" session list 2>/dev/null | ` +
		`sed -n -e '/ @[^ ]*$/d' -e 's/^\(.*\): [0-9][0-9]* windows (created .*/\1/p'; }; `
}

// sh is the argv that runs a shell line on a host.
func sh(line string) []string { return []string{"sh", "-c", line} }

// shQuote makes a word one word of a shell line.
func shQuote(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

// gmuxBin makes the line that sets g to the gmux of the host, and exports GMUX_SOCKET with it.
func gmuxBin() string {
	var dirs strings.Builder
	for _, dir := range binDirs {
		dirs.WriteString(shQuote(dir+"/gmux") + " ")
	}
	// One gmux needs no release to be the newest. Of several, the one with the highest release is.
	return gmuxBinShell + dirs.String() + `; do case " $* " in *" $c "*) ;; *) ` +
		`if [ -n "$c" ] && [ -x "$c" ]; then set -- "$@" "$c"; fi ;; esac; done; ` +
		`if [ $# -eq 0 ]; then return 1; fi; if [ $# -eq 1 ]; then gmuxruns "$1"; return; fi; ` +
		`gb=; gv=-1; for c in "$@"; do if gmuxruns "$c" >/dev/null; then v=$(gmuxver "$c") || v=0; ` +
		`if [ "$v" -gt "$gv" ]; then gb=$c; gv=$v; fi; fi; done; if [ -n "$gb" ]; then printf %s "$gb"; else return 1; fi; }; g=$(gmuxbin); `
}

// tmuxBin makes the line that sets t to the tmux of the user's sessions on the host.
func tmuxBin() string { return tmuxFunc + inBinDirs("tmux") + `}; t=$(tmuxbin default); ` }

// autoKeeper starts the keeper of a host. The gmux there keeps the programs, unless tmux there holds the session
// of an earlier keeper.
// A host with neither keeps the programs with script, and a host with no script keeps none. A host that still
// keeps a program with script stays with it. The first argument of the line names the server.
// skip is how many of them the line passes by: the gmux, then the tmux too. The client counts up when one of them
// started and did not come up.
// inGmux says that the programs of this server are in the gmux of the host. Its tmux is then not asked for them.
func autoKeeper(session, owner string, skip int, keys []string, alone, inGmux bool) []string {
	attach := `exec "$tb" -L "$tl" -u -C attach-session -t "$ts"`
	// The session of this server has no client but its keeper. One that a lost connection left behind goes.
	mine := `exec "$tb" -L "$tl" -u -C attach-session` + detach(alone) + ` -t "$ts"`
	first := ""
	if inGmux {
		first = `if [ -n "$g" ]; then exec "$g" server control; fi; `
	}
	// A tmux that holds programs of this server is tried on every connection: its programs are there. The socket
	// of this server comes first, then the one every server shared, then the user's for a program a pane holds.
	return append(sh(shLib+gmuxBin()+first+tmuxBin()+autoTm+tmuxSh+
		`if spot "$own" "$1" mark; then `+mine+`; fi; `+
		// The user's server is asked only for a program a pane holds. A server that fails holds none to look for.
		`if spot `+sharedSocket+` "$1" tag || { [ -n "$3" ] && spot default "$1" keys "$3"; }; then `+attach+`; fi; `+
		`case "$2" in 1) g= ;; 2) g=; t= ;; esac; `+keptAny+
		`if [ -z "$kp" ]; then if [ -n "$g" ]; then exec "$g" server control; fi; if [ -n "$t" ]; then `+
		// A new session is on a socket of this server alone, so no session of the user's ever holds its anchor.
		`tl=$own; tb=$(srvbin "$tl") || tb=$t; fresh "$1" `+session+` "$tb" "set-option -s exit-unattached off ;"; `+attach+`; fi; fi; `+
		oneLine(keeperSh)), "gmux", owner, strconv.Itoa(min(skip, len(keeperKinds))), strings.Join(keys, " "))
}

// detach is the flag that makes a keeper the client of its session. Names of
// one machine share the session of this server there.
func detach(alone bool) string {
	if alone {
		return " -d"
	}
	return ""
}

// tmuxSh is the functions of sh/tmux.sh, as part of a line.
var tmuxSh = oneLine(tmuxShFile) + "; "

// autoTm defines tm for a host that picks its tmux: the tmux tb on the socket tl. own is the socket of this server.
const autoTm = `tm() { "$tb" -L "$tl" "$@"; }; tmnew() { apart "$tb" -L "$tl" "$@"; }; own=` + keeperPrefix + `$1; tk=$3; `

// tmuxKeeper starts the keeper of a host whose user named the tmux command. That tmux holds the session.
func tmuxKeeper(tmux []string, session, owner string, keys []string, alone bool) []string {
	words := make([]string, len(tmux))
	for i, word := range tmux {
		words[i] = shQuote(word)
	}
	argv := strings.Join(words, " ")
	stop := `if [ $? -eq 2 ]; then exit 1; fi; `
	return append(sh(`tm() { `+argv+` "$@"; }; tmnew() { apart `+argv+` "$@"; }; `+tmuxSh+
		// The session with the mark of this server has no client but its keeper. One a lost connection left goes.
		`ts=$(place "$1" mark); `+stop+`if [ -n "$ts" ]; then exec `+argv+` -u -C attach-session`+detach(alone)+` -t "$ts"; fi; `+
		// A session with no mark is found only for a program a pane holds, as on a host that picks its tmux.
		`ts=$(place "$1" keys "$2"); `+stop+
		// This tmux can be the user's own, so its server keeps the options of the user's tmux.conf.
		`if [ -z "$ts" ]; then fresh "$1" `+session+` `+words[0]+`; if [ "$(tm show-options -s -v exit-unattached 2>/dev/null)" = off ]; then :; else `+
		`echo "tmux: its server ends as soon as it has no client (exit-unattached in the tmux.conf). gmux can keep no program in such a server" >&2; `+
		`exit 1; fi; fi; exec `+argv+` -u -C attach-session -t "$ts"`),
		"gmux", owner, strings.Join(keys, " "))
}

// keptAny sets kp on a host that keeps a program of the server with script.
const keptAny = `keptdir "$1"; kp=; for d in "$b"/*/; do if [ -d "$d" ]; then k=${d%/}; k=${k##*/}; case $k in *.*) ;; *) ` +
	`if holds "$d"; then kp=1; else rm -rf "$d"; fi ;; esac; fi; done; `

// autoCarrier attaches to the gmux of a host for the sessions this server shows of it, and keeps nothing there. It
// starts nothing: a host with no gmux, or whose gmux lists no session, fails, and each mirror takes its own way.
func autoCarrier(id string) []string {
	return sh(gmuxBin() + gmuxNamesFunc(id) + `if [ -n "$g" ] && [ -n "$(names)" ]; then exec "$g" server control; fi; ` +
		`if [ -n "$g" ]; then echo "the gmux of the host lists no session" >&2; ` +
		`else echo "no gmux was found on the host" >&2; fi; exit 127`)
}

// autoMirror attaches to a session of a host: the session of that name in its gmux, else the one its tmux holds.
// A host with a gmux that neither holds the session asks its gmux, which says why it shows none. tmux answers
// only for a host with no gmux.
func autoMirror(id, target string) []string {
	attach := `exec "$g" server control --attach ` + shQuote(target) + `; `
	return sh(gmuxBin() + gmuxNamesFunc(id) + tmuxBin() +
		`if [ -n "$g" ]; then if names | grep -Fxq -- ` + shQuote(target) + `; then ` + attach + `fi; ` +
		`if [ -n "$t" ] && "$t" has-session -t ` + shQuote("="+target) + ` 2>/dev/null; then :; else ` + attach + `fi; fi; ` +
		`w="no gmux was found on the host"; ` + needTmux +
		`exec "$t" -u -C attach-session -t ` + shQuote("="+target))
}

// autoSessions prints the sessions of a host, a line each: those of its gmux after gmuxMark, then gmuxHere, then
// those of its tmux after tmuxMark. A tmux that fails ends the line with its status, and its own words stay on the
// standard error.
func autoSessions(id string) []string {
	return sh(gmuxBin() + gmuxNamesFunc(id) +
		`if [ -n "$g" ]; then names | sed "s/^/` + gmuxMark + `/"; echo ` + gmuxHere + `; fi; ` +
		tmuxBin() + `if [ -n "$t" ]; then if out=$("$t" -u display-message -p "` + serverLine + `" \; list-windows -a -F "` + listFormat + `"); then ` +
		`if [ -n "$out" ]; then printf "%s\n" "$out" | sed "s/^/` + tmuxMark + `/"; fi; else exit $?; fi; fi`)
}

const innerFormat = "#{?#{" + innerMark + "},1,#{m:*" + anchorWait + ",#{pane_start_command}}}"

// listFormat is a line for each window of a tmux.
const listFormat = "#{?#{" + keeperMark + "},k,-} " + innerFormat + " w#{" + tagOption + "} #{session_name}"

// probedShell is what autoProbe prints on a host with no gmux and no tmux.
const probedShell = "shell"

// autoProbe prints gmux on a host with a gmux, else the version of its tmux, else probedShell.
func autoProbe() []string {
	return sh(gmuxBin() + `if [ -n "$g" ]; then echo gmux; else ` + tmuxBin() +
		`if [ -n "$t" ]; then v=$("$t" -V) || exit $?; echo "tmux ${v#* }"; else echo ` + probedShell + `; fi; fi`)
}

// autoWindows prints gmuxHere on a host with a gmux. Then comes the tag of each window on the sockets of gmux in the
// tmux of the host. One for each program the host keeps with script. A tmux that fails ends the line with a status.
// The first argument of the line names the server.
func autoWindows(owner string) []string {
	return append(sh(shLib+gmuxBin()+`if [ -n "$g" ]; then echo `+gmuxHere+`; fi; `+tmuxBin()+autoTm+tmuxSh+
		`r=0; for tl in "$own" `+sharedSocket+`; do tb=$(srvbin "$tl") || tb=$t; if [ -n "$tb" ]; then tags || r=1; fi; done; `+
		`keptdir "$1"; for d in "$b"/*/; do if [ -d "$d" ]; then k=${d%/}; k=${k##*/}; `+
		`case $k in *.*) ;; *) echo "$1/$k" ;; esac; fi; done; exit $r`), "gmux", owner)
}

// autoUnanchor runs kill in the tmux of this server's socket when guard is true in the session target names. A
// host with no tmux has no session to take away. The first argument of the line names the server.
func autoUnanchor(owner, target, guard, kill string) []string {
	return append(sh(tmuxBin()+autoTm+`tl=$own; tb=$(srvbin "$tl") || tb=$t; [ -n "$tb" ] || exit 0; `+
		`exec "$tb" -L "$tl" if-shell -F -t `+shQuote(target+":")+" "+shQuote(guard)+" "+shQuote(kill)), "gmux", owner)
}

// autoNames reads what autoSessions printed. A name the gmux and the tmux of a host both have is listed once.
// held reports the tag of a window a pane of this server shows.
func autoNames(out string, held func(tag string) bool) []string {
	var names, windows []string
	seen := set.New[string]()
	add := func(name string) {
		if name != "" && !seen.Contains(name) {
			seen.Add(name)
			names = append(names, name)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if name, ok := strings.CutPrefix(line, gmuxMark); ok {
			add(name)
		} else if window, ok := strings.CutPrefix(line, tmuxMark); ok {
			windows = append(windows, window)
		}
	}
	for _, name := range tmuxNames(windows, held) {
		add(name)
	}
	return names
}

// tmuxNames is the sessions of the user's in a listing of the windows of a tmux, a line of listFormat each. A
// session is the user's when it holds a window to show. One that is not gmux's own, and that no pane of this
// server shows already. A session a keeper marked is gmux's own, whatever its name.
func tmuxNames(windows []string, held func(tag string) bool) []string {
	var names []string
	seen := set.New[string]()
	for _, line := range windows {
		fields := strings.SplitN(line, " ", 4)
		if len(fields) != 4 || fields[0] != "-" || fields[1] == "1" || fields[3] == "" {
			continue
		}
		if tag := strings.TrimPrefix(fields[2], "w"); tag != "" && held != nil && held(tag) {
			continue
		}
		if !seen.Contains(fields[3]) {
			seen.Add(fields[3])
			names = append(names, fields[3])
		}
	}
	return names
}
