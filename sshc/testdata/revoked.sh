#!/bin/sh
# revoked.sh is a KnownHostsCommand that revokes the key of the file $2 for the name 127.0.0.1 with no port.
if [ "$1" = 127.0.0.1 ]; then
	echo "@revoked 127.0.0.1 $(cat "$2")"
fi
