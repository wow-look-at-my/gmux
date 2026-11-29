// Package terminfo gives a pane's programs a terminal type that every host has, and adds to its entry. That
// terminfo is on this host only, the capabilities a pane has past it.
package terminfo

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/wow-look-at-my/go-tmux/vt"
)

// Name is the terminal type of a pane.
const Name = vt.Name

// extras holds the capabilities a pane has past the entry of a host, one to a line.
//
//go:embed extras.terminfo
var extras string

// Install builds the richer entry in the user's cache and returns its directory. A pane that names the directory
// in TERMINFO reads the richer entry under the name every host knows.
func Install() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "gmux", "terminfo")
	if err := Build(dir); err != nil {
		return "", err
	}
	return dir, nil
}

// Build compiles the host's own entry for Name, with gmux's capabilities added, into a directory. A host with no
// infocmp, no tic, or no entry for Name gets an error that says so.
func Build(dir string) error {
	infocmp, err := exec.LookPath("infocmp")
	if err != nil {
		return fmt.Errorf("infocmp is not installed: %w", err)
	}
	tic, err := exec.LookPath("tic")
	if err != nil {
		return fmt.Errorf("tic is not installed: %w", err)
	}
	// Read the host's own entry, not one an earlier server built.
	read := exec.Command(infocmp, "-x", Name)
	read.Env = without(os.Environ(), "TERMINFO")
	base, err := read.Output()
	if err != nil {
		return fmt.Errorf("infocmp %s: %w%s", Name, err, stderrOf(err))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// tic writes beside the directory, on the same file system, so each compiled file moves into place whole.
	work, err := os.MkdirTemp(filepath.Dir(dir), "terminfo-build")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	path := filepath.Join(work, "entry.terminfo")
	if err := os.WriteFile(path, []byte(Source(string(base))), 0o600); err != nil {
		return err
	}
	compiled := filepath.Join(work, "compiled")
	if err := os.Mkdir(compiled, 0o700); err != nil {
		return err
	}
	// The -x flag keeps the capabilities that are no part of the standard.
	if out, err := exec.Command(tic, "-x", "-o", compiled, path).CombinedOutput(); err != nil {
		return fmt.Errorf("tic: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return moveInto(compiled, dir)
}

// moveInto moves every file under one directory to the same place under
// another. A program that reads an entry while a server builds it again gets
// the file or the new one, never a part of one.
func moveInto(from, to string) error {
	moved := 0
	err := filepath.WalkDir(from, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		moved++
		return os.Rename(path, target)
	})
	if err == nil && moved == 0 {
		return errors.New("tic compiled no entry")
	}
	return err
}

// Source is the text of the richer entry: a host's entry as infocmp prints it. Then each capability of gmux's
// that the host's entry does not have.
func Source(base string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(base, "\n"), "\n") {
		if !strings.HasPrefix(line, "#") {
			b.WriteString(line + "\n")
		}
	}
	entry := b.String()
	for _, line := range strings.Split(extras, "\n") {
		capability := strings.TrimSpace(line)
		if capability == "" || strings.HasPrefix(capability, "#") {
			continue
		}
		name, _, _ := strings.Cut(capability, "=")
		if has(entry, name) {
			continue
		}
		b.WriteString("\t" + capability + ",\n")
	}
	return b.String()
}

// has reports whether an entry's text sets a capability.
func has(entry, name string) bool {
	for from := 0; ; {
		i := strings.Index(entry[from:], name)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		// A name stands after a blank or a comma, and before its value, its cancel mark or the next comma.
		if start > 0 && strings.IndexByte(" \t\n,", entry[start-1]) >= 0 && end < len(entry) && strings.IndexByte("=#@,", entry[end]) >= 0 {
			return true
		}
		from = start + 1
	}
}

// without is an environment with one variable taken out.
func without(env []string, name string) []string {
	var out []string
	for _, entry := range env {
		if !strings.HasPrefix(entry, name+"=") {
			out = append(out, entry)
		}
	}
	return out
}

// stderrOf is what a failed command wrote to its error stream, for the message.
func stderrOf(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return ": " + strings.TrimSpace(string(exit.Stderr))
	}
	return ""
}
