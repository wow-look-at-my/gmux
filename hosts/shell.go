// shell.go holds the shell lines of a host with no gmux and no tmux: the keeper that answers a few commands. The
// same holds for the line that keeps one program with script and gives its output again. The same holds for the line
// that runs a program with nothing.

package hosts

import _ "embed"

import (
	"strconv"
	"strings"
)

const (
	// bareMark starts the first line of a keeper on a host with no gmux and no tmux.
	bareMark = "%gmux-bare 1 "
	// keptMark starts the first line of a connection to a kept program.
	keptMark = "%gmux-shell 1 "
	// keptSegment is how many bytes of a program's output one file on the host holds. The host keeps the newest files.
	keptSegment = 8 << 20
)

// oneLine joins a shell script into one line. A line break ends a command at a login shell that is csh.
func oneLine(script string) string {
	var b strings.Builder
	for _, line := range strings.Split(script, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString(joint(b.String()))
		}
		b.WriteString(line)
	}
	return b.String()
}

// joint is what stands between the text so far and the next line: nothing but a space after a word that opens a
// list, else. The end of a command.
func joint(before string) string {
	for _, open := range []string{"then", "do", "else", "{", "(", "in", ";;", "&&", "||", "|", "&"} {
		if before == open || strings.HasSuffix(before, " "+open) || open == ";;" && strings.HasSuffix(before, open) {
			return " "
		}
	}
	if strings.HasSuffix(before, ")") && inCase(before) {
		return " "
	}
	return "; "
}

// inCase reports a text that ends in the pattern of a case: a word and a closing bracket with no opening one.
func inCase(before string) bool {
	last := before[strings.LastIndexAny(before, " ;")+1:]
	return !strings.Contains(last, "(")
}

// keptDir sets b to the directory of the programs a server keeps on a host with script. Only the user reads it.
func keptDir(owner string) string {
	return oneLine(`
		umask 077
		u=$(id -u) || exit 1
		top=${TMPDIR:-/tmp}
		top=${top%/}/gmux-$u
		b=$top/kept/`+owner+`
		S=`+strconv.Itoa(keptSegment)+`
	`) + "; "
}

// segFunc is the shell function that prints the suffix split gives the file of an index.
var segFunc = oneLine(segFuncSh) + "; "

// decFunc is the shell function that sets v to the bytes of a word encode made.
var decFunc = oneLine(decFuncSh) + "; "

// scriptFunc is the shell function that prints which script command a host has.
var scriptFunc = oneLine(scriptFuncSh) + "; "

// encode makes a word of printf escapes for each byte, which every shell passes on as it is.
func encode(s string) string {
	var b strings.Builder
	b.Grow(1 + 4*len(s))
	b.WriteByte('x')
	for i := 0; i < len(s); i++ {
		b.WriteByte('\\')
		b.WriteByte('0' + s[i]>>6)
		b.WriteByte('0' + s[i]>>3&7)
		b.WriteByte('0' + s[i]&7)
	}
	return b.String()
}

// bareKeeper is the end of a keeper line on a host with no gmux and no tmux. It says what the host can do, then
// answers a command a line: list, size KEY COLS ROWS, kill KEY.
func bareKeeper() string {
	return scriptFunc + oneLine(`
		kind=raw
		k=$(scriptkind) && kind=$k
		printf '`+strings.ReplaceAll(bareMark, "%", "%%")+`%s\n' "$kind"
		front() {
			p=
			read p 2>/dev/null <"$1/pid"
			[ -n "$p" ] || return 0
			if [ -r "/proc/$p/stat" ]
			then
				IFS= read -r s <"/proc/$p/stat" || return 0
				s=${s##*) }
				set -- $s
				g=$6
				n=
				read -r n 2>/dev/null <"/proc/$g/comm"
				c=$(cd "/proc/$g/cwd" 2>/dev/null && pwd -P)
			else
				g=$(ps -o tpgid= -p "$p" 2>/dev/null)
				g=${g##* }
				n=$(ps -o comm= -p "$g" 2>/dev/null)
				c=
			fi
			j=1
			[ "$g" = "$p" ] && j=0
			printf '%s\t%s\t%s' "$j" "$n" "$c"
		}
		set -f
		while IFS= read -r l
		do
			set -- $l
			case $1 in
			list)
				set +f
				for d in "$b"/*/
				do
					set -f
					[ -d "$d" ] || continue
					k=${d%/}
					k=${k##*/}
					case $k in
					*.*) continue ;;
					esac
					if [ -e "$d/status" ]
					then
						read st <"$d/status"
						echo "$k exit $st"
						continue
					fi
					hp=
					read hp 2>/dev/null <"$d/holder"
					if [ -n "$hp" ] && kill -0 "$hp" 2>/dev/null
					then
						echo "$k run $(front "$d")"
					else
						echo "$k dead"
					fi
				done
				set -f
				echo .
				;;
			size)
				t=
				read t 2>/dev/null <"$b/$2/tty"
				[ -n "$t" ] && stty rows "$4" cols "$3" <"$t" 2>/dev/null
				;;
			kill)
				d=$b/$2
				if [ -e "$d/status" ]
				then
					rm -rf "$d"
				elif [ -d "$d" ]
				then
					: >"$d/drop"
					p=
					read p 2>/dev/null <"$d/spid"
					[ -n "$p" ] && kill "$p" 2>/dev/null
				fi
				;;
			esac
		done
	`)
}

// keptTramp runs inside the terminal script made. It sizes the terminal, says where it is, and becomes the program.
var keptTramp = oneLine(keptTrampSh)

// keptHolder outlives the connection that started it.
var keptHolder = segFunc + oneLine(keptHolderSh)

// keptLine is the command of one connection to a kept program. Its first line of input says what to do: start KEY
// OFFSET COLS ROWS and the program, or attach KEY OFFSET COLS ROWS. It answers one line, then writes the output of
// the program from the offset on, and types the rest of its input into the program. It ends when the file it reads
// is full or the program is over: the next connection goes on from the offset the reader has.
func keptLine(owner string) []string {
	return sh(keptDir(owner) + segFunc + decFunc + scriptFunc + "H=" + shQuote(keptHolder) + "; T=" + shQuote(keptTramp) + "; " + oneLine(`
		say() {
			printf '`+strings.ReplaceAll(keptMark, "%", "%%")+`%s\n' "$*"
		}
		attach() {
			if [ -z "$new" ]
			then
				t=
				read t 2>/dev/null <"$D/tty"
				[ -n "$t" ] && stty rows "$rows" cols "$cols" <"$t" 2>/dev/null
			fi
			bs=0
			read bs 2>/dev/null <"$D/base"
			[ -e "$D/out.$(seg "$bs")" ] || bs=$((bs + 1))
			st=
			[ -e "$D/status" ] && read st <"$D/status"
			li=$bs
			while [ -e "$D/out.$(seg $((li + 1)))" ]
			do
				li=$((li + 1))
			done
			ls=$(wc -c 2>/dev/null <"$D/out.$(seg "$li")") || ls=0
			total=$((li * S + ls))
			[ "$off" -lt $((bs * S)) ] && off=$((bs * S))
			[ "$off" -gt "$total" ] && off=$total
			ip=
			if [ -n "$st" ]
			then
				say exit "${st%% *}" "$off" "${st##* }"
			else
				say run "$off" "$total"
				cat <&3 >"$D/in" &
				ip=$!
			fi
			si=$((off / S))
			so=$((off % S))
			while :
			do
				f=$D/out.$(seg "$si")
				nx=$D/out.$(seg $((si + 1)))
				over=$st
				[ -e "$D/status" ] && over=1
				if [ -e "$nx" ]
				then
					tail -c +$((so + 1)) "$f"
					si=$((si + 1))
					so=0
					continue
				fi
				if [ -n "$over" ]
				then
					tail -c +$((so + 1)) "$f"
					break
				fi
				tail -c +$((so + 1)) -f "$f" &
				tp=$!
				while kill -0 "$ip" 2>/dev/null && kill -0 "$tp" 2>/dev/null
				do
					[ -e "$nx" ] && break
					[ -e "$D/status" ] && break
					sleep 1
				done
				kill "$tp" 2>/dev/null
				break
			done
			[ -n "$ip" ] && kill "$ip" 2>/dev/null
		}
		IFS= read -r hdr || exit 1
		set -f
		set -- $hdr
		verb=$1
		key=$2
		off=$3
		cols=$4
		rows=$5
		shift 5
		D=$b/$key
		new=
		exec 3<&0
		if [ -d "$D" ]
		then
			attach
			exit 0
		fi
		case $verb in
		start) ;;
		*)
			say gone
			exit 0
			;;
		esac
		kind=$(scriptkind) || {
			say fail the host has no script command that keeps a program
			exit 0
		}
		rm -rf "$D.new"
		mkdir -p "$top" "$b" && [ -O "$top" ] && [ -O "$b" ] && mkdir "$D.new" && mkfifo "$D.new/in" || {
			say fail the host cannot make the directory "$D"
			exit 0
		}
		: >"$D.new/out.aaaa"
		echo 0 >"$D.new/base"
		echo $$ >"$D.new/holder"
		mv "$D.new" "$D" || {
			say fail the host cannot make the directory "$D"
			exit 0
		}
		dec "$1"
		GMUX_KEEP_DIR=$v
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
		i=0
		for a
		do
			i=$((i + 1))
			dec "$a"
			export "GMUX_KEEP_A$i=$v"
		done
		GMUX_KEEP_N=$i
		GMUX_KEEP_D=$D
		GMUX_KEEP_KIND=$kind
		GMUX_KEEP_S=$S
		GMUX_KEEP_SIZE="rows $rows cols $cols"
		GMUX_KEEP_SHELL=${SHELL:-/bin/sh}
		GMUX_KEEP_T=$T
		export GMUX_KEEP_N GMUX_KEEP_D GMUX_KEEP_KIND GMUX_KEEP_S GMUX_KEEP_SIZE GMUX_KEEP_SHELL GMUX_KEEP_T GMUX_KEEP_DIR
		new=1
		( attach ) &
		exec >/dev/null 2>&1 </dev/null 3<&-
		if command -v setsid >/dev/null 2>&1
		then
			setsid sh -c "$H"
		elif command -v perl >/dev/null 2>&1
		then
			perl -MPOSIX -e 'setsid; exec @ARGV' sh -c "$H"
		else
			sh -c "$H"
		fi
	`))
}

// rawLine is the command of a program on a host that keeps nothing. The
// program runs on the terminal of the connection, and ends with it.
func rawLine(spawnDir string, env, command []string) []string {
	argv := sh(decFunc + oneLine(rawLineSh))
	return append(argv, spawnWords("gmux", spawnDir, env, command)...)
}

// spawnWords are the words that say a program to a line of this file: the directory, the count of variables, the
// variables, and the program.
func spawnWords(first, dir string, env, command []string) []string {
	words := []string{first, encode(dir), strconv.Itoa(len(env))}
	for _, entry := range env {
		words = append(words, encode(entry))
	}
	for _, word := range command {
		words = append(words, encode(word))
	}
	return words
}

// spawnEnv is the variables of a program on a host with no tmux: the pane's, each with a name a shell can export.
func spawnEnv(env []string) []string {
	out := []string{"COLORTERM=truecolor"}
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if ok && shellName(name) && !strings.ContainsRune(entry, 0) {
			out = append(out, entry)
		}
	}
	return out
}

// shellName reports a name a shell can give a variable.
func shellName(name string) bool {
	if name == "" || '0' <= name[0] && name[0] <= '9' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

//go:embed seg-func.sh
var segFuncSh string

//go:embed dec-func.sh
var decFuncSh string

//go:embed script-func.sh
var scriptFuncSh string

//go:embed kept-tramp.sh
var keptTrampSh string

//go:embed kept-holder.sh
var keptHolderSh string

//go:embed raw-line.sh
var rawLineSh string
