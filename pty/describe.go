// describe.go holds Describe and Args. Both ask the kernel from inside this process. The server asks for each pane
// every second, and a program started for each question slows the whole machine.

package pty

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Process describes one process of the host.
type Process struct {
	// Name is the short command name.
	Name string
	// Dir is the working directory. It is empty for a process whose owner alone may read it.
	Dir string
}

// Describe reads a process's name and working directory. A process that is gone reports an error.
func Describe(pid int) (Process, error) {
	name, err := processName(pid)
	if err != nil {
		return Process{}, err
	}
	// The runtime answers this link on macOS with proc_pidinfo.
	dir, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
	if err != nil && !errors.Is(err, fs.ErrPermission) {
		return Process{}, err
	}
	return Process{Name: name, Dir: dir}, nil
}

func processName(pid int) (string, error) {
	if !onDarwin {
		name, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
		return strings.TrimSpace(string(name)), err
	}
	// A program can name itself through its first argument. A login shell's starts with a dash.
	if args, err := Args(pid); err == nil {
		if name := strings.TrimPrefix(filepath.Base(strings.TrimSpace(args[0])), "-"); name != "" && name != "." {
			return name, nil
		}
	}
	// The kernel tells the arguments of another user's process to nobody else, and its short name to everybody.
	info, _ := sysctl(ctlKern, kernProc, kernProcPid, uint32(pid))
	if name := kinfoName(info, pid); name != "" {
		return name, nil
	}
	return "", fmt.Errorf("pty: no process %d", pid)
}

// Args reads the arguments a process was started with. A process that is gone reports an error.
func Args(pid int) ([]string, error) {
	var args []string
	if onDarwin {
		raw, _ := sysctl(ctlKern, kernProcArgs2, uint32(pid))
		args = procArgs(raw)
	} else {
		raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		if err != nil {
			return nil, err
		}
		// The kernel ends each argument with a zero byte.
		if text := strings.TrimRight(string(raw), "\x00"); text != "" {
			args = strings.Split(text, "\x00")
		}
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("pty: process %d has no arguments", pid)
	}
	return args, nil
}

// The sysctl names of a process, from XNU's sys/sysctl.h.
const (
	ctlKern       = 1
	kernProc      = 14
	kernProcPid   = 1
	kernProcArgs2 = 49
)

// The places of the process id and the short name in XNU's struct kinfo_proc, and the struct's size.
const (
	kinfoSize    = 648
	kinfoPid     = 40
	kinfoComm    = 243
	kinfoCommEnd = 260
)

// kinfoName is the short name in a kinfo_proc. It is empty when the bytes are not those of the process.
func kinfoName(raw []byte, pid int) string {
	if len(raw) < kinfoSize || int(binary.LittleEndian.Uint32(raw[kinfoPid:])) != pid {
		return ""
	}
	name, _, _ := strings.Cut(string(raw[kinfoComm:kinfoCommEnd]), "\x00")
	return name
}

// procArgs reads the arguments out of KERN_PROCARGS2: their count, the path of the program, zero bytes, the
// arguments and then the environment. A zero byte ends each text.
func procArgs(raw []byte) []string {
	if len(raw) < 4 {
		return nil
	}
	count := int(binary.LittleEndian.Uint32(raw))
	_, rest, _ := strings.Cut(string(raw[4:]), "\x00")
	rest = strings.TrimLeft(rest, "\x00")
	var args []string
	for len(args) < count && rest != "" {
		var arg string
		arg, rest, _ = strings.Cut(rest, "\x00")
		args = append(args, arg)
	}
	return args
}
