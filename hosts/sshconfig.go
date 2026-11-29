// sshconfig.go reads the host names an ssh config file names, for the list a user picks a host from.

package hosts

import (
	"bufio"
	"github.com/wow-look-at-my/go-containers/set"
	"os"
	"path/filepath"
	"strings"
)

// includeDepth bounds how deep Include lines are followed.
const includeDepth = 4

// SSHConfigHosts returns the names the Host lines of an ssh config file give, in order, with no pattern. A file
// that does not exist names none.
func SSHConfigHosts(path string) []string {
	var names []string
	seen := set.New[string]()
	readSSHConfig(path, filepath.Dir(path), 0, func(name string) {
		if !seen.Contains(name) {
			seen.Add(name)
			names = append(names, name)
		}
	})
	return names
}

func readSSHConfig(path, base string, depth int, add func(string)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		keyword, args := sshConfigLine(scan.Text())
		switch strings.ToLower(keyword) {
		case "host":
			for _, name := range args {
				if !strings.ContainsAny(name, "*?!") {
					add(name)
				}
			}
		case "include":
			if depth >= includeDepth {
				continue
			}
			for _, pattern := range args {
				if !filepath.IsAbs(pattern) && !strings.HasPrefix(pattern, "~") {
					pattern = filepath.Join(base, pattern)
				}
				pattern = expandHome(pattern)
				matches, _ := filepath.Glob(pattern)
				for _, match := range matches {
					readSSHConfig(match, base, depth+1, add)
				}
			}
		}
	}
}

// sshConfigLine splits one line of an ssh config into its keyword and its arguments. A keyword ends at white space
// or at an equals sign, and a double-quoted argument keeps its spaces.
func sshConfigLine(line string) (string, []string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", nil
	}
	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return line, nil
	}
	keyword := line[:end]
	rest := strings.TrimLeft(line[end:], " \t")
	rest = strings.TrimLeft(strings.TrimPrefix(rest, "="), " \t")
	var args []string
	for rest != "" {
		if rest[0] == '"' {
			closing := strings.IndexByte(rest[1:], '"')
			if closing < 0 {
				args = append(args, rest[1:])
				break
			}
			args = append(args, rest[1:closing+1])
			rest = strings.TrimLeft(rest[closing+2:], " \t")
			continue
		}
		end := strings.IndexAny(rest, " \t")
		if end < 0 {
			args = append(args, rest)
			break
		}
		args = append(args, rest[:end])
		rest = strings.TrimLeft(rest[end:], " \t")
	}
	return keyword, args
}

func expandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}

// DefaultSSHConfig is the user's own ssh config file.
func DefaultSSHConfig() string { return expandHome("~/.ssh/config") }
