# Functions of a host whose tmux keeps the programs. The line that has this file defines tm: the tmux in hand.

# place prints the id of the session that holds the programs of the server $1. $2 says how the session is known.
# mark is the session this server marked as its own. tag is a session with a window of this server.
# keys is a session with the window of a program of $3. A tmux that fails gives the status 2.
place() {
	po=$(tm list-windows -a -F "#{session_id} k#{@gmux_keeper} w#{@gmux}" 2>&1) || {
		case $po in
		*no?server?running*|*error?connecting?to*)
			return 1
			;;
		esac
		echo "tmux: $po" >&2
		return 2
	}
	printf '%s\n' "$po" | awk -v o="$1" -v r="$2" -v k=" $3 " 'r == "mark" && $2 == "k" o { print $1; exit } r == "tag" && index($3, "w" o "/") == 1 { print $1; exit } r == "keys" && index($3, "w" o "/") == 1 && index(k, " " substr($3, length(o) + 3) " ") > 0 { print $1; exit }'
}

# spot looks for that session on the socket $1. It sets tl to the socket, tb
# to its tmux and ts to the session.
spot() {
	tl=$1
	tb=$(srvbin "$tl") || tb=$t
	[ -n "$tb" ] || return 1
	ts=$(place "$2" "$3" "$4")
	if [ $? -eq 2 ]
	then
		if [ -n "$tk" ]
		then
			exit 1
		fi
		t=
		return 1
	fi
	[ -n "$ts" ]
}

# fresh makes the session of the server $1 and sets ts to it. $2 starts its name. $3 is the tmux its anchor runs.
# The name has the server and this process in it, so it is no session of the user's. The marks say whose it is.
fresh() {
	ts=$(tm new-session -d -P -F "#{session_id}" -s "$2-$1-$$" -n gmux "$3" wait-for gmux-anchor) || exit $?
	tm set-option -t "$ts" @gmux_keeper "$1" || exit $?
	tm set-option -w -t "$ts:" @gmux_internal 1 || exit $?
}

# tags prints the tag of each window in the tmux in hand. A tmux with no server has none.
tags() {
	to=$(tm list-windows -a -F "#{@gmux}" 2>&1) && {
		printf '%s\n' "$to"
		return 0
	}
	case $to in
	*no?server?running*|*error?connecting?to*)
		return 0
		;;
	esac
	echo "tmux: $to" >&2
	return 1
}
