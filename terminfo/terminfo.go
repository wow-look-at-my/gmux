// Package terminfo holds the terminfo entry of a gmux pane, and puts it where a program in a pane finds it.
package terminfo

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/wow-look-at-my/go-tmux/vt"
)

// Name is the terminal type the entry describes.
const Name = vt.Name

// Source is the entry as tic reads it.
//
//go:embed gmux.terminfo
var Source string

// Install compiles the entry into the user's terminfo database with tic. It returns the name to export as TERM.
// A host with no tic, or no xterm-256color entry to build on, gets an error that says so.
func Install() (string, error) {
	tic, err := exec.LookPath("tic")
	if err != nil {
		return "", fmt.Errorf("tic is not installed: %w", err)
	}
	dir, err := os.MkdirTemp("", "gmux-terminfo")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "gmux.terminfo")
	if err := os.WriteFile(path, []byte(Source), 0o600); err != nil {
		return "", err
	}
	// The -x flag keeps the capabilities that are no part of the standard.
	if out, err := exec.Command(tic, "-x", path).CombinedOutput(); err != nil {
		return "", fmt.Errorf("tic: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return Name, nil
}
