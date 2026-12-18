# Functions of a host with no gmux and no tmux. Each line of such a host has this file first.

# S is how many bytes of the output of a program one file holds.
S=8388608

# keptdir sets b to the directory of the programs that the server $1 keeps.
keptdir() {
	u=$(id -u) || exit 1
	top=${TMPDIR:-/tmp}
	top=${top%/}/gmux-$u
	b=$top/kept/$1
}

# holds reports a directory whose program runs, or left its status for the server to read.
holds() {
	[ -e "$1/status" ] && return 0
	hp=
	read hp 2>/dev/null <"$1/holder"
	[ -n "$hp" ] && kill -0 "$hp" 2>/dev/null
}

# seg prints the suffix that split gives the file of an index.
seg() {
	i=$1
	s=
	for k in 1 2 3 4
	do
		set -- a b c d e f g h i j k l m n o p q r s t u v w x y z
		shift $((i % 26))
		s=$1$s
		i=$((i / 26))
	done
	printf %s "$s"
}

# dec sets v to the bytes of a word that the client encoded.
dec() {
	v=$(printf "${1#x}x")
	v=${v%x}
}

# scriptkind prints linux for a script that takes a command after -c, and bsd for one that takes it after the file.
# On a host that cannot keep a program it prints raw and the reason, and fails.
scriptkind() {
	for c in script mkfifo split tail stty cat wc
	do
		command -v $c >/dev/null 2>&1 || {
			printf 'raw the host has no %s' "$c"
			return 1
		}
	done
	# The input of the test is a pipe, as the input of a kept program is. A Mac refuses /dev/null there.
	# What the command prints is the proof. A script can run its command and still end with a status of its own.
	e=$(: | script -qfec 'echo gmux-ok' /dev/null 2>&1)
	case $e in
	*gmux-ok*)
		printf linux
		return 0
		;;
	esac
	e=$(: | script -q /dev/null echo gmux-ok 2>&1)
	r=$?
	case $e in
	*gmux-ok*)
		printf bsd
		return 0
		;;
	esac
	set -f
	set -- $e
	printf 'raw its script does not start, with status %s: %s' "$r" "$*"
	return 1
}
