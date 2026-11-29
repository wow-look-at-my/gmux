#!/bin/sh
# prompt.sh asks for a password on its terminal, the way ssh does. $1 is the directory that counts starts.
echo start >> "$1/starts"
printf 'Password: ' > /dev/tty
read -r answer < /dev/tty
if [ "$answer" = secret ]; then
	echo ready
	exec cat
fi
echo 'Permission denied (publickey,password).' >&2
exit 255
