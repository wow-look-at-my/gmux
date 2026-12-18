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
# It fails on a host that cannot keep a program.
scriptkind() {
	for c in script mkfifo split tail stty cat wc
	do
		command -v $c >/dev/null 2>&1 || return 1
	done
	if script -qfec true /dev/null >/dev/null 2>&1 </dev/null
	then
		printf linux
		return 0
	fi
	if script -q /dev/null true >/dev/null 2>&1 </dev/null
	then
		printf bsd
		return 0
	fi
	return 1
}
