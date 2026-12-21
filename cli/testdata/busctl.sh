#!/bin/sh
# Stands for busctl. It reaches no systemd until the file "allowed" is beside it. Then it is the busctl of the machine.
if [ ! -e "$(dirname "$0")/allowed" ]; then
	echo "no systemd answers yet" >&2
	exit 1
fi
exec "$REAL_BUSCTL" "$@"
