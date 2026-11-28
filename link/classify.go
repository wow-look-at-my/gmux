// classify.go holds what a link reads in its transport's output: why a connection failed, and the line to show.

package link

import (
	"strings"
	"unicode/utf8"
)

// messageMax is the most runes a state's message holds.
const messageMax = 160

// authMarks are the texts of a host that refused the sign-in.
var authMarks = []string{
	"permission denied",
	"too many authentication failures",
	"host key verification failed",
	"authentication failed",
	"no more authentication methods",
	"access denied",
}

// networkMarks are the texts of a host that could not be reached.
var networkMarks = []string{
	"could not resolve hostname",
	"name or service not known",
	"temporary failure in name resolution",
	"connection refused",
	"connection timed out",
	"operation timed out",
	"no route to host",
	"network is unreachable",
	"host is down",
	"connection reset",
	"broken pipe",
	"connection closed by remote host",
	"timed out during banner exchange",
	"server not responding",
	"kex_exchange_identification",
}

// missingMarks are the texts of a command the host does not have.
var missingMarks = []string{
	"command not found",
	"no such file or directory",
}

// Classify says why a connection that never came up ended, from the transport's exit status and what it wrote.
func Classify(exit int, console string) Failure {
	text := strings.ToLower(console)
	switch {
	// A refused sign-in can also print that the connection closed.
	case containsAny(text, authMarks):
		return Auth
	case exit == 127:
		return Missing
	// A missing file can be one ssh warns about before it tries the host.
	case containsAny(text, networkMarks):
		return Network
	case containsAny(text, missingMarks):
		return Missing
	}
	return Unknown
}

func containsAny(text string, marks []string) bool {
	for _, mark := range marks {
		if strings.Contains(text, mark) {
			return true
		}
	}
	return false
}

// lastLine is the last line of raw terminal output that holds text, without control sequences, cut to messageMax.
func lastLine(raw []byte) string {
	lines := strings.FieldsFunc(string(raw), func(r rune) bool { return r == '\n' || r == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(plain(lines[i])); line != "" {
			return cut(line)
		}
	}
	return ""
}

// plain drops escape sequences and control bytes from a line.
func plain(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == 0x1b && i+1 < len(s) && s[i+1] == '[':
			// A control sequence runs to its final byte.
			i += 2
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
				i++
			}
		case c == 0x1b:
			i++
		case c < 0x20 || c == 0x7f:
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// cut shortens a line to messageMax runes.
func cut(line string) string {
	if utf8.RuneCountInString(line) <= messageMax {
		return line
	}
	runes := []rune(line)
	return string(runes[:messageMax-1]) + "…"
}
