#!/bin/sh
# Runs one script against a gmux server of its own.
set -u

# The staged binary is read-only, and a portable executable has to be able to
# prepare itself where it runs.
tmp=${TMPDIR:-/tmp}
work=$(mktemp -d "${tmp%/}/g.XXXXXX")
cp "$GO_TOOLCHAIN_DATS_BUILD_DIR/gmux" "$work/gmux"
chmod +x "$work/gmux"

export GMUX_SOCKET="$work/s.sock"
export GMUX_CONFIG="$work/hosts.json"
export XDG_STATE_HOME="$work/state"
export XDG_CACHE_HOME="$work/cache"
export SHELL=/bin/sh
export PS1='$ '
# The profile of a Mac gives a login shell a prompt with the name of the machine. A shell reads this file after it.
export ENV="$work/env"
echo "PS1='\$ '" >"$ENV"
# No test asks GitHub anything: fakegh turns the question on, with a gh of its own.
export GMUX_PRS=off
# No test asks root for anything.
export GMUX_SHIELD=off
unset GMUX

gmux() { "$work/gmux" "$@"; }

# shows waits until the active pane of a session holds a text, then prints the pane.
shows() {
	tries=0
	until gmux pane capture -t "$1" | grep -q -- "$2"; do
		tries=$((tries + 1))
		if [ "$tries" -gt 100 ]; then
			echo "the pane of $1 never showed $2" >&2
			gmux pane capture -t "$1" >&2
			return 1
		fi
		sleep 0.1
	done
	gmux pane capture -t "$1"
}

# seen waits until the output of a command holds a text. A wait with no limit hangs the whole suite and names no test.
seen() {
	text=$1
	shift
	tries=0
	until "$@" | grep -q -- "$text"; do
		tries=$((tries + 1))
		if [ "$tries" -gt 100 ]; then
			echo "$* never showed $text" >&2
			"$@" >&2
			return 1
		fi
		sleep 0.1
	done
}

# stamp prints one setting of the release a build wrote into the binary. It prints nothing for a build with no release.
stamp() { grep -a -o "$(printf 'build\t%s=[0-9a-f]*' "$1")" "$work/gmux" | head -n 1 | cut -d= -f2; }

# listed waits until the host list holds a text, then prints the list.
listed() {
	tries=0
	until gmux host list | grep -q -- "$1"; do
		tries=$((tries + 1))
		if [ "$tries" -gt 100 ]; then
			echo "the host list never showed $1" >&2
			gmux host list >&2
			return 1
		fi
		sleep 0.1
	done
	gmux host list
}

# serverpid prints the process of the gmux server on a socket, for a test that ends it as a killer does.
serverpid() { ps -eo pid=,args= | awk -v s="$1" '$NF == s && / server run --socket / { print $1 }'; }

# gmuxhost registers a host that keeps its programs with a gmux server of its own on this machine.
gmuxhost() { gmux host add "$1" --local --gmux --tmux "$work/gmux -S $work/$1.sock" >/dev/null; }

# farhost registers a host with no word about what runs there. The gmux and the tmux on the PATH become ones with
# servers of their own, as another machine has.
farhost() {
	real=$(command -v tmux) || return
	mkdir -p "$work/bin"
	printf '#!/bin/sh\nexec "%s" -S "%s" "$@"\n' "$work/gmux" "$work/$1.sock" >"$work/bin/gmux"
	printf '#!/bin/sh\nexec "%s" -S "%s" "$@"\n' "$real" "$work/$1.tmux" >"$work/bin/tmux"
	chmod +x "$work/bin/gmux" "$work/bin/tmux"
	PATH="$work/bin:$PATH"
	export PATH
	gmux host add "$1" --local >/dev/null
}

# barehost registers a host with no word about what runs there, on a machine whose gmux and tmux do not start.
# With a second argument, its script does not start either.
barehost() {
	mkdir -p "$work/bin" "$work/home"
	for program in gmux tmux ${2:+script}; do
		printf '#!/bin/sh\necho "%s: no loader on this host" >&2\nexit 121\n' "$program" >"$work/bin/$program"
		chmod +x "$work/bin/$program"
	done
	# gmux also looks for both in directories that the PATH leaves out, and this machine can have a tmux there. The
	# sh of the host gets each line with none of those directories in it.
	cat >"$work/bin/sh" <<-'END'
		#!/bin/sh
		[ "${1-}" = -c ] || exec /bin/sh "$@"
		line=$(printf '%s\n' "$2" | LC_ALL=C sed "s|'/[^' ]*/bin'|'/nowhere'|g")
		shift 2
		exec /bin/sh -c "$line" "$@"
	END
	chmod +x "$work/bin/sh"
	PATH="$work/bin:$PATH"
	HOME="$work/home"
	TMPDIR="$work"
	export PATH HOME TMPDIR
	# The host is this machine, and it must not find the gmux of this test by the socket of this test's server.
	sock=$GMUX_SOCKET
	unset GMUX_SOCKET
	gmux() { "$work/gmux" -S "$sock" "$@"; }
	gmux host add "$1" --local >/dev/null
}

# fakegh puts a gh on the PATH that answers every question with the answer the Go tests read. It makes $work/app a
# checkout of a branch of the first repository in that answer. No git runs, and nothing leaves this machine.
fakegh() {
	mkdir -p "$work/bin" "$work/app/.git"
	printf '#!/bin/sh\ncat "%s"\n' "$(pwd)/prs/testdata/reply.json" >"$work/bin/gh"
	chmod +x "$work/bin/gh"
	printf 'ref: refs/heads/feat\n' >"$work/app/.git/HEAD"
	printf '[remote "origin"]\n\turl = git@github.com:acme/app.git\n' >"$work/app/.git/config"
	PATH="$work/bin:$PATH"
	export PATH
	unset GMUX_PRS
}

# tmuxhost registers a host reached through a tmux server of its own on this machine.
tmuxhost() { gmux host add "$1" --local --tmux "tmux -S $work/$1.tmux" >/dev/null; }

# sessions prints the sessions of the tmux server of a tmuxhost, sorted on one
# line.
sessions() {
	tmux -S "$work/$1.tmux" list-sessions -F "#{?#{@gmux_keeper},$2,#{session_name}}" | grep . | sort | tr "\n" " "
}

eval "$1"
status=$?
# A failed script says what each server of its own wrote to its log.
if [ "$status" -ne 0 ]; then
	for log in "$work"/*.log; do
		[ -f "$log" ] && sed "s|^|$(basename "$log"): |" "$log" >&2
	done
fi
for sock in "$work"/*.sock; do
	[ -S "$sock" ] && "$work/gmux" -S "$sock" server kill >/dev/null 2>&1
done
for sock in "$work"/*.tmux; do
	[ -S "$sock" ] && tmux -S "$sock" kill-server >/dev/null 2>&1
done
rm -rf "$work"
exit "$status"
