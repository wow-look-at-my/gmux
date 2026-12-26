#!/bin/sh
# Scenes that drive the status bars of a real gmux with the pointer.

# prompted waits until the shell on screen has a prompt with nothing after it.
prompted() { shows outer "^\\$ *\$" >/dev/null; }

# inner_start attaches a gmux to the outer session's pane and waits for its bars and its shell.
inner_start() {
	gmux session new -d -s outer || return 1
	gmux pane send -t outer "GMUX= $work/gmux -S $work/inner.sock session new -s demo" Enter || return 1
	shows outer "≡  local " >/dev/null && shows outer "^ 1:sh ×  +" >/dev/null && prompted
}

inner_stop() { "$work/gmux" -S "$work/inner.sock" server kill >/dev/null 2>&1; }

# gone waits until the active pane of a session no longer holds a text.
gone() {
	tries=0
	while gmux pane capture -t "$1" | grep -q -- "$2"; do
		tries=$((tries + 1))
		if [ "$tries" -gt 100 ]; then
			echo "the pane of $1 still shows $2" >&2
			return 1
		fi
		sleep 0.1
	done
}

# scene runs one scene between the start and the stop of the inner gmux.
scene() {
	inner_start && "$@"
	status=$?
	inner_stop
	return "$status"
}

# The group row is the first row of the screen, the window row the second, and
# the information row the last.
groups_row=1
windows_row=2
tabs_row=3
info_row=24

# row prints one row of what the inner gmux drew.
row() { gmux pane capture -t outer | sed -n "${1}p"; }

# closers prints how many close cells a row has. The wc of a Mac puts spaces before its number.
closers() { row "$1" | grep -o "×" | grep -c .; }

# column prints the cell of a row where a text starts. The cell counts from one, as a pointer report does.
column() {
	line=$(row "$1")
	case $line in
	*"$2"*) ;;
	*)
		echo "row $1 does not hold $2: $line" >&2
		return 1
		;;
	esac
	before=${line%%"$2"*}
	echo $(($(printf %s "$before" | LC_ALL=C.UTF-8 wc -m) + 1))
}

# report types one pointer report the way a terminal sends it: a code, a cell, a row, and M or m.
report() { gmux pane send -l -t outer "$(printf '\033[<%d;%d;%d%s' "$1" "$2" "$3" "$4")"; }

# click presses and releases a button on a text of a row.
click() {
	x=$(column "$2" "$3") || return 1
	report "$1" "$x" "$2" M && report "$1" "$x" "$2" m
}

# wheel turns the wheel one step over a text of a row.
wheel() {
	x=$(column "$2" "$3") || return 1
	case $1 in
	up) report 64 "$x" "$2" M ;;
	down) report 65 "$x" "$2" M ;;
	esac
}

# drag holds the left button on one text of a row and lets go on another.
drag() {
	from=$(column "$1" "$2") || return 1
	to=$(column "$1" "$3") || return 1
	report 0 "$from" "$1" M && report 32 $((from + 1)) "$1" M &&
		report 32 "$to" "$1" M && report 0 "$to" "$1" m
}

# size prints the size of the active pane, as the information row shows it.
size() { row "$info_row" | grep -o '[0-9]*×[0-9]*'; }

# marked types a command that prints a mark, and waits for the mark and the next prompt.
marked() { gmux pane send -t outer "echo $1" Enter && shows outer "^$1" >/dev/null && prompted; }

# add_window makes a window with the key.
add_window() { gmux pane send -t outer C-b c && shows outer " $1:sh " >/dev/null; }

# item clicks an item of the open menu by its text.
item() {
	line=$(gmux pane capture -t outer | grep -n -- "$1" | head -n 1 | cut -d: -f1)
	if [ -z "$line" ]; then
		echo "the open menu has no item $1" >&2
		return 1
	fi
	click 0 "$line" "$1"
}

# menu opens the menu at the left end of the group row, and clicks the lines
# it is given in turn.
menu() {
	click 0 "$groups_row" "≡" || return 1
	for line in "$@"; do
		shows outer "$line" >/dev/null && item "$line" || return 1
	done
}

# close_tab clicks the close cell of the tab with a label.
close_tab() {
	x=$(column "$windows_row" "$1 ×") || return 1
	x=$((x + ${#1} + 1))
	report 0 "$x" "$windows_row" M && report 0 "$x" "$windows_row" m
}

click_adds_window() {
	add_window 2 && click 0 "$windows_row" "+" && shows outer " 3:sh " >/dev/null && row "$windows_row" && row "$info_row"
}

# A pane alone in its place has no row of tabs. The key adds a tab, and the place then has a row. The cell after
# the tabs adds a tab. A click on a tab shows its pane, and its close cell closes it.
pane_tabs() {
	echo "row of tabs: $(row "$tabs_row" | grep -c "sh ×  +")"
	marked first-tab && gmux pane send -t outer C-b C && shows outer " sh ×  sh ×  +" >/dev/null && gone outer "^first-tab" &&
		prompted && click 0 "$tabs_row" "+" && shows outer " sh ×  sh ×  sh ×  +" >/dev/null && prompted &&
		echo "tabs: $(closers "$tabs_row")" &&
		click 0 "$tabs_row" "sh" && shows outer "^first-tab" | grep -c "^first-tab" | sed 's/^/the first tab shows: /' || return 1
	x=$(column "$tabs_row" "+") || return 1
	report 0 $((x - 3)) "$tabs_row" M && report 0 $((x - 3)) "$tabs_row" m && gone outer " sh ×  sh ×  sh ×" &&
		echo "tabs: $(closers "$tabs_row")" || return 1
	x=$(column "$tabs_row" "+") || return 1
	report 0 $((x - 3)) "$tabs_row" M && report 0 $((x - 3)) "$tabs_row" m && gone outer " sh ×  sh ×" &&
		echo "row of tabs: $(row "$tabs_row" | grep -c "sh ×  +")"
}

# A tab let go on the right of its pane takes the right half of it. Each pane is then alone in its place, with
# no row of tabs.
tab_drags_to_a_side() {
	gmux pane send -t outer C-b C && shows outer " sh ×  sh ×  +" >/dev/null && whole=$(size) || return 1
	from=$(column "$tabs_row" "sh") || return 1
	report 0 "$from" "$tabs_row" M && report 32 40 8 M && report 32 75 12 M && report 0 75 12 m &&
		gone outer " $whole " && echo "panes side by side: $(size)" &&
		row "$tabs_row" | grep -c "sh ×" | sed 's/^/rows of tabs: /'
}

# The group row is the first row of what gmux draws, the window row the second, and the information row the last.
bars_at_both_ends() {
	row "$groups_row" | grep -c "≡  local " | sed 's/^/top: /'
	row "$windows_row" | grep -c "^ 1:sh ×  +" | sed 's/^/windows: /'
	row "$info_row" | grep -c "MEM " | sed 's/^/bottom: /'
}

# Every tab has the cell that closes its own window, and the row has no other close cell.
tab_closes_its_window() {
	add_window 2 && add_window 3 && echo "close cells: $(closers "$windows_row")" &&
		close_tab "3:sh" || return 1
	if ! gone outer " 3:sh"; then
		echo "clicked cell $x of: $(row "$windows_row")" >&2
		return 1
	fi
	echo "close cells: $(closers "$windows_row")" &&
		row "$windows_row" | grep -c "2:sh" | sed 's/^/the tab beside it stays: /'
}

# The cell at the right end of the group row leaves gmux, and the session keeps running.
detach_cell_leaves_the_session() {
	click 0 "$groups_row" "─" && shows outer "detached (from session demo)" | grep -c "detached (from session demo)" &&
		"$work/gmux" -S "$work/inner.sock" session list
}

# A program that takes the pointer gets the clicks in its pane, so no pane menu opens there. The menu of the
# group row still splits the window.
menu_splits_under_a_program_with_the_pointer() {
	whole=$(size)
	gmux pane send -t outer "printf '\\033[?1000h\\033[?1006h'; echo has-the-pointer; cat -v" Enter || return 1
	shows outer "^has-the-pointer" >/dev/null || return 1
	report 2 30 6 M && report 2 30 6 m && shows outer "\\^\\[\\[<2;30;4M" >/dev/null || return 1
	echo "pane menu: $(gmux pane capture -t outer | grep -c "Even out panes")"
	menu "Pane" "Split right" && gone outer " $whole " && echo "split: $(size)"
}

# The pointer rests on a cell of the window row, and the cell says what it does after about a second. A move takes
# the text away.
tooltip_after_a_rest() {
	add_window 2 || return 1
	x=$(column "$windows_row" "+") || return 1
	report 35 "$x" "$windows_row" M || return 1
	echo "at once: $(gmux pane capture -t outer | grep -c " New window")"
	shows outer " New window" | grep -c " New window" | sed 's/^/after a rest: /'
	report 35 40 10 M && gone outer " New window" && echo "after a move: gone"
}

tab_menu_and_switch() {
	marked first-window && add_window 2 &&
		click 2 "$windows_row" "1:sh" && shows outer "Move right" | grep -c "Move right" &&
		gmux pane send -t outer Escape && gone outer "Move right" &&
		click 0 "$windows_row" "1:sh" && shows outer "^first-window" | grep -c "^first-window"
}

# The menu of the group row splits and closes panes and opens the help. The zoom cell at the right end shows once
# the window has panes to zoom, and turns into the cell that brings them back.
window_buttons() {
	whole=$(size) &&
		echo "zoom cell with one pane: $(row "$groups_row" | grep -c "□")" &&
		menu "Pane" "Split right" && gone outer " $whole " && right=$(size) && echo "right $right" &&
		menu "Pane" "Split down" && gone outer " $right " && below=$(size) && echo "below $below" &&
		click 0 "$groups_row" "□" && shows outer " $whole " >/dev/null && echo "zoomed $(size)" &&
		click 0 "$groups_row" "❐" && shows outer " $below " >/dev/null &&
		menu "Pane" "Close pane" && gone outer " $below " && echo "closed $(size)" &&
		menu "Keyboard shortcuts" && shows outer "gmux keys" | grep -c "gmux keys"
}

wheel_turns_windows() {
	marked w-zero && add_window 2 && marked w-one &&
		wheel up "$windows_row" "1:sh" && shows outer "^w-zero" | grep -c "^w-zero" &&
		wheel down "$windows_row" "1:sh" && shows outer "^w-one" | grep -c "^w-one"
}

middle_click_closes_window() {
	add_window 2 && click 1 "$windows_row" "2:sh" && gone outer " 2:sh " && row "$windows_row"
}

# A window takes the name of the program in front, so both tabs can be told apart.
drag_moves_window() {
	add_window 2 && gmux pane send -t outer "sleep 300" Enter && shows outer " 1:sh ×  2:sleep × " >/dev/null &&
		drag "$windows_row" "2:sleep" "1:sh" && shows outer " 1:sleep ×  2:sh × " >/dev/null && row "$windows_row"
}

# A right click in the window opens the pane's menu. The menu is as wide as its longest line, not as the window.
pane_menu_fits() {
	report 2 30 6 M && report 2 30 6 m && shows outer "Split right" |
		grep -e "╭ pane " -e "Even out panes" | sed 's/^ *//; s/ *$//'
}

# The menu of the group row has one line for each thing it acts on. A line with a submenu shows a mark at its right
# end. The pointer on that line opens the submenu beside it. That pointer is with no click, and the first line of
# the submenu is on the row of the line that opened it.
menu_opens_a_submenu_under_the_pointer() {
	click 0 "$groups_row" "≡" && shows outer "Keyboard shortcuts" |
		grep -e "│ Window " -e "│ Pane " -e "│ Keyboard " | sed 's/^ *//; s/ *$//' || return 1
	echo "open before the pointer: $(gmux pane capture -t outer | grep -c "Close pane")"
	line=$(gmux pane capture -t outer | grep -n -- "│ Pane " | head -n 1 | cut -d: -f1)
	x=$(column "$line" "Pane") || return 1
	report 35 "$x" "$line" M && shows outer "Close pane" | sed -n "${line}p" | sed 's/^ *//; s/ *$//'
}

# A menu that a key opens has no element to open under. It opens in the middle of the screen. As many cells are free
# on its left as on its right, and as many rows over it as under it, give or take one.
key_menu_opens_in_the_middle() {
	gmux pane send -t outer C-b s && shows outer "╭ sessions" >/dev/null || return 1
	top=$(gmux pane capture -t outer | grep -n -- "╭ sessions" | head -n 1 | cut -d: -f1)
	bottom=$(gmux pane capture -t outer | grep -n -- "╰─" | head -n 1 | cut -d: -f1)
	left=$(column "$top" "╭ sessions") || return 1
	right=$(column "$top" "╮") || return 1
	width=$(($(row "$groups_row" | LC_ALL=C.UTF-8 wc -m) - 1))
	echo "free cells: $((left - 1)) left, $((width - right)) right"
	echo "free rows: $((top - 1)) over, $((info_row - bottom)) under"
}

# A pane that gets narrower cuts its long lines, and a pane that gets wider joins them again. The menu's split
# halves the pane, and closing the new pane gives the room back.
reflow_on_resize() {
	head=01234567890123456789012345678901234567
	tail=8901234567890123456789
	gmux pane send -t outer "echo $head$tail" Enter && shows outer "^$head$tail\$" >/dev/null || return 1
	menu "Pane" "Split right" && shows outer "^$tail " >/dev/null || return 1
	echo "cut: $(gmux pane capture -t outer | grep -c "^$head[^0-9]") then $(gmux pane capture -t outer | grep -c "^$tail ")"
	menu "Pane" "Close pane" && shows outer "^$head$tail\$" | grep -c "^$head$tail\$" | sed 's/^/whole: /'
}

# A pane shows a scrollbar once it has history to scroll back to. The thumb is the only full block on screen.
scrollbar_shows() {
	echo "before $(gmux pane capture -t outer | grep -c "█")"
	gmux pane send -t outer "seq 1 60" Enter && shows outer "^60" >/dev/null || return 1
	after=$(gmux pane capture -t outer | grep -c "│ *█\|█$")
	[ "$after" -gt 0 ] && echo "after: a thumb at the right edge"
}

# A click on a reading of the host opens the box of graphs over the window. The pane under the box still gets the
# keys. A second click closes the box.
stats_box() {
	shows outer " CPU " >/dev/null || return 1
	echo "before: $(gmux pane capture -t outer | grep -c "╭ host")"
	click 0 "$info_row" "CPU" && shows outer "│ LOAD " |
		grep -c -e "╭ host" -e "│ CPU .* of [0-9]* cores" -e "│ MEM .* of .*%" -e "│ LOAD " | sed 's/^/box rows: /' || return 1
	marked typed-under-the-box && echo "keys: the pane" || return 1
	echo "still open: $(gmux pane capture -t outer | grep -c "╭ host")"
	click 0 "$info_row" "CPU" && gone outer "╭ host" && echo "closed"
}

# A reading keeps its cells while its value changes. The graph has its whole width from the first sample on, so
# the reading after it does not move as samples arrive.
readings_hold_still() {
	shows outer " CPU " >/dev/null || return 1
	row "$info_row" | LC_ALL=C.UTF-8 grep -c -E "CPU .{12} [ 0-9]{3}%  MEM [ .0-9]{3}[BKMGT]/" | sed 's/^/fixed cells: /'
	first=$(column "$info_row" "MEM") || return 1
	sleep 2.5
	second=$(column "$info_row" "MEM") || return 1
	echo "moved: $((second - first))"
}

# The information row: the clock shows the date, and the directory copies itself.
info_row_clicks() {
	clock=$(row "$info_row" | grep -o '[0-9][0-9]:[0-9][0-9]' | tail -n 1) &&
		click 0 "$info_row" "$clock" && shows outer "[A-Z][a-z][a-z] [0-9]* [A-Z][a-z][a-z] [0-9:]* *$" | tail -n 1 | grep -c ":" &&
		click 0 "$info_row" "/" && shows outer "copied [~/]" | tail -n 1 | grep -c "copied [~/]"
}
