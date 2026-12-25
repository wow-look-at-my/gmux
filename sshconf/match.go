// match.go says which blocks of a config count for a host, and puts values in place of tokens.

package sshconf

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
)

func (r *reader) hostLine(words []string, b *block) error {
	b.active = false
	for _, word := range words {
		if word == "" {
			return errors.New("an empty pattern after Host")
		}
		pattern, not := strings.CutPrefix(word, "!")
		if !MatchPattern(r.host, pattern) {
			continue
		}
		if not {
			b.active = false
			break
		}
		b.active = true
	}
	b.active = b.active && !b.never
	return nil
}

// matchLine takes a Match line. Each of its criteria has to hold.
func (r *reader) matchLine(words []string, b *block) error {
	holds := !b.never
	for i := 0; i < len(words); i++ {
		word, not := strings.CutPrefix(words[i], "!")
		name, arg, joined := strings.Cut(word, "=")
		name = strings.ToLower(name)
		var met bool
		switch name {
		case "all":
			if i+1 < len(words) {
				return errors.New("Match all stands with another criterion")
			}
			met = true
		case "final", "canonical":
			if name == "final" && !not {
				r.again = true
			}
			met = r.final
		default:
			if !joined {
				i++
				if i >= len(words) {
					return fmt.Errorf("Match %s has no argument", name)
				}
				arg = words[i]
			}
			if arg == "" && name != "tagged" && name != "command" {
				return fmt.Errorf("Match %s has no argument", name)
			}
			var err error
			// ssh runs no command for a line that is out already.
			if met, err = r.criterion(name, arg, holds); err != nil {
				return err
			}
		}
		holds = holds && met != not
	}
	b.active = holds
	return nil
}

func (r *reader) criterion(name, arg string, holds bool) (bool, error) {
	c := r.c
	switch name {
	case "host":
		return matchList(strings.ToLower(r.hostNow()), arg, true) == 1, nil
	case "originalhost":
		return matchList(strings.ToLower(c.Name), arg, true) == 1, nil
	case "user":
		return matchList(r.userNow(), arg, false) == 1, nil
	case "localuser":
		return matchList(c.local, arg, false) == 1, nil
	case "tagged":
		return matchWord(c.values["tag"], arg), nil
	case "command":
		// The commands of gmux are its own.
		return matchWord("", arg), nil
	case "sessiontype":
		kind := "shell"
		if asked := strings.ToLower(c.values["sessiontype"]); asked == "none" || asked == "subsystem" {
			kind = asked
		}
		return matchList(kind, arg, false) == 1, nil
	case "version":
		return matchList(Version, arg, false) == 1, nil
	case "localnetwork":
		return onNetwork(arg)
	case "exec":
		if !holds {
			return false, nil
		}
		return r.runs(arg)
	}
	return false, fmt.Errorf("the criterion %q is not known here", name)
}

// Version is the release of OpenSSH this package reads a config as. A Match version line sees it.
const Version = "OpenSSH_10.6p2"

// matchWord matches a word that can be missing. Only an empty pattern stands for a missing one.
func matchWord(word, list string) bool {
	if word == "" || list == "" {
		return word == list
	}
	return matchList(word, list, false) == 1
}

// hostNow is the host as the settings read so far give it.
func (r *reader) hostNow() string {
	if r.final {
		return r.c.HostName
	}
	if name := r.c.values["hostname"]; name != "" {
		if host, err := expand(name, map[byte]string{'h': r.c.Name}, false); err == nil {
			return host
		}
	}
	return r.c.Name
}

func (r *reader) userNow() string {
	if name := r.c.values["user"]; name != "" {
		return name
	}
	return r.c.local
}

// sofar are the tokens while the files are read.
func (r *reader) sofar() map[byte]string {
	now := *r.c
	now.HostName, now.User, now.Port = r.hostNow(), r.userNow(), 22
	if port, err := parsePort(r.c.values["port"]); err == nil {
		now.Port = port
	}
	tokens := now.tokens()
	if r.c.values["hostkeyalias"] == "" {
		tokens['k'] = now.HostName
	}
	return tokens
}

// matchExecWait bounds a command of a Match line.
const matchExecWait = 10 * time.Second

// runs reports whether the command of a Match exec succeeds. The user's shell runs it, as it does for ssh.
func (r *reader) runs(command string) (bool, error) {
	line, err := expand(command, r.sofar(), false)
	if err != nil {
		return false, err
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), matchExecWait)
	defer cancel()
	err = pty.Run(exec.CommandContext(ctx, shell, "-c", line))
	var exit *exec.ExitError
	if err == nil {
		return true, nil
	}
	if errors.As(err, &exit) && exit.Exited() {
		return false, nil
	}
	return false, fmt.Errorf("Match exec: %w", err)
}

// onNetwork reports whether an address of this machine is in one of the networks of a list.
func onNetwork(list string) (bool, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false, err
	}
	on := false
	for _, one := range strings.Split(list, ",") {
		one, not := strings.CutPrefix(one, "!")
		network, err := netip.ParsePrefix(one)
		if err != nil {
			return false, err
		}
		for _, addr := range addrs {
			own, err := netip.ParsePrefix(addr.String())
			if err != nil || !network.Contains(own.Addr().Unmap()) {
				continue
			}
			if not {
				return false, nil
			}
			on = true
		}
	}
	return on, nil
}

// MatchPattern reports whether a text matches a pattern with * and ?.
func MatchPattern(text, pattern string) bool {
	for pattern != "" {
		if pattern[0] == '*' {
			pattern = strings.TrimLeft(pattern, "*")
			for i := 0; i <= len(text); i++ {
				if MatchPattern(text[i:], pattern) {
					return true
				}
			}
			return false
		}
		if text == "" || pattern[0] != '?' && pattern[0] != text[0] {
			return false
		}
		text, pattern = text[1:], pattern[1:]
	}
	return text == ""
}

// matchList matches a text with a list of patterns between commas. It is below zero when a pattern with an
// exclamation mark matches, and zero when none matches. lower takes the patterns in lower case.
func matchList(text, list string, lower bool) int {
	if lower {
		list = strings.ToLower(list)
	}
	found := 0
	for _, pattern := range strings.Split(list, ",") {
		pattern, not := strings.CutPrefix(pattern, "!")
		if !MatchPattern(text, pattern) {
			continue
		}
		if not {
			return -1
		}
		found = 1
	}
	return found
}

// MatchName reports whether a host name in lower case matches a list of patterns between commas.
func MatchName(name, list string) bool { return matchList(name, list, true) == 1 }

// expand puts values in place of the % tokens of a text, and with env of its ${NAME} variables.
func expand(text string, tokens map[byte]string, env bool) (string, error) {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '%':
			i++
			if i == len(text) {
				return "", fmt.Errorf("%q ends in a %%", text)
			}
			if text[i] == '%' {
				out.WriteByte('%')
				continue
			}
			value, ok := tokens[text[i]]
			if !ok {
				return "", fmt.Errorf("the token %%%c of %q is not known here", text[i], text)
			}
			out.WriteString(value)
		case env && strings.HasPrefix(text[i:], "${"):
			name, _, closed := strings.Cut(text[i+2:], "}")
			value, set := os.LookupEnv(name)
			if !closed || !set {
				return "", fmt.Errorf("the variable ${%s} of %q is not set", name, text)
			}
			out.WriteString(value)
			i += len("${}") + len(name) - 1
		default:
			out.WriteByte(text[i])
		}
	}
	return out.String(), nil
}
