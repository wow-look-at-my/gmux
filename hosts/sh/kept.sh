# One connection to a kept program. $1 is the server that asks. H is the holder, and T is what runs in the terminal.

keptdir "$1"
# Only the user reads what a program wrote. The program gets the mask of the user again.
GMUX_KEEP_UMASK=$(umask)
umask 077

say() {
	printf '%%gmux-shell 1 %s\n' "$*"
}

attach() {
	if [ -z "$new" ]
	then
		t=
		read t 2>/dev/null <"$D/tty"
		[ -n "$t" ] && stty rows "$rows" cols "$cols" 2>/dev/null <"$t"
	fi
	bs=0
	read bs 2>/dev/null <"$D/base"
	[ -e "$D/out.$(seg "$bs")" ] || bs=$((bs + 1))
	st=
	[ -e "$D/status" ] && read st <"$D/status"
	li=$bs
	while [ -e "$D/out.$(seg $((li + 1)))" ]
	do
		li=$((li + 1))
	done
	ls=$(wc -c 2>/dev/null <"$D/out.$(seg "$li")") || ls=0
	total=$((li * S + ls))
	[ "$off" -lt $((bs * S)) ] && off=$((bs * S))
	[ "$off" -gt "$total" ] && off=$total
	ip=
	if [ -n "$st" ]
	then
		say exit "${st%% *}" "$off" "${st##* }"
	else
		say run "$off" "$total"
		cat <&3 >"$D/in" &
		ip=$!
	fi
	si=$((off / S))
	so=$((off % S))
	while :
	do
		f=$D/out.$(seg "$si")
		nx=$D/out.$(seg $((si + 1)))
		over=$st
		[ -e "$D/status" ] && over=1
		if [ -e "$f" ]
		then
			:
		else
			# The host took the file away, or split has not made it yet.
			bs=0
			read bs 2>/dev/null <"$D/base"
			# A reader that fell behind ends here. The client comes again with its offset and hears what is gone.
			[ "$si" -lt "$bs" ] && break
			[ -n "$over" ] && break
			[ -n "$ip" ] && kill -0 "$ip" 2>/dev/null || break
			sleep 1
			continue
		fi
		if [ -e "$nx" ]
		then
			tail -c +$((so + 1)) "$f"
			si=$((si + 1))
			so=0
			continue
		fi
		if [ -n "$over" ]
		then
			tail -c +$((so + 1)) "$f"
			break
		fi
		tail -c +$((so + 1)) -f "$f" &
		tp=$!
		while kill -0 "$ip" 2>/dev/null && kill -0 "$tp" 2>/dev/null
		do
			[ -e "$nx" ] && break
			[ -e "$D/status" ] && break
			sleep 1
		done
		kill "$tp" 2>/dev/null
		break
	done
	[ -n "$ip" ] && kill "$ip" 2>/dev/null
}

IFS= read -r hdr || exit 1
set -f
set -- $hdr
verb=$1
key=$2
off=$3
cols=$4
rows=$5
shift 5
D=$b/$key
new=
exec 3<&0
if [ -d "$D" ]
then
	attach
	exit 0
fi
case $verb in
start) ;;
*)
	say gone
	exit 0
	;;
esac
kind=$(scriptkind) || {
	say fail the host has no script command that keeps a program
	exit 0
}
rm -rf "$D.new"
mkdir -p "$top" "$b" && [ -O "$top" ] && [ -O "$b" ] && mkdir "$D.new" && mkfifo "$D.new/in" || {
	say fail the host cannot make the directory "$D"
	exit 0
}
: >"$D.new/out.aaaa"
echo 0 >"$D.new/base"
echo $$ >"$D.new/holder"
mv "$D.new" "$D" || {
	say fail the host cannot make the directory "$D"
	exit 0
}
dec "$1"
GMUX_KEEP_DIR=$v
shift
n=$1
shift
i=0
while [ "$i" -lt "$n" ]
do
	dec "$1"
	export "$v"
	shift
	i=$((i + 1))
done
i=0
for a
do
	i=$((i + 1))
	dec "$a"
	export "GMUX_KEEP_A$i=$v"
done
GMUX_KEEP_N=$i
GMUX_KEEP_D=$D
GMUX_KEEP_KIND=$kind
GMUX_KEEP_SIZE="rows $rows cols $cols"
GMUX_KEEP_SHELL=${SHELL:-/bin/sh}
GMUX_KEEP_T=$T
export GMUX_KEEP_N GMUX_KEEP_D GMUX_KEEP_KIND GMUX_KEEP_SIZE GMUX_KEEP_SHELL GMUX_KEEP_T GMUX_KEEP_DIR GMUX_KEEP_UMASK
new=1
# sshd keeps a connection open while its first process runs, and that process is the holder's parent.
# So the reader ends that process when it is done, and the client sees the end of the output.
(
	attach
	kill $$ 2>/dev/null
) &
exec >/dev/null 2>&1 </dev/null 3<&-
if command -v setsid >/dev/null 2>&1
then
	setsid sh -c "$H"
elif command -v perl >/dev/null 2>&1
then
	perl -MPOSIX -e 'setsid; exec @ARGV' sh -c "$H"
else
	sh -c "$H"
fi
