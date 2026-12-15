// args.go holds Args.

package pty

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Args reads the arguments a process was started with. A process that is gone reports an error.
func Args(pid int) ([]string, error) {
	if onDarwin {
		return argsDarwin(pid)
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return nil, err
	}
	// The kernel ends each argument with a zero byte.
	text := strings.TrimRight(string(raw), "\x00")
	if text == "" {
		return nil, fmt.Errorf("pty: process %d has no arguments", pid)
	}
	return strings.Split(text, "\x00"), nil
}

// argsDarwin asks ps, which joins the arguments with spaces.
func argsDarwin(pid int) ([]string, error) {
	id := strconv.Itoa(pid)
	out, err := exec.Command("/bin/ps", "-o", "args=", "-p", id).Output()
	if err != nil {
		return nil, fmt.Errorf("pty: ps -p %s: %w", id, err)
	}
	args := strings.Fields(string(out))
	if len(args) == 0 {
		return nil, fmt.Errorf("pty: ps -p %s: no process", id)
	}
	return args, nil
}
