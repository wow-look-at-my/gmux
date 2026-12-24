#!/bin/sh
# Plays an ssh that says nothing. $1 is the directory that counts starts, and
# $2 how many seconds it runs.
echo start >> "$1/starts"
sleep "$2"
exit 255
