// inuse.go holds inUse.

package pty

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// inUse says how many terminals the machine has open and how many it allows, for the error of a terminal that
// did not open. A machine at its limit opens no more. It is empty where the machine does not say.
func inUse() string {
	var used, limit string
	if onDarwin {
		// macOS has a device for each open terminal, and says its limit through sysctl.
		open, _ := filepath.Glob("/dev/ttys[0-9]*")
		used = strconv.Itoa(len(open))
		out, _ := exec.Command("/usr/sbin/sysctl", "-n", "kern.tty.ptmx_max").Output()
		limit = strings.TrimSpace(string(out))
	} else {
		used, limit = read("/proc/sys/kernel/pty/nr"), read("/proc/sys/kernel/pty/max")
	}
	if used == "" || limit == "" {
		return ""
	}
	return ": " + used + " of the " + limit + " terminals this machine allows are open"
}

func read(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}
