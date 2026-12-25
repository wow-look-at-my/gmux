#!/bin/sh
# Stands for xauth. The files beside it are its notes and what generate makes.
dir=$(dirname "$0")
echo "$@" >>"$dir/notes"
if [ "$3" = generate ]; then
	exec cp "$dir/made" "$2"
fi
[ "$2" = :5 ] && sleep 60
[ "$2" = :6 ] && exit 1
echo "box/unix:7  MIT-MAGIC-COOKIE-1  00ff"
echo second line
