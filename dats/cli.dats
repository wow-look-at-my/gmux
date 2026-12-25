# Command-line tests of the gmux binary. go-toolchain runs every *.dats under dats/ after the build, and
# $GO_TOOLCHAIN_DATS_BUILD_DIR holds a copy of the binary. Each test runs its script through dats/with-socket.sh,
# which gives it a server of its own. The sandbox has no terminal, so the pointer tests make one: a pane of an
# outer session. The Go tests hand a client a pseudo-terminal for the rest of what a terminal sees.

sandbox:
	network: false

tests:
	- desc: help lists the command groups and the version command
	  cmd: dats/with-socket.sh 'gmux --help'
	  exit: 0
	  outputs:
		stdout:
			- "  session "
			- "  server "
			- "  pane "
			- "  host "
			- "  version "
		"!stdout":
			- "new-session"
			- "attach-session"
			- "list-sessions"
			- "kill-session"
			- "kill-server"
			- "send-keys"
			- "capture-pane"
			- "rename-session"

	- desc: each group lists its commands, and the server group hides the one a client starts the server with
	  cmd: dats/with-socket.sh 'gmux session --help && gmux server --help && gmux pane --help'
	  exit: 0
	  outputs:
		stdout:
			- "  new "
			- "  attach "
			- "  rename "
			- "  kill "
			- "  list "
			- "  send "
			- "  capture "
			- "  float "
			- "  move "
			- "  share "
			- "  state "
		"!stdout":
			- "  run "

	- desc: a word that names no command of a group is an error
	  cmd: dats/with-socket.sh 'gmux session dance'
	  exit: 1
	  outputs:
		stderr:
			- 'unknown command "dance" for "gmux session"'

	- desc: a name the commands had before the groups is no command
	  cmd: dats/with-socket.sh 'gmux list-sessions'
	  exit: 1
	  outputs:
		stderr:
			- 'unknown command "list-sessions" for "gmux"'

	# A release build stamps the binary. A build outside CI does not, and its binary has no version to print.
	- desc: version prints the release and the commit the build stamped, and a build with no release says so
	  cmd: dats/with-socket.sh 'want="1 gmux: this binary was not built for a release, so it has no version"; [ -n "$(stamp release)" ] && want="0 gmux version $(stamp release) ($(stamp release.revision))"; out=$(gmux version 2>&1); got="$? $out"; echo "got:  $got"; echo "want: $want"; [ "$got" = "$want" ]'
	  exit: 0

	- desc: listing with no server says none is running
	  cmd: dats/with-socket.sh 'gmux session list'
	  exit: 1
	  outputs:
		stderr:
			- "no server is running"

	- desc: a detached session starts the server and shows in the listing
	  cmd: dats/with-socket.sh 'gmux session new -d -s work && gmux session list'
	  exit: 0
	  outputs:
		stdout:
			- "work: 1 windows (created "
		"!stdout":
			- "(attached)"

	- desc: a session with no name takes the name of its directory, and a second one a number after it
	  cmd: dats/with-socket.sh 'mkdir "$work/site" && cd "$work/site" && gmux session new -d && gmux session new -d && cd / && gmux session new -d && gmux session list'
	  exit: 0
	  outputs:
		stdout:
			- "site: 1 windows (created "
			- "site-2: 1 windows (created "
			- "main: 1 windows (created "
		"!stdout":
			- "(attached)"

	- desc: keys sent to a session reach its shell, and the pane can be read back
	  cmd: dats/with-socket.sh 'gmux session new -d -s t && gmux pane send -t t "echo dats-\$((40+2))" Enter && shows t dats-42'
	  exit: 0
	  outputs:
		stdout:
			- "dats-42"

	- desc: server upgrade replaces the server with the gmux that asks, and a session keeps its program, its screen and its pane
	  cmd: dats/with-socket.sh 'gmux session new -d -s t && gmux pane send -t t "kept=across; echo before-\$kept" Enter && shows t before-across >/dev/null && gmux server upgrade | cut -c1-15 && gmux session list | cut -d: -f1 && shows t before-across >/dev/null && echo "screen kept" && gmux pane send -t t "echo after-\$kept pane=\$GMUX_PANE" Enter && shows t "^after-across pane=1" | grep -c "^after-across pane=1"'
	  exit: 0
	  outputs:
		stdout:
			- "the server runs\nt\nscreen kept\n1\n"

	- desc: server upgrade refuses a program that does not start, and the server runs on
	  cmd: dats/with-socket.sh 'gmux session new -d -s t && gmux server upgrade --to /nonexistent/gmux; echo "exit $?"; gmux session list | cut -d: -f1'
	  exit: 0
	  outputs:
		stdout:
			- "exit 1\nt\n"
		stderr:
			- "does not start"

	- desc: a pane's program sees a terminal and the multiplexer's variables, with the TERM the user set
	  cmd: dats/with-socket.sh 'GMUX_TERM=vt100; export GMUX_TERM; gmux session new -d -s t && gmux pane send -t t "test -t 0 && echo term=\$TERM pane=\$GMUX_PANE entries=:\$TERMINFO:" Enter && shows t pane=1'
	  exit: 0
	  outputs:
		stdout:
			- "term=vt100 pane=1 entries=::"

	- desc: a pane's TERM is the entry every host has, and a program on this machine reads gmux's capabilities under it
	  cmd: dats/with-socket.sh 'gmux session new -d -s t && gmux pane send -t t "echo term=\$TERM shapes=\$(infocmp -x | grep -c Smulx=) entries=\${TERMINFO#\$XDG_CACHE_HOME}" Enter && shows t entries=/'
	  exit: 0
	  outputs:
		stdout:
			- "term=xterm-256color shapes=1 entries=/gmux/terminfo"

	- desc: a program whose terminal type is named anew still finds the entries of the host
	  cmd: dats/with-socket.sh 'gmux session new -d -s t && gmux pane send -t t "TERM=vt100 infocmp -1 | grep -c ^vt100 | sed s/^/found=/" Enter && shows t found=1'
	  exit: 0
	  outputs:
		stdout:
			- "found=1"

	- desc: a host whose tic refuses the entry keeps its own, and the server's log says why
	  cmd: dats/with-socket.sh 'mkdir "$work/bin" && printf "#!/bin/sh\necho refused >&2\nexit 1\n" > "$work/bin/tic" && chmod +x "$work/bin/tic" && PATH="$work/bin:$PATH" && gmux session new -d -s t && gmux pane send -t t "echo term=\$TERM entries=:\$TERMINFO:" Enter && shows t term=x && cat "$GMUX_SOCKET.log"'
	  exit: 0
	  outputs:
		stdout:
			- "term=xterm-256color entries=::"
			- "panes read the xterm-256color entry of this host as it is, because gmux could not add to it: tic: exit status 1: refused"

	- desc: a program on another host gets the TERM every host has and no directory of this machine
	  cmd: dats/with-socket.sh 'tmuxhost box && gmux session new -d -s t --host box && gmux pane send -t t "echo term=\$TERM entries=:\$TERMINFO: colour=\$COLORTERM" Enter && shows t colour=t'
	  exit: 0
	  outputs:
		stdout:
			- "term=xterm-256color entries=:: colour=truecolor"

	- desc: the ghostty group prints the key bindings that drive gmux from Ghostty
	  cmd: dats/with-socket.sh 'gmux ghostty config'
	  exit: 0
	  outputs:
		stdout:
			- "keybind = super+t=csi:116;9u"
			- "keybind = shift+super+d=csi:100;10u"
			- "keybind = ctrl+super+equal=csi:61;13u"

	- desc: a session runs the command it is given, and ends with it
	  cmd: dats/with-socket.sh 'gmux session new -d -s once -- /bin/sh -c "sleep 0.3" && gmux session list && sleep 1; gmux session list'
	  exit: 1
	  outputs:
		stdout:
			- "once: 1 windows"
		stderr:
			- "no server is running"

	- desc: a second session cannot take a name in use
	  cmd: dats/with-socket.sh 'gmux session new -d -s same && gmux session new -d -s same'
	  exit: 1
	  outputs:
		stderr:
			- 'a session named "same" already exists'

	- desc: a session is renamed and then ended by its new name
	  cmd: dats/with-socket.sh 'gmux session new -d -s old && gmux session new -d -s keep && gmux session rename -t old new && gmux session list && gmux session kill -t new && echo after && gmux session list'
	  exit: 0
	  outputs:
		stdout:
			- "new: 1 windows"
			- "after\nkeep: 1 windows"

	- desc: a target that names no session is an error
	  cmd: dats/with-socket.sh 'gmux session new -d -s real && gmux pane capture -t ghost'
	  exit: 1
	  outputs:
		stderr:
			- 'no session named "ghost"'

	- desc: a status is said about the pane of a session, read back, and taken off again
	  cmd: dats/with-socket.sh 'gmux session new -d -s work -- cat && echo "first $(gmux pane state -t work)" && gmux pane state -t work waiting --note review && echo "then $(gmux pane state -t work)" && gmux pane state -t work working --hold && echo "next $(gmux pane state -t work)" && gmux pane state -t work idle && echo "last $(gmux pane state -t work)"'
	  exit: 0
	  outputs:
		stdout:
			- "first idle"
			- "then waiting"
			- "next working"
			- "last idle"

	- desc: the program of a pane says its own status with no flag, by the variables of its pane
	  cmd: dats/with-socket.sh 'gmux session new -d -s other -- cat && gmux session new -d -s work -- sh -c "\"$work/gmux\" pane state asking --note \"Run make?\"; echo said-it; exec cat" && shows work said-it >/dev/null && echo "work $(gmux pane state -t work)" && echo "other $(gmux pane state -t other)" && echo "by id $(gmux pane state -t %2)"'
	  exit: 0
	  outputs:
		stdout:
			- "work asking"
			- "other idle"
			- "by id asking"

	- desc: a program says its status through its terminal, with the program status protocol
	  cmd: dats/with-socket.sh 'gmux session new -d -s work -- sh -c "printf \"\\033]7501;state=blocked:kind=permission\\007\"; echo said-it; exec cat" && shows work said-it >/dev/null && echo "work $(gmux pane state -t work)"'
	  exit: 0
	  outputs:
		stdout:
			- "work asking"

	- desc: a status nobody knows is an error, and so is a pane that is gone
	  cmd: dats/with-socket.sh 'gmux session new -d -s work -- cat && gmux pane state -t work sleeping; gmux pane state -t %99 waiting'
	  exit: 1
	  outputs:
		stderr:
			- '"sleeping" is no status'
			- "no pane %99"

	- desc: server kill ends the server
	  cmd: dats/with-socket.sh 'gmux session new -d && gmux server kill && gmux session list'
	  exit: 1
	  outputs:
		stderr:
			- "no server is running"

	# The next tests run the binary on a real terminal: a pane of an outer session. The pointer reports are typed
	# into that pane the way a terminal sends them, and the pane's text is what the inner gmux drew.
	- desc: a click on the bar's new-window button adds a window
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene click_adds_window'
	  exit: 0
	  outputs:
		stdout:
			- " 1:sh ×  2:sh ×  3:sh × "
			- "MEM "

	- desc: a pane alone has no row of tabs, the key adds a tab, the cell after the tabs adds one, a click on a tab shows it, and its close cell closes it
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene pane_tabs'
	  exit: 0
	  outputs:
		stdout:
			- "row of tabs: 0\ntabs: 3\nthe first tab shows: 1\ntabs: 2\nrow of tabs: 0"

	- desc: a tab let go on the right of its pane takes that half as a pane of its own, and neither pane has a row of tabs
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene tab_drags_to_a_side'
	  exit: 0
	  outputs:
		stdout:
			- "panes side by side: 38×21\nrows of tabs: 0"

	- desc: the group row is the first row of the screen, the window row the second, and the information row the last
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene bars_at_both_ends'
	  exit: 0
	  outputs:
		stdout:
			- "top: 1\nwindows: 1\nbottom: 1"

	- desc: the close cell of a tab closes that tab's window, and each tab has one
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene tab_closes_its_window'
	  exit: 0
	  outputs:
		stdout:
			- "close cells: 3\nclose cells: 2\nthe tab beside it stays: 1"

	- desc: the cell at the right end of the group row detaches, and the session keeps running
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene detach_cell_leaves_the_session'
	  exit: 0
	  outputs:
		stdout:
			- "1\ndemo: 1 windows (created "

	- desc: the menu of the group row splits the window under a program that takes the pointer
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene menu_splits_under_a_program_with_the_pointer'
	  exit: 0
	  outputs:
		stdout:
			- "pane menu: 0\nsplit: 38×21"

	- desc: a cell of the window row shows its tooltip after the pointer rests on it, and a move takes it away
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene tooltip_after_a_rest'
	  exit: 0
	  outputs:
		stdout:
			- "at once: 0\nafter a rest: 1\nafter a move: gone"

	- desc: a right click on a tab opens its menu, and a click on a tab shows its window
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene tab_menu_and_switch'
	  exit: 0
	  outputs:
		stdout:
			- "1\n1"

	- desc: the menu of the group row splits and closes panes and opens the help, and the zoom cell zooms
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene window_buttons'
	  exit: 0
	  outputs:
		stdout:
			- "zoom cell with one pane: 0\nright 38×21\nbelow 38×10\nzoomed 78×21\nclosed 38×21\n1"

	- desc: the wheel over the tabs turns through the windows
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene wheel_turns_windows'
	  exit: 0
	  outputs:
		stdout:
			- "1\n1"

	- desc: the middle button on a tab closes its window
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene middle_click_closes_window'
	  exit: 0
	  outputs:
		stdout:
			- " 1:sh × "
		"!stdout":
			- "2:sh"

	- desc: a tab dragged over another moves its window there
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene drag_moves_window'
	  exit: 0
	  outputs:
		stdout:
			- " 1:sleep ×  2:sh × "

	- desc: a right click in the window opens a menu as wide as its longest line
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene pane_menu_fits'
	  exit: 0
	  outputs:
		stdout:
			- "╭ pane ──────────────────╮\n│ Even out panes         │"

	- desc: a line of a menu with a submenu shows a mark, and the pointer on it opens the submenu beside it
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene menu_opens_a_submenu_under_the_pointer'
	  exit: 0
	  outputs:
		stdout:
			- "│ Window             > │\n│ Pane               > │\n│ Keyboard shortcuts   │\nopen before the pointer: 0\n│ Pane               > ││ Split right            │"

	- desc: a menu that a key opens is in the middle of the screen, not at a cell nothing points at
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene key_menu_opens_in_the_middle'
	  exit: 0
	  outputs:
		stdout:
			- "free cells: 26 left, 25 right\nfree rows: 7 over, 7 under"

	- desc: a narrower pane cuts a long line, and a wider one joins it again
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene reflow_on_resize'
	  exit: 0
	  outputs:
		stdout:
			- "cut: 1 then 1\nwhole: 1"

	- desc: a pane with history to scroll back to shows a scrollbar
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene scrollbar_shows'
	  exit: 0
	  outputs:
		stdout:
			- "before 0\nafter: a thumb at the right edge"

	- desc: a click on the clock shows the date, and a click on the directory copies it
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene info_row_clicks'
	  exit: 0
	  outputs:
		stdout:
			- "1\n1"

	- desc: a click on a reading of the host opens a box of graphs, and the pane under it keeps the keys
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene stats_box'
	  exit: 0
	  outputs:
		stdout:
			- "before: 0\nbox rows: 4\nkeys: the pane\nstill open: 1\nclosed"

	- desc: a reading of the host keeps its cells while samples arrive
	  cmd: dats/with-socket.sh '. dats/pointer.sh && scene readings_hold_still'
	  exit: 0
	  outputs:
		stdout:
			- "fixed cells: 1\nmoved: 0"

	- desc: attaching without a terminal is refused
	  cmd: dats/with-socket.sh 'gmux session new -d -s t && gmux session attach -t t </dev/null'
	  exit: 1
	  outputs:
		stderr:
			- "attaching needs a terminal"

	- desc: an attach from inside a session is refused
	  cmd: dats/with-socket.sh 'gmux session new -d -s t && GMUX=inside gmux session attach -t t'
	  exit: 1
	  outputs:
		stderr:
			- "already inside a gmux session"

	- desc: a host is named, listed and forgotten with no server running
	  cmd: dats/with-socket.sh 'gmux host add web --dest admin@web.example && gmux host add box -- docker exec -i box && echo list && gmux host list && gmux host remove web && echo after && gmux host list'
	  exit: 0
	  outputs:
		stdout:
			- "web · ssh admin@web.example · not connected\nbox · docker exec -i box · not connected\nlist\nweb · ssh admin@web.example · not connected\nbox · docker exec -i box · not connected\nafter\nbox · docker exec -i box · not connected\n"

	- desc: a host takes one name, and only a host that exists is forgotten
	  cmd: dats/with-socket.sh 'gmux host add a b; gmux host add local; gmux host add c --local -- sh; gmux host remove nobody'
	  exit: 1
	  outputs:
		stderr:
			- "a command that reaches it goes after --"
			- "local names this machine"
			- "a local host takes no command"
			- "no host is named nobody"

	- desc: a session on a host runs its program in the host's tmux, and the host list says the link is up
	  cmd: dats/with-socket.sh 'tmuxhost t && gmux session new -d -s r --host t -- sh -c "echo on-the-host; exec cat" && shows r on-the-host >/dev/null && listed "· connected ·"'
	  exit: 0
	  outputs:
		stdout:
			- "t · tmux on this machine · tmux "
			- " · connected · 1 program"

	- desc: a dropped link leaves the program running on its host, and connecting again reaches it
	  cmd: dats/with-socket.sh 'tmuxhost t && gmux session new -d -s r --host t -- sh -c "stty -echo; echo ready; exec cat" && shows r ready >/dev/null && gmux host disconnect t && listed disconnected && gmux host connect t && listed "· connected ·" >/dev/null && gmux pane send -t r -l "still here" && gmux pane send -t r Enter && shows r "still here" | grep -c "still here"'
	  exit: 0
	  outputs:
		stdout:
			- "t · tmux on this machine · tmux "
			- " · disconnected · 1 program"
			- "1\n"

	- desc: a server killed with --keep-remote leaves its programs on their host, and the next server takes them back
	  cmd: dats/with-socket.sh 'tmuxhost t && gmux session new -d -s r --host t -- sh -c "stty -echo; echo ready; exec cat" && shows r ready >/dev/null && gmux server kill --keep-remote && echo "kept $(tmux -S "$work/t.tmux" list-windows -a -F "#{@gmux}" | grep -c /)" && gmux server start && shows r ready >/dev/null && listed "· connected ·" >/dev/null && gmux pane send -t r -l back && gmux pane send -t r Enter && shows r back | grep -c "^back"'
	  exit: 0
	  outputs:
		stdout:
			- "kept 1\n1\n"

	- desc: a host with gmux of its own keeps the programs there, and a gmux here shows and drives them
	  cmd: dats/with-socket.sh 'gmuxhost inner && gmux session new -d -s r --host inner -- sh -c "stty -echo; echo on-inner; exec cat" && shows r on-inner >/dev/null && echo "inner holds $("$work/gmux" -S "$work/inner.sock" session list | grep -c "1 windows")" && listed "· connected ·" | grep -c "inner · gmux on this machine · zstd · connected · 1 program" && gmux pane send -t r -l via-outer && gmux pane send -t r Enter && shows r via-outer | grep -c "^via-outer" && gmux server kill && echo "inner after $("$work/gmux" -S "$work/inner.sock" session list | grep -c windows)"'
	  exit: 0
	  outputs:
		stdout:
			- "inner holds 1\n1\n1\ninner after 0\n"

	- desc: a session of a gmux host shows here as it is, takes keys from here, and comes back after a restart
	  cmd: dats/with-socket.sh 'gmuxhost inner && inner() { "$work/gmux" -S "$work/inner.sock" "$@"; } && inner session new -d -s work -- sh -c "stty -echo; echo inner-work; exec cat" && gmux session list --host inner && name=$(gmux session mirror --host inner -t work) && shows "$name" inner-work >/dev/null && gmux pane send -t "$name" -l from-outer && gmux pane send -t "$name" Enter && seen from-outer inner pane capture -t work && echo "inner got it" && gmux server kill --keep-remote && gmux server start && shows "$name" from-outer | grep -c "^from-outer"'
	  exit: 0
	  outputs:
		stdout:
			- "work\ninner got it\n1\n"

	- desc: session list -a names the sessions of a host that a mirror keeps up, and a mirror's line names its host
	  cmd: dats/with-socket.sh 'tmuxhost t && tmux -S "$work/t.tmux" new-session -d -s proj && tmux -S "$work/t.tmux" new-session -d -s logs && gmux host connect t && gmux session mirror --host t -t logs && listed "· connected · 1 mirror" >/dev/null && gmux session list -a && gmux session mirror --host t -t proj && echo mirrored && echo "remote $(gmux session list -a | grep -c "not attached here")"'
	  exit: 0
	  outputs:
		stdout:
			- "logs\nlogs: 1 windows (created "
			- "] @t\nproj @t (not attached here)\nproj\nmirrored\nremote 0\n"
		"!stdout":
			- "gmux @t"

	- desc: listing and mirroring the sessions of a host make no session there
	  cmd: dats/with-socket.sh 'tmuxhost t && tmux -S "$work/t.tmux" new-session -d -s proj && gmux session list --host t && gmux host connect t && gmux host mirror t && listed "· connected ·" >/dev/null && gmux session list -a >/dev/null && echo "sessions $(tmux -S "$work/t.tmux" list-sessions -F "#{session_name}" | tr "\n" " ")"'
	  exit: 0
	  outputs:
		stdout:
			- "proj\nproj\nsessions proj \n"

	- desc: a session of the user's named gmux shows as any other, without the window that only keeps it open
	  cmd: dats/with-socket.sh 'tmuxhost t && tmux -S "$work/t.tmux" new-session -d -s gmux -n gmux tmux wait-for gmux-anchor && tmux -S "$work/t.tmux" new-window -d -t "=gmux:" -n job "echo job-runs; exec cat" && gmux session list --host t && name=$(gmux session mirror --host t -t gmux) && shows "$name" job-runs >/dev/null && echo "panes $(gmux pane list -t "$name" | grep -c .)" && echo "there $(tmux -S "$work/t.tmux" list-windows -a -F "#{session_name}:#{window_name}" | tr "\n" " ")"'
	  exit: 0
	  outputs:
		stdout:
			- "gmux\npanes 1\nthere gmux:gmux gmux:job \n"

	- desc: the tmux of the user has the same sessions, windows and programs before, while and after gmux shows them
	  cmd: dats/with-socket.sh 'tmuxhost t && tmux -S "$work/t.tmux" new-session -d -s mine "echo mine-runs; exec cat" && mine() { tmux -S "$work/t.tmux" list-windows -a -F "#{session_name}:#{window_id}:#{pane_pid}" | grep "^mine:"; } && before=$(mine) && gmux session new -d -s r --host t -- sh -c "echo on-the-host; exec cat" && shows r on-the-host >/dev/null && gmux host mirror t >/dev/null && shows mine mine-runs >/dev/null && echo "while $(tmux -S "$work/t.tmux" list-sessions -F "#{?#{@gmux_keeper},,#{session_name}}" | grep . | tr "\n" " ")" && gmux host disconnect t && gmux host connect t && gmux host mirror t >/dev/null && shows mine mine-runs >/dev/null && shows r on-the-host >/dev/null && [ "$before" = "$(mine)" ] && echo "the same windows and programs" && gmux server kill && i=0 && while tmux -S "$work/t.tmux" list-sessions -F "#{@gmux_keeper}" | grep -q . && [ "$i" -lt 100 ]; do i=$((i + 1)); sleep 0.1; done && echo "after $(tmux -S "$work/t.tmux" list-sessions -F "#{session_name}" | tr "\n" " ")"'
	  exit: 0
	  outputs:
		stdout:
			- "while mine \nthe same windows and programs\nafter mine \n"

	- desc: the session gmux keeps its programs in on a host goes with the last of them
	  cmd: dats/with-socket.sh 'tmuxhost t && tmux -S "$work/t.tmux" new-session -d -s proj && gmux session new -d -s r --host t -- sh -c "echo on-the-host; exec cat" && shows r on-the-host >/dev/null && echo "during $(tmux -S "$work/t.tmux" list-sessions -F "#{?#{@gmux_keeper},its-own,#{session_name}}" | sort | tr "\n" " ")" && gmux session new -d -s here && gmux session kill -t r && i=0 && while tmux -S "$work/t.tmux" list-sessions -F "#{@gmux_keeper}" | grep -q . && [ "$i" -lt 100 ]; do i=$((i + 1)); sleep 0.1; done && echo "after $(tmux -S "$work/t.tmux" list-sessions -F "#{session_name}" | tr "\n" " ")"'
	  exit: 0
	  outputs:
		stdout:
			- "during its-own proj \nafter proj \n"

	- desc: host mirror reaches a host and shows every session it has, each one time
	  cmd: dats/with-socket.sh 'tmuxhost t && tmux -S "$work/t.tmux" new-session -d -s proj && tmux -S "$work/t.tmux" new-session -d -s logs && gmux host mirror t | sort && gmux host mirror t && echo again && echo "shown $(gmux session list | grep -c "@t")"'
	  exit: 0
	  outputs:
		stdout:
			- "logs\nproj\nagain\nshown 2\n"

	- desc: a host this server has a link to shows a session it gets later, with nobody asking
	  cmd: dats/with-socket.sh 'tmuxhost t && gmux session new -d -s r --host t -- sh -c "echo on-the-host; exec cat" && shows r on-the-host >/dev/null && tmux -S "$work/t.tmux" new-session -d -s late && i=0 && until gmux session list | grep -q "^late" || [ "$i" -gt 200 ]; do i=$((i + 1)); sleep 0.1; done && echo "shown $(gmux session list | grep -c "^late")"'
	  exit: 0
	  outputs:
		stdout:
			- "shown 1\n"

	- desc: an ssh command in a pane shows the sessions of its host, with nobody asking
	  cmd: dats/with-socket.sh 'tmuxhost 600 && tmux -S "$work/600.tmux" new-session -d -s proj && printf "Host 600\n\tProxyCommand sleep 600\n" >"$work/ssh.conf" && gmux session new -d -s here && echo "before $(gmux session list | grep -c "^proj")" && gmux pane send -t here -l "ssh -F $work/ssh.conf 600" && gmux pane send -t here Enter && i=0 && until gmux session list | grep -q "^proj" || [ "$i" -gt 200 ]; do i=$((i + 1)); sleep 0.1; done && echo "shown $(gmux session list | grep -c "^proj")"'
	  exit: 0
	  outputs:
		stdout:
			- "before 0\nshown 1\n"

	- desc: the sessions of the gmux of a host show over one connection, and a session of its tmux over its own
	  cmd: dats/with-socket.sh 'farhost far && gmux session new -d -s here && far() { "$work/gmux" -S "$work/far.sock" "$@"; } && far session new -d -s work -- sh -c "stty -echo; echo far-work; exec cat" && far session new -d -s play -- sh -c "stty -echo; echo far-play; exec cat" && "$work/bin/tmux" new-session -d -s logs "echo far-logs; exec cat" && gmux host mirror far | sort && shows work far-work >/dev/null && shows play far-play >/dev/null && shows logs far-logs >/dev/null && listed "zstd .* 3 mirrors, 2 on one connection" >/dev/null && echo "clients $(pgrep -f "far[.]sock server control" | wc -l)" && gmux pane send -t play -l from-here && gmux pane send -t play Enter && seen from-here far pane capture -t play && echo "the gmux there got it" && gmux host disconnect far && echo "left $(gmux session list | grep -c "@far")"'
	  exit: 0
	  outputs:
		stdout:
			- "logs\nplay\nwork\nclients 1\nthe gmux there got it\nleft 0\n"

	- desc: session kill stops showing one session of a host, which keeps running there, and host disconnect closes the rest
	  cmd: dats/with-socket.sh 'tmuxhost t && tmux -S "$work/t.tmux" new-session -d -s proj && tmux -S "$work/t.tmux" new-session -d -s logs && gmux session new -d -s here && gmux host mirror t >/dev/null && gmux session kill -t proj && echo "shown $(gmux session list | grep -c "@t")" && gmux host disconnect t && echo "left $(gmux session list | grep -c "@t")" && echo "there $(tmux -S "$work/t.tmux" list-sessions -F "#{session_name}" | sort | tr "\n" " ")" && gmux host mirror t | sort'
	  exit: 0
	  outputs:
		stdout:
			- "shown 1\nleft 0\nthere logs proj \nlogs\nproj\n"

	- desc: a host nobody described lists the sessions of its gmux and of its tmux, and host mirror shows them all
	  cmd: dats/with-socket.sh 'farhost far && far() { "$work/gmux" -S "$work/far.sock" "$@"; } && far session new -d -s work -- sh -c "stty -echo; echo far-work; exec cat" && "$work/bin/tmux" new-session -d -s logs "echo far-logs; exec cat" && gmux session list --host far && gmux host mirror far | sort && shows work far-work >/dev/null && shows logs far-logs >/dev/null && gmux pane send -t work -l from-here && gmux pane send -t work Enter && seen from-here far pane capture -t work && echo "the gmux there got it" && gmux host mirror far && echo again'
	  exit: 0
	  outputs:
		stdout:
			- "work\nlogs\nlogs\nwork\nthe gmux there got it\nagain\n"

	- desc: a program started on a host nobody described is kept by the gmux there
	  cmd: dats/with-socket.sh 'farhost far && gmux session new -d -s r --host far -- sh -c "stty -echo; echo on-far; exec cat" && shows r on-far >/dev/null && echo "far holds $("$work/gmux" -S "$work/far.sock" session list | grep -c "1 windows")" && listed "· connected ·" | grep -c "far · this machine · gmux · zstd · connected · 1 program" && echo "tmux holds $("$work/bin/tmux" list-sessions 2>/dev/null | grep -c .)"'
	  exit: 0
	  outputs:
		stdout:
			- "far holds 1\n1\ntmux holds 0\n"

	- desc: a tmux whose last session ended hides no session of the gmux beside it
	  cmd: dats/with-socket.sh 'farhost far && "$work/bin/gmux" session new -d -s work -- sh -c "echo far-work; exec cat" && tmux -f /dev/null new-session -d -s old \; set-option -s exit-empty off && tmux kill-session -t old && gmux session list --host far && gmux host connect far && gmux host mirror far && shows work far-work | grep -c far-work'
	  exit: 0
	  outputs:
		stdout:
			- "work\nwork\n1\n"

	- desc: a pane on a host with a gmux comes back while the tmux of that host fails
	  cmd: dats/with-socket.sh 'farhost far && gmux session new -d -s r --host far -- sh -c "stty -echo; echo ready; exec cat" && shows r ready >/dev/null && listed "· connected ·" >/dev/null && printf "#!/bin/sh\n[ \"\$1\" = -V ] && exec echo tmux 3.4\necho server exited unexpectedly >&2\nexit 1\n" >"$work/bin/tmux" && gmux host disconnect far && listed disconnected >/dev/null && gmux host connect far && listed "· connected ·" >/dev/null && gmux pane send -t r -l "still here" && gmux pane send -t r Enter && shows r "still here" | grep -c "still here"'
	  exit: 0
	  outputs:
		stdout:
			- "1\n"

	- desc: a host whose gmux and tmux do not start keeps a program with script, and a new server finds it again
	  cmd: dats/with-socket.sh 'barehost far && gmux session new -d -s r --host far -- sh -c "stty -echo; echo on-far; exec cat" && shows r on-far >/dev/null && listed "far · this machine · no gmux and no tmux: script keeps the programs · connected · 1 program" | grep -c "1 program" && gmux server kill --keep-remote && gmux server start && shows r on-far >/dev/null && listed "· connected ·" >/dev/null && gmux pane send -t r -l back && gmux pane send -t r Enter && shows r back | grep -c "^back"'
	  exit: 0
	  outputs:
		stdout:
			- "1\n1\n"

	- desc: a host with no script either runs a program that ends with its connection, and the host list says so
	  cmd: dats/with-socket.sh 'barehost far plain && gmux session new -d -s r --host far -- sh -c "stty -echo; echo on-far; exec cat" && shows r on-far >/dev/null && listed "far · this machine · no gmux, no tmux and no script: a program ends with its connection · connected · 1 program" | grep -c "1 program" && gmux pane send -t r -l typed && gmux pane send -t r Enter && shows r typed | grep -c "^typed"'
	  exit: 0
	  outputs:
		stdout:
			- "1\n1\n"

	- desc: a mirror of a gmux session wraps a long line where that session does
	  cmd: dats/with-socket.sh 'gmuxhost inner && inner() { "$work/gmux" -S "$work/inner.sock" "$@"; } && inner session new -d -s work -- sh -c "printf %0100d 0; echo; echo wrapped-here; exec cat" && name=$(gmux session mirror --host inner -t work) && shows "$name" wrapped-here >/dev/null && echo inner && inner pane capture -t work | head -2 | awk "{print length(\$0)}" && echo mirror && gmux pane capture -t "$name" | head -2 | awk "{print length(\$0)}"'
	  exit: 0
	  outputs:
		stdout:
			- "inner\n79\n21\nmirror\n79\n21\n"

	- desc: pane float starts a program over a session's window and gives it the keys
	  cmd: dats/with-socket.sh 'gmux session new -d -s f && gmux pane float -t f -- sh -c "stty -echo; echo floating; exec cat" && shows f floating >/dev/null && gmux pane send -t f -l typed && gmux pane send -t f Enter && shows f typed | grep -c "^typed"'
	  exit: 0
	  outputs:
		stdout:
			- "1\n"

	- desc: pane move takes a pane to another session, and a session whose last pane left ends
	  cmd: dats/with-socket.sh 'gmux session new -d -s a -- sh -c "stty -echo; echo from-a; exec cat" && gmux session new -d -s b && gmux pane move -t a --to b -w 1 && gmux session list && gmux pane send -t b -l still-running && gmux pane send -t b Enter && shows b still-running | grep -c "^still-running"; gmux pane move -t b -w 7'
	  exit: 1
	  outputs:
		stdout:
			- "b: 1 windows"
			- "\n1\n"
		"!stdout":
			- "a: "
		stderr:
			- "no such window"

	- desc: pane share shows one program in two sessions, and keys typed in one reach it in both
	  cmd: dats/with-socket.sh 'gmux session new -d -s a -- sh -c "stty -echo; echo ready; exec cat" && gmux session new -d -s b && gmux pane share -t a --to b && gmux session list && gmux pane send -t b -l from-b && gmux pane send -t b Enter && shows a from-b | grep -c "^from-b"'
	  exit: 0
	  outputs:
		stdout:
			- "a: 1 windows"
			- "b: 2 windows"
			- "\n1\n"

	- desc: a pane on a host moves into a session here, and its program keeps running there
	  cmd: dats/with-socket.sh 'tmuxhost t && gmux session new -d -s remote --host t -- sh -c "stty -echo; echo on-the-host; exec cat" && shows remote on-the-host >/dev/null && gmux session new -d -s here && gmux pane move -t remote --to here && gmux session list && gmux pane send -t here -l came-along && gmux pane send -t here Enter && shows here came-along | grep -c "^came-along" && echo "kept $(tmux -S "$work/t.tmux" list-windows -a -F "#{@gmux}" | grep -c /)"'
	  exit: 0
	  outputs:
		stdout:
			- "here: 2 windows"
			- "\n1\nkept 1\n"
		"!stdout":
			- "remote: "

	- desc: a floating pane of a session on a gmux host floats here too, and takes keys from here
	  cmd: dats/with-socket.sh 'gmuxhost inner && inner() { "$work/gmux" -S "$work/inner.sock" "$@"; } && inner session new -d -s work -- sh -c "stty -echo; echo tiled; exec cat" && name=$(gmux session mirror --host inner -t work) && shows "$name" tiled >/dev/null && inner pane float -t work -- sh -c "stty -echo; echo in-a-float; exec cat" && shows "$name" in-a-float >/dev/null && gmux pane send -t "$name" -l to-the-float && gmux pane send -t "$name" Enter && seen to-the-float inner pane capture -t work && echo "the float got it"'
	  exit: 0
	  outputs:
		stdout:
			- "the float got it\n"

	- desc: killing the server ends the programs it started on a host
	  cmd: dats/with-socket.sh 'tmuxhost t && gmux session new -d -s r --host t -- sh -c "echo ready; exec cat" && shows r ready >/dev/null && echo "before $(tmux -S "$work/t.tmux" list-windows -a -F "#{@gmux}" | grep -c /)" && gmux server kill && echo "after $(tmux -S "$work/t.tmux" list-windows -a -F "#{@gmux}" | grep -c /)"'
	  exit: 0
	  outputs:
		stdout:
			- "before 1\nafter 0\n"

	- desc: pane list names each pane, and the id of a pane that is not active is a target for send and capture
	  cmd: dats/with-socket.sh 'gmux session new -d -s f -- sh -c "stty -echo; echo tiled; exec cat" && gmux pane float -t f -- sh -c "stty -echo; echo floating; exec cat" && shows f floating >/dev/null && cats() { gmux pane list | grep -c " cat "; } && seen 2 cats && gmux pane list -t f | cut -d" " -f1-4 && gmux pane send -t %1 -l to-the-tiled && gmux pane send -t %1 Enter && seen "^to-the-tiled" gmux pane capture -t %1 && echo "tiled $(gmux pane capture -t %1 | grep -c "^to-the-tiled")" && echo "window $(gmux pane capture -t f:0 | grep -c "^to-the-tiled")"'
	  exit: 0
	  outputs:
		stdout:
			- "f:0 %1 - cat\nf:0 %2 * cat\n"
			- "tiled 1\nwindow 0\n"

	- desc: a target names no window and no pane that the server has
	  cmd: dats/with-socket.sh 'gmux session new -d -s t && gmux pane capture -t t:4; gmux pane send -t %77 x'
	  exit: 1
	  outputs:
		stderr:
			- 'session "t" has no window 4'
			- "no pane %77"

	- desc: a detached session starts at the size -x and -y give
	  cmd: dats/with-socket.sh 'gmux session new -d -s big -x 160 -y 48 && gmux session list && gmux pane list | grep -c "x48\]"; gmux session new -d -s half -x 100'
	  exit: 1
	  outputs:
		stdout:
			- "[160x48]"
			- "\n1\n"
		stderr:
			- "cols rows"

	- desc: pane capture adds the text above the screen when it is asked to
	  cmd: dats/with-socket.sh 'gmux session new -d -s t -x 200 -y 5 && gmux pane send -t t "i=0; while [ \$i -lt 30 ]; do i=\$((i+1)); echo row-\$i; done; echo done-\$((6*7))" Enter && shows t done-42 >/dev/null && echo "screen $(gmux pane capture -t t | grep -c "row-1\$")" && echo "all $(gmux pane capture -t t --all | grep -c "row-1\$")" && echo "three $(($(gmux pane capture -t t --history 3 | grep -c "^row-") - $(gmux pane capture -t t | grep -c "^row-")))"'
	  exit: 0
	  outputs:
		stdout:
			- "screen 0\nall 1\nthree 3\n"

	- desc: the session list and the pane list print JSON for a script
	  cmd: dats/with-socket.sh 'gmux session new -d -s t -x 100 -y 30 && gmux session list --json | tr -d " \t\n" && echo && gmux pane list --json | tr -d " \t\n"'
	  exit: 0
	  outputs:
		stdout:
			- '[{"name":"t","windows":1,"attached":0,'
			- '"cols":100,"rows":30}]'
			- '[{"id":1,"session":"t","window":0,'
			- '"active":true,'
			- '"bells":0,"bell":false,'

	- desc: pane wait ends when a program of the session rings the bell, and says which pane rang
	  cmd: dats/with-socket.sh 'gmux session new -d -s quiet && gmux session new -d -s t && { gmux pane wait --timeout 60s t >"$work/out" & } && pid=$! && while kill -0 "$pid" 2>/dev/null; do gmux pane send -t t -l "printf \"\\\\a\"" && gmux pane send -t t Enter; sleep 0.2; done; cat "$work/out" && gmux pane list -t t --json | grep -c "\"bells\": [1-9]"'
	  exit: 0
	  outputs:
		stdout:
			- "t %2 bell\n1\n"

	- desc: pane wait ends when a program says that it asks its user, and the listing shows the status
	  cmd: dats/with-socket.sh 'gmux session new -d -s quiet -- cat && gmux session new -d -s t -- cat && { gmux pane wait --timeout 60s t >"$work/out" & } && pid=$! && while kill -0 "$pid" 2>/dev/null; do gmux pane state -t t working && gmux pane state -t t asking --note "Run make?"; sleep 0.2; done; cat "$work/out" && gmux pane list -t t | grep -c "(asking)"'
	  exit: 0
	  outputs:
		stdout:
			- "t %2 asking Run make?\n1\n"

	- desc: pane list names the pull request of the branch that a pane's directory has checked out
	  cmd: dats/with-socket.sh 'fakegh && gmux session new -d -s t -c "$work/app" -- cat && tries=0 && until gmux pane list -t t | grep -q "#12"; do tries=$((tries + 1)); [ "$tries" -gt 100 ] && break; sleep 0.2; done; gmux pane list -t t | grep -o "(#12[^)]*)"; gmux pane list -t t --json | grep -c "\"checks\": \"passed\""'
	  exit: 0
	  outputs:
		stdout:
			- "(#12 open passed approved)\n1\n"

	- desc: pane wait fails when nothing rings before its timeout
	  cmd: dats/with-socket.sh 'gmux session new -d -s t && gmux pane wait --timeout 200ms t'
	  exit: 1
	  outputs:
		stderr:
			- "no bell in 200ms"

	- desc: a gmux asked to show a session says that its server is gone when none runs, and starts none
	  cmd: dats/with-socket.sh 'gmux server control --attach work </dev/null; status=$?; [ -S "$GMUX_SOCKET" ] && echo "a server started"; exit $status'
	  exit: 1
	  outputs:
		stderr:
			- 'the gmux server that held the session "work" is gone: no gmux server runs on this host'
		"!stdout":
			- "a server started"

	- desc: a gmux asked to show a session its server does not have says so
	  cmd: dats/with-socket.sh 'gmux session new -d -s other -- cat && gmux server control --attach work </dev/null'
	  exit: 1
	  outputs:
		stderr:
			- 'the gmux server on this host has no session named "work"'

	- desc: a mirror of a session whose gmux server was killed says so in the words of the gmux there, and tmux is not asked
	  cmd: dats/with-socket.sh 'farhost far && far() { "$work/gmux" -S "$work/far.sock" "$@"; } && far session new -d -s work -- sh -c "stty -echo; echo far-work; exec cat" && gmux host mirror far >/dev/null && shows work far-work >/dev/null && kill -9 "$(serverpid "$work/far.sock")" && listed "is gone" | grep -c "far · this machine · gmux · gmux: the gmux server that held the session \"work\" is gone: no gmux server runs on this host"; gmux host list | grep -c "tmux refused"; true'
	  exit: 0
	  outputs:
		stdout:
			- "1\n0\n"
