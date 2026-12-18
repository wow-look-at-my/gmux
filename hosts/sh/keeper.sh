# The keeper of a host with no gmux and no tmux. $1 is the server that asks.
# It says what the host can do.

keptdir "$1"
# The kind is linux or bsd, or raw and why the host keeps no program.
kind=$(scriptkind)
printf '%%gmux-bare 1 %s\n' "${kind:-raw}"

front() {
	p=
	read p 2>/dev/null <"$1/pid"
	[ -n "$p" ] || return 0
	if [ -r "/proc/$p/stat" ]
	then
		IFS= read -r s <"/proc/$p/stat" || return 0
		s=${s##*) }
		set -- $s
		g=$6
		n=
		read -r n 2>/dev/null <"/proc/$g/comm"
		c=$(cd "/proc/$g/cwd" 2>/dev/null && pwd -P)
	else
		g=$(ps -o tpgid= -p "$p" 2>/dev/null)
		g=${g##* }
		n=$(ps -o comm= -p "$g" 2>/dev/null)
		c=
	fi
	j=1
	[ "$g" = "$p" ] && j=0
	printf '%s\t%s\t%s' "$j" "$n" "$c"
}

set -f
while IFS= read -r l
do
	set -- $l
	case $1 in
	list)
		set +f
		for d in "$b"/*/
		do
			set -f
			[ -d "$d" ] || continue
			k=${d%/}
			k=${k##*/}
			case $k in
			*.new)
				# A start that ended before it was done left this.
				if [ -e "$d/holder" ]
				then
					holds "$d" || rm -rf "$d"
				fi
				continue
				;;
			*.*) continue ;;
			esac
			if [ -e "$d/status" ]
			then
				read st <"$d/status"
				echo "$k exit $st"
				continue
			fi
			hp=
			read hp 2>/dev/null <"$d/holder"
			if [ -n "$hp" ] && kill -0 "$hp" 2>/dev/null
			then
				printf '%s run %s\n' "$k" "$(front "$d")"
			else
				echo "$k dead"
			fi
		done
		set -f
		echo .
		;;
	size)
		t=
		read t 2>/dev/null <"$b/$2/tty"
		[ -n "$t" ] && stty rows "$4" cols "$3" 2>/dev/null <"$t"
		;;
	kill)
		d=$b/$2
		if [ -e "$d/status" ]
		then
			rm -rf "$d"
		elif [ -d "$d" ]
		then
			: >"$d/drop"
			p=
			read p 2>/dev/null <"$d/spid"
			[ -n "$p" ] && kill "$p" 2>/dev/null
			# Only a holder takes its directory away. One that is gone left it here.
			holds "$d" || rm -rf "$d"
		fi
		;;
	esac
done
