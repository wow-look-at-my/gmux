// cmd.go holds a command and how its words are quoted for tmux's parser.

package tmuxctl

import (
	"errors"
	"strings"
)

// Cmd is one tmux command: its name, then its arguments.
type Cmd []string

// line is the command as tmux reads it.
func (c Cmd) line() (string, error) {
	if len(c) == 0 {
		return "", errors.New("an empty command")
	}
	words := make([]string, len(c))
	for i, word := range c {
		quoted, err := Quote(word)
		if err != nil {
			return "", err
		}
		words[i] = quoted
	}
	return strings.Join(words, " "), nil
}

// Quote writes one word so that tmux's parser reads it back unchanged. A word of plain characters goes bare. Any
// other word goes in single quotes, where tmux expands nothing. A line ends a command, so a word with a line break
// cannot be sent.
func Quote(word string) (string, error) {
	if strings.ContainsAny(word, "\n\r") {
		return "", errors.New("tmux cannot read a word with a line break")
	}
	if word != "" && plain(word) {
		return word, nil
	}
	// tmux joins adjacent quoted parts into one word, so a single quote is written in double quotes between them.
	return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'", nil
}

// plain reports whether a word needs no quotes: it holds nothing tmux's parser treats as special. A colon is left
// out, because tmux read the bare pane:flag of refresh-client as a syntax error. A bare word that starts with a
// percent sign is a directive to tmux unless digits follow it, as in a pane id.
func plain(word string) bool {
	if word[0] == '%' {
		for i := 1; i < len(word); i++ {
			if word[i] < '0' || word[i] > '9' {
				return false
			}
		}
		return len(word) > 1
	}
	for i := 0; i < len(word); i++ {
		b := word[i]
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		case strings.IndexByte("-_.,/=+@%", b) >= 0:
		default:
			return false
		}
	}
	return true
}

// Literal makes text safe for an argument that tmux expands as a format: a hash sign is written twice.
func Literal(text string) string {
	return strings.ReplaceAll(text, "#", "##")
}
