# A program on a host that keeps nothing. It runs on the terminal of the connection, and ends with it.
# The arguments are the directory, the count of variables, the variables, and the program, each as the client encoded it.

dec "$1"
d=$v
shift
n=$1
shift
i=0
while [ "$i" -lt "$n" ]
do
	dec "$1"
	export "$v"
	shift
	i=$((i + 1))
done
if [ -n "$d" ]
then
	cd "$d" 2>/dev/null
fi
j=$#
for a
do
	dec "$a"
	set -- "$@" "$v"
done
shift "$j"
if [ $# -eq 0 ]
then
	exec "${SHELL:-/bin/sh}" -l
fi
exec "$@"
