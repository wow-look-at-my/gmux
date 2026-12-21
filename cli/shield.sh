#!/bin/sh
# Root runs this through sudo for a user, with the processes of that user to shield.
# gmux reads this line to learn what the helper can do.
does=2
if [ $# -eq 0 ]; then
	echo "gmux-shield: name a process by its number" >&2
	exit 2
fi
for pid in "$@"; do
	case $pid in
	'' | *[!0-9]*)
		echo "gmux-shield: name each process by its number" >&2
		exit 2
		;;
	esac
done
# sudo says who asked. Root that runs this itself may name any process.
asker=${SUDO_UID:-0}
first=$1
owner=$(stat -c %u "/proc/$first") || exit 3
if [ "$asker" != 0 ] && [ "$owner" != "$asker" ]; then
	echo "gmux-shield: process $first is not yours" >&2
	exit 3
fi
status=0
# The out-of-memory killer of the kernel never takes a process with this score.
echo -1000 >"/proc/$first/oom_score_adj" || status=4
# No unit of systemd holds a process in the root control group, and systemd-oomd picks none there. A machine that
# keeps the older hierarchies shows that group one directory down.
root=
for dir in /sys/fs/cgroup /sys/fs/cgroup/unified; do
	if [ -z "$root" ] && [ -f "$dir/cgroup.procs" ]; then
		root=$dir
	fi
done
if [ -z "$root" ]; then
	exit $status
fi
for pid in "$@"; do
	# A program a pane started can end meanwhile, and one it runs as another user is not the asker's to move.
	owner=$(stat -c %u "/proc/$pid" 2>/dev/null) || continue
	if [ "$asker" != 0 ] && [ "$owner" != "$asker" ]; then
		continue
	fi
	if ! echo "$pid" >"$root/cgroup.procs" && [ "$pid" = "$first" ]; then
		echo "gmux-shield: process $first stays in its control group" >&2
		status=5
	fi
done
exit $status
