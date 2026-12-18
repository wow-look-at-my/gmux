# Outlives the connection that started it. It runs the program under script and cuts the output into files with split.
# It keeps the newest files. Its last act writes the status of the program and the size of all its output.

cd "$GMUX_KEEP_D" || exit 1
echo $$ >holder
exec 3<>in
(
	while sleep 10
	do
		read bs <base || continue
		while [ -e "out.$(seg $((bs + 2)))" ]
		do
			rm -f "out.$(seg "$bs")"
			bs=$((bs + 1))
			echo "$bs" >base.new
			mv base.new base
		done
	done
) &
cl=$!
{
	if [ "$GMUX_KEEP_KIND" = linux ]
	then
		SHELL=/bin/sh sh -c 'echo $$ >spid; exec script -qfec "$GMUX_KEEP_T" /dev/null'
	else
		# This script must read a pipe. It does not start on a named pipe.
		{
			cat <&3 &
			echo $! >feed
			wait
		} | {
			sh -c 'echo $$ >spid; exec script -q /dev/null sh -c "$GMUX_KEEP_T"'
			r=$?
			until [ -s feed ]
			do
				sleep 1
			done
			read f <feed
			kill "$f" 2>/dev/null
			exit $r
		}
	fi <&3 2>&1
	echo $? >rc
} | split -b "$S" -a 4 - out.
kill "$cl" 2>/dev/null
rc=-1
read rc 2>/dev/null <rc
bs=0
read bs 2>/dev/null <base
[ -e "out.$(seg "$bs")" ] || bs=$((bs + 1))
n=$(cat out.* 2>/dev/null | wc -c)
echo "$rc $((bs * S + n))" >status.new
mv status.new status
if [ -e drop ]
then
	cd /
	rm -rf "$GMUX_KEEP_D"
fi
