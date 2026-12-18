// scripts.go holds the shell lines of a host with no gmux and no tmux, made from the scripts in sh/.

package hosts

import (
	_ "embed"
	"strconv"
	"strings"
)

const (
	// bareMark starts the first line of a keeper on a host with no gmux and no tmux. sh/keeper.sh prints it.
	bareMark = "%gmux-bare 1 "
	// keptMark starts the first line of a connection to a kept program. sh/kept.sh prints it.
	keptMark = "%gmux-shell 1 "
)

var (
	//go:embed sh/lib.sh
	libSh string
	//go:embed sh/keeper.sh
	keeperSh string
	//go:embed sh/kept.sh
	keptSh string
	//go:embed sh/holder.sh
	holderSh string
	//go:embed sh/tramp.sh
	trampSh string
	//go:embed sh/raw.sh
	rawSh string
)

// oneLine joins a shell script into one line, without its comments. A login shell that is csh ends a command at a
// line break, and reads its history at an exclamation mark that no blank follows.
func oneLine(script string) string {
	var lines []string
	for _, line := range strings.Split(script, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteString(joint(lines[i-1], line))
		}
		b.WriteString(line)
	}
	return b.String()
}

// joint is what stands between a couple of lines of a script on one line: a blank. This holds where the first
// line opens a list, else the end of a command.
func joint(before, after string) string {
	switch {
	case strings.HasSuffix(before, "!"):
		return " ; "
	case after == ";;", strings.HasSuffix(before, ";;"):
		return " "
	// The pattern of a case is one word that ends in a bracket.
	case strings.HasSuffix(before, ")") && !strings.ContainsAny(before, " ("):
		return " "
	}
	last := before[strings.LastIndexByte(before, ' ')+1:]
	for _, open := range []string{"then", "do", "else", "{", "(", "in", "&&", "||", "|", "&"} {
		if last == open {
			return " "
		}
	}
	return "; "
}

// shLib is the functions every line of this file starts with.
var shLib = oneLine(libSh) + "; "

// bareKeeper is the end of a keeper line on a host with no gmux and no tmux.
func bareKeeper() string { return shLib + oneLine(keeperSh) }

// keptLine is the command of one connection to a program that a host keeps with script.
func keptLine(owner string) []string {
	holder, tramp := shLib+oneLine(holderSh), oneLine(trampSh)
	return append(sh(shLib+"H="+shQuote(holder)+"; T="+shQuote(tramp)+"; "+oneLine(keptSh)), "gmux", owner)
}

// rawLine is the command of a program on a host that keeps nothing.
func rawLine(dir string, env, command []string) []string {
	return append(sh(shLib+oneLine(rawSh)), spawnWords("gmux", dir, env, command)...)
}

// encode makes a word of printf escapes, one for each byte. Every shell passes such a word on as it is.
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

// spawnWords are the words that say a program to a script: the directory, the count of variables, the variables,
// and the program.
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
