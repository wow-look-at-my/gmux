#!/bin/sh
# Runs as root in a container of an Ubuntu release whose first process is systemd, with the systemd-oomd of that
# release. A gmux server and a program of its pane stand in a slice that oomd watches, beside a group of the kind a
# terminal has. Memory pressure stays high. oomd must end the group beside them, and never the server or its pane.
# Usage: oomd.sh boot             installs systemd and its oomd in a bare container, and becomes systemd
#        oomd.sh UID              runs the test, with a user of that number
#        oomd.sh gm ARGUMENT...   runs the gmux at /gmux as the user of the test
if [ "$1" = boot ]; then
	export DEBIAN_FRONTEND=noninteractive
	apt-get update -q >/dev/null && apt-get install -y -q systemd systemd-oomd dbus >/dev/null || exit 1
	exec /lib/systemd/systemd
fi
if [ "$1" = gm ]; then
	shift
	# The program is a portable executable, which a shell starts on every host.
	exec setpriv --reuid=tester --regid=tester --init-groups env HOME=/home/tester GMUX_TEST_AS_GMUX=1 GMUX_TEST_ROOT=none \
		GMUX_PRS=off GMUX_SHIELD=off GMUX_SOCKET=/home/tester/s.sock XDG_STATE_HOME=/home/tester/state \
		GMUX_CONFIG=/home/tester/hosts.json /bin/sh -c 'exec "$0" "$@"' /gmux "$@"
fi
uid=$1
G=/sys/fs/cgroup/gmuxoomd.slice
say() { echo "oomd-test: $*"; }
fail() {
	say "FAILED: $*"
	say "--- the journal of systemd-oomd"
	journalctl -u systemd-oomd --no-pager 2>&1 | tail -30
	say "--- the groups of the slice"
	find "$G" -maxdepth 2 -type d 2>&1
	cat "$G/memory.pressure" 2>&1
	say "--- the log of the server"
	cat /home/tester/server.log 2>&1 | tail -20
	exit 1
}

tries=0
until systemctl is-system-running 2>/dev/null | grep -Eq 'running|degraded|starting'; do
	tries=$((tries + 1))
	[ "$tries" -gt 120 ] && fail "systemd never came up: $(systemctl is-system-running 2>&1)"
	sleep 0.5
done
say "release: $(. /etc/os-release && echo "$PRETTY_NAME"), $(systemctl --version | head -n 1)"

# oomd acts on a group that is over its limit this long.
mkdir -p /etc/systemd/oomd.conf.d
printf '[OOM]\nDefaultMemoryPressureDurationSec=2s\n' >/etc/systemd/oomd.conf.d/gmux-test.conf
# The slice is one oomd watches for memory pressure, as Ubuntu has it watch the systemd of each user.
printf '[Slice]\nManagedOOMMemoryPressure=kill\nManagedOOMMemoryPressureLimit=1%%\nMemoryHigh=96M\n' >/etc/systemd/system/gmuxoomd.slice
systemctl daemon-reload
systemctl restart systemd-oomd || fail "systemd-oomd does not start"
systemctl start gmuxoomd.slice || fail "the slice does not start"
systemctl is-active --quiet systemd-oomd || fail "systemd-oomd is not active"
say "oomd: $(oomctl dump 2>&1 | grep -c "$G\|gmuxoomd.slice") lines of its dump name the slice"

id tester >/dev/null 2>&1 || useradd -m -u "$uid" tester || fail "no user"
gm() { sh "$0" gm "$@"; }
# into runs a command in a group: the shell enters the group, and the command takes its place.
into() {
	group=$1
	shift
	sh -c 'echo $$ >"$0/cgroup.procs" && exec "$@"' "$group" "$@"
}
# A program that takes memory again and again, so the slice stays over its limit.
hog='while :; do x=$(head -c 50000000 /dev/zero | tr "\000" a); done'
# beside starts the program in a new group of the slice with memory figures and no group inside it.
beside() {
	mkdir "$G/$1" || fail "no group $1"
	into "$G/$1" setpriv --reuid=tester --regid=tester --init-groups sh -c "$hog" &
}
# ended waits until oomd ended every process of a group, and says so in its journal.
ended() {
	tries=0
	until [ -z "$(cat "$G/$1/cgroup.procs")" ] && journalctl -u systemd-oomd --no-pager | grep -q "Killed /gmuxoomd.slice/$1 "; do
		tries=$((tries + 1))
		[ "$tries" -gt 180 ] && fail "oomd never ended the group $1"
		sleep 0.5
	done
	say "oomd ended the group $1: $(journalctl -u systemd-oomd --no-pager | grep "Killed /gmuxoomd.slice/$1 " | tail -n 1 | sed 's/.*Killed/Killed/')"
}
# alive fails unless the server answers and its pane runs on.
alive() {
	gm session list 2>&1 | grep -q '^build:' || fail "the server or its session is gone $1: $(gm session list 2>&1)"
	[ -n "$(cat "$G/scope/gmux-server/cgroup.procs")" ] || fail "the group of the server is empty $1"
	journalctl -u systemd-oomd --no-pager | grep -q "Killed /gmuxoomd.slice/scope" && fail "oomd ended a group of gmux $1"
	say "the server and its pane are alive $1"
}

echo +memory >"$G/cgroup.subtree_control" 2>/dev/null
# The scope of the server, as systemd gives one to a user: the user may make groups in it.
mkdir "$G/scope" && chown tester "$G/scope" "$G/scope/cgroup.procs" "$G/scope/cgroup.subtree_control" || fail "no scope"
into "$G/scope" sh "$0" gm server run --socket /home/tester/s.sock --no-stats >/home/tester/server.log 2>&1 &
tries=0
until gm session list >/dev/null 2>&1; do
	tries=$((tries + 1))
	[ "$tries" -gt 100 ] && fail "the server never answered"
	sleep 0.2
done
grep -q "which systemd-oomd does not pick" /home/tester/server.log || fail "the server does not say it is safe"
say "server: $(grep -o 'in the control group.*' /home/tester/server.log)"
gm session new -d -s build -- sh -c "$hog" || fail "no session"
[ -e "$G/scope/gmux-server/memory.current" ] && fail "the group of the server has memory figures"

beside first
ended first
alive "after oomd ended the first group"
# oomd waits a while after it ended a group. The pressure stays, and so does the server.
sleep 20
say "pressure of the slice: $(grep full "$G/memory.pressure")"
alive "after the wait of oomd"
beside second
ended second
alive "after oomd ended the second group"
say "PASSED"
