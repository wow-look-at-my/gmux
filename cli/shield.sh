#!/bin/sh
# Root runs this through sudo for a user. It makes the out-of-memory killer never take one process of that user.
# Usage: gmux-shield PID
pid=$1
case $pid in
'' | *[!0-9]*)
	echo "gmux-shield: name one process by its number" >&2
	exit 2
	;;
esac
# sudo says who asked. Root that runs this itself may name any process.
asker=${SUDO_UID:-0}
owner=$(stat -c %u "/proc/$pid") || exit 3
if [ "$asker" != 0 ] && [ "$owner" != "$asker" ]; then
	echo "gmux-shield: process $pid is not yours" >&2
	exit 3
fi
echo -1000 >"/proc/$pid/oom_score_adj"
