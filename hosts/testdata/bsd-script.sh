[ "$1" = -q ] && [ "$2" = /dev/null ] && [ "$3" = sh ] && [ "$4" = -c ] || {
	echo "script: illegal option"
	exit 1
}
case $(readlink /proc/$$/fd/0) in
pipe:*) ;;
*)
	echo "script: tcgetattr/ioctl: Operation not supported on socket"
	exit 1
	;;
esac
for d in /usr/bin /bin
do
	[ -x "$d/script" ] && SHELL=/bin/sh exec "$d/script" -qfec "$5" /dev/null
done
exit 1
