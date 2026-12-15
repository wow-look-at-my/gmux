#!/bin/sh
# Plays ssh. The first argument is the status of "-O check": a value of
# zero is a control master that runs.
status=$1
dir=$2
life=$3
shift 3
for arg in "$@"; do
	if [ "$arg" = "-O" ]; then
		exit "$status"
	fi
done
echo start >> "$dir/starts"
sleep "$life"
exit 255
