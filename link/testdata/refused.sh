#!/bin/sh
# refused.sh fails the way ssh does when the host refuses the connection. $1 is the directory that counts starts.
echo start >> "$1/starts"
echo 'ssh: connect to host box port 22: Connection refused' >&2
exit 255
