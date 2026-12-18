# Runs inside the terminal that script made. It sizes the terminal, says where it is, and becomes the program.

# A pane that closed before the program started left this.
[ -e "$GMUX_KEEP_D/drop" ] && exit 0
stty sane 2>/dev/null
stty $GMUX_KEEP_SIZE 2>/dev/null
tty >"$GMUX_KEEP_D/tty"
echo $$ >"$GMUX_KEEP_D/pid"
umask "$GMUX_KEEP_UMASK"
SHELL=$GMUX_KEEP_SHELL
export SHELL
if [ -n "$GMUX_KEEP_DIR" ]
then
	cd "$GMUX_KEEP_DIR" 2>/dev/null || cd
else
	cd
fi
i=1
set --
while [ "$i" -le "$GMUX_KEEP_N" ]
do
	eval "v=\$GMUX_KEEP_A$i"
	set -- "$@" "$v"
	unset "GMUX_KEEP_A$i"
	i=$((i + 1))
done
unset GMUX_KEEP_N GMUX_KEEP_D GMUX_KEEP_KIND GMUX_KEEP_SIZE GMUX_KEEP_SHELL GMUX_KEEP_T GMUX_KEEP_DIR GMUX_KEEP_UMASK
exec 3<&-
if [ $# -eq 0 ]
then
	exec "$SHELL" -l
fi
exec "$@"
