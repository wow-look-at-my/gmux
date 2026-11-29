#!/bin/sh
# missing.sh fails the way a shell does when the remote command is not installed.
echo 'sh: 1: tmux: not found' >&2
exit 127
