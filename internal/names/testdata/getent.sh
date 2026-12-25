#!/bin/sh
# It plays the getent of a machine that knows pi.local from mDNS.
[ "$2" = pi.local ] || exit 2
echo "$1" >>"$(dirname "$0")/asked"
echo '192.0.2.9 STREAM pi.local'
echo '192.0.2.9 DGRAM'
echo '::ffff:192.0.2.9 STREAM'
echo '2001:db8::9 STREAM'
