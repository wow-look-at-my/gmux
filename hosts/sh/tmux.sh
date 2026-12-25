# Functions of a host whose tmux keeps the programs. The line that has this file defines tm: the tmux in hand.

# place prints the id of the session that holds the programs of the server $1. $2 says how the session is known.
# mark is the session this server marked as its own. tag is a session with a window of this server.
# keys is a session with the window of a program of $3. A tmux that fails gives the status 2.
# A server with no session says that it has no current target.
place() {
	po=$(tm list-windows -a -F "#{session_id} k#{@gmux_keeper} w#{@gmux}" 2>&1) || {
		case $po in
		*no?server?running*|*error?connecting?to*|*no?current?target*)
			return 1
			;;
		esac
		echo "tmux: $po" >&2
		return 2
	}
	# A client newer than its server says so and ends with no failure.
	case $po in
	*server?version?is?too?old*)
		echo "tmux: $po" >&2
		return 2
		;;
	esac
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
		# A program of this server may be there, so the line ends and the link tries
		# again.
		if [ -n "$tk" ]
		then
			exit 1
		fi
		return 1
	fi
	[ -n "$ts" ]
}

# apart runs a command in a scope of the user's systemd, on a host that can end it where it is.
# One such host ends the processes of a user who signs out. Another runs systemd-oomd.
# With systemd-oomd the command is in a group with no memory figures inside the scope.
# Only a user who lingers has a scope after the last sign-out. A host that gives none hears why.
# On any other host the command runs as it is.
apart() {
	ao=
	ak=
	au=$(id -un 2>/dev/null)
	if command -v systemd-run >/dev/null 2>&1
	then
		if systemctl is-active --quiet systemd-oomd 2>/dev/null
		then
			ao=1
		fi
		if loginctl show-session -p KillUserProcesses -p KillOnlyUsers -p KillExcludeUsers 2>/dev/null | awk -F= -v u=" $au " '$1 == "KillUserProcesses" { k = $2 } $1 == "KillOnlyUsers" { o = " " $2 " " } $1 == "KillExcludeUsers" { x = " " $2 " " } END { if (k == "yes" && index(x, u) == 0 && (o ~ /^ *$/ || index(o, u) > 0)) exit 0; exit 1 }'
		then
			ak=1
		fi
	fi
	if [ -z "$ao$ak" ]
	then
		"$@"
		return
	fi
	al=$(loginctl show-user "$au" -p Linger 2>/dev/null)
	if [ "${al#Linger=}" = yes ] && systemd-run --user --scope --quiet --collect true >/dev/null 2>&1
	then
		if [ -n "$ao" ]
		then
			systemd-run --user --scope --quiet --collect -p Delegate=yes -- sh -c 'm=$(awk "{ for (i = 7; i <= NF; i++) if (\$i == \"-\") { if (\$(i + 1) == \"cgroup2\") { print \$5; exit }; break } }" /proc/self/mountinfo); c=$m$(sed -n "s/^0:://p" /proc/self/cgroup); [ -n "$m" ] && mkdir "$c/gmux-server" 2>/dev/null && echo $$ >"$c/gmux-server/cgroup.procs" || exit 111; echo -memory >"$c/cgroup.subtree_control" 2>/dev/null; exec "$@"' sh "$@"
			ar=$?
			if [ $ar -ne 111 ]
			then
				return $ar
			fi
		fi
		if [ -n "$ak" ]
		then
			if [ -n "$ao" ]
			then
				echo "gmux: systemd-oomd can end the tmux of this host with all its programs. Its scope gives no group of its own" >&2
			fi
			systemd-run --user --scope --quiet --collect -- "$@"
			return
		fi
	fi
	if [ -n "$ao" ]
	then
		echo "gmux: systemd-oomd can end the tmux of this host with all its programs. Its user has no scope that lasts: see loginctl enable-linger" >&2
	fi
	if [ -n "$ak" ]
	then
		echo "gmux: this host ends the tmux of gmux with all its programs when its user signs out. Its user has no scope that lasts: see loginctl enable-linger" >&2
	fi
	"$@"
}

# fresh makes the session of the server $1 and sets ts to it. $2 starts its
# name. $3 is the tmux its anchor runs. The name has the server and this
# process in it, so it is no session of the user's.
fresh() {
	fn=$2-$1-$$
	# One command makes the session and marks it. A tmux.conf can end a session, or the server. That has no client. $4 is a command for a server that is this server's alone, with its own separator.
	ts=$(tmnew new-session -d -P -F "#{session_id}" -s "$fn" -n gmux "$3" wait-for gmux-anchor \; $4 set-option -t "$fn" destroy-unattached off \; set-option -t "$fn" @gmux_keeper "$1" \; set-option -w -t "$fn:" @gmux_internal 1) || exit $?
	case $ts in
	\$[0-9]*)
		;;
	*)
		echo "tmux: no session was made: $ts" >&2
		exit 1
		;;
	esac
}

# tags prints the tag of each window in the tmux in hand. A tmux with no server has none, and neither has one with no session.
tags() {
	to=$(tm list-windows -a -F "#{@gmux}" 2>&1) && {
		case $to in
		*server?version?is?too?old*)
			echo "tmux: $to" >&2
			return 1
			;;
		esac
		printf '%s\n' "$to"
		return 0
	}
	case $to in
	*no?server?running*|*error?connecting?to*|*no?current?target*)
		return 0
		;;
	esac
	echo "tmux: $to" >&2
	return 1
}
