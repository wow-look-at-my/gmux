// Package pty starts a program on a pseudo-terminal and gives the caller the controlling end.
package pty

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Command says what to start on the terminal.
type Command struct {
	// Path is the program. Args are its arguments, without the program name.
	Path string
	Args []string
	// Argv0 is the name the program sees itself started as. Empty is Path.
	Argv0 string
	// Env is the whole environment of the child.
	Env []string
	// Dir is the working directory. Empty keeps the caller's.
	Dir string
	// Cols and Rows are the size the terminal starts at.
	Cols, Rows int
}

// Pty is a running child and the controlling end of its terminal.
type Pty struct {
	master *os.File
	proc   *os.Process

	done chan struct{}
	// status is valid once done is closed.
	status int

	closeOnce sync.Once
}

// Start opens a terminal at the given size and starts the command on it, as the leader of a new session.
func Start(c Command) (*Pty, error) {
	master, slave, err := Open(c.Cols, c.Rows)
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	p := &Pty{master: master, done: make(chan struct{})}

	cmd := exec.Command(c.Path, c.Args...)
	if c.Argv0 != "" {
		cmd.Args[0] = c.Argv0
	}
	cmd.Env = c.Env
	cmd.Dir = c.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	// Ctty names the child's descriptor, and standard input is the terminal there.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	// A program takes the score its parent has when it starts, so the score is there before its first instruction.
	own := offer(offered)
	err = cmd.Start()
	own()
	if err != nil {
		master.Close()
		return nil, fmt.Errorf("pty: start %s: %w", c.Path, err)
	}
	p.proc = cmd.Process

	go p.wait()
	return p, nil
}

// openTries is how many times Open asks for a terminal that the kernel refuses with ENXIO, and openPause is the
// time between tries.
const (
	openTries = 20
	openPause = 5 * time.Millisecond
)

// openMaster opens the controlling end of a new terminal. A test replaces it.
var openMaster = func() (*os.File, error) {
	return os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
}

// Open opens a terminal of the given size with no program on it. master is the controlling end, and slave the end a
// program uses as its terminal.
func Open(cols, rows int) (master, slave *os.File, err error) {
	master, err = openMaster()
	for try := 1; try < openTries && errors.Is(err, syscall.ENXIO); try++ {
		// ENXIO can pass: a later try opens the terminal, unless the machine is at its limit.
		time.Sleep(openPause)
		master, err = openMaster()
	}
	if err != nil {
		return nil, nil, fmt.Errorf("pty: open the terminal multiplexer device: %w%s", err, inUse())
	}
	name, err := unlock(master)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	slave, err = os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, nil, fmt.Errorf("pty: open %s: %w", name, err)
	}
	// macOS answers ENOTTY to a size set on the controlling end until the other end has been opened.
	if err := SetSize(master, cols, rows); err != nil {
		slave.Close()
		master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

// SetSize tells a terminal its size through its controlling end.
func SetSize(master *os.File, cols, rows int) error { return SetSizePixels(master, cols, rows, 0, 0) }

// SetSizePixels tells a terminal its size in cells and in pixels. Zero pixels is a size nobody knows.
func SetSizePixels(master *os.File, cols, rows, width, height int) error {
	pixels := func(n int) uint16 { return uint16(min(max(n, 0), 1<<16-1)) }
	ws := &unix.Winsize{Col: uint16(max(1, cols)), Row: uint16(max(1, rows)), Xpixel: pixels(width), Ypixel: pixels(height)}
	err := control(master, func(fd int) error { return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, ws) })
	if err != nil {
		return fmt.Errorf("pty: set the terminal size: %w", err)
	}
	return nil
}

// CellSize reads how many pixels one cell of a terminal is. ok is false for a terminal that does not say.
func CellSize(terminal *os.File) (width, height int, ok bool) {
	var ws *unix.Winsize
	err := control(terminal, func(fd int) (err error) {
		ws, err = unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
		return err
	})
	if err != nil || ws.Col == 0 || ws.Row == 0 || ws.Xpixel == 0 || ws.Ypixel == 0 {
		return 0, 0, false
	}
	return int(ws.Xpixel) / int(ws.Col), int(ws.Ypixel) / int(ws.Row), true
}

// control runs fn on the descriptor without taking the file out of the poller.
func control(f *os.File, fn func(fd int) error) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var inner error
	if err := conn.Control(func(fd uintptr) { inner = fn(int(fd)) }); err != nil {
		return err
	}
	return inner
}

func (p *Pty) wait() {
	state, err := p.proc.Wait()
	if err != nil {
		p.status = -1
	} else {
		p.status = state.ExitCode()
	}
	close(p.done)
}

// Adopt takes the controlling end of a terminal that is already open, and the child that runs on it. The child
// must be a child of this process: a process that replaced its own program keeps its children.
func Adopt(fd uintptr, pid int) (*Pty, error) {
	// A descriptor that is not open is a pane that did not come across.
	if _, err := unix.FcntlInt(fd, unix.F_GETFD, 0); err != nil {
		return nil, fmt.Errorf("pty: adopt descriptor %d: %w", fd, err)
	}
	// The descriptor crossed an exec, so it does not close on the next one by itself.
	unix.CloseOnExec(int(fd))
	proc, err := os.FindProcess(pid)
	if err != nil {
		unix.Close(int(fd))
		return nil, fmt.Errorf("pty: adopt process %d: %w", pid, err)
	}
	p := &Pty{master: os.NewFile(fd, "/dev/ptmx"), proc: proc, done: make(chan struct{})}
	go p.wait()
	return p, nil
}

// Inherit gives a copy of the controlling end that stays open when this process replaces its own program. The
// caller closes it when no replacement happens.
func (p *Pty) Inherit() (int, error) {
	fd := -1
	err := control(p.master, func(master int) (err error) {
		fd, err = unix.Dup(master)
		return err
	})
	if err != nil {
		return -1, fmt.Errorf("pty: copy the terminal: %w", err)
	}
	return fd, nil
}

// Interrupt ends the Read that waits for output now, where the host can. hold
// is true.
func (p *Pty) Interrupt(hold bool) {
	var when time.Time
	if hold {
		when = time.Now()
	}
	_ = p.master.SetReadDeadline(when)
}

// Size reads the cells of the terminal.
func (p *Pty) Size() (cols, rows int) {
	_ = control(p.master, func(fd int) error {
		ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
		if err == nil {
			cols, rows = int(ws.Col), int(ws.Row)
		}
		return err
	})
	return cols, rows
}

// ErrInterrupted is what Read reports when Interrupt ended it. The terminal is still open.
var ErrInterrupted = errors.New("pty: the read was interrupted")

// Read reads the child's output. It reports io.EOF once the child has closed the terminal.
func (p *Pty) Read(b []byte) (int, error) {
	n, err := p.master.Read(b)
	if n == 0 && errors.Is(err, os.ErrDeadlineExceeded) {
		return 0, ErrInterrupted
	}
	if err != nil && n == 0 {
		// The kernel answers a read with an I/O error once no process holds the other end.
		return 0, io.EOF
	}
	return n, nil
}

// Write sends input to the child.
func (p *Pty) Write(b []byte) (int, error) { return p.master.Write(b) }

// Resize tells the terminal its size, and the kernel tells the child.
func (p *Pty) Resize(cols, rows, width, height int) error {
	return SetSizePixels(p.master, cols, rows, width, height)
}

// Pid is the child's process id.
func (p *Pty) Pid() int { return p.proc.Pid }

// Done is closed once the child has exited.
func (p *Pty) Done() <-chan struct{} { return p.done }

// ExitCode is the child's exit status, valid once Done is closed. A child a signal ended reports a negative status.
func (p *Pty) ExitCode() int { return p.status }

// Close hangs the terminal up, which ends a child that still runs, and releases the descriptor.
func (p *Pty) Close() error {
	var err error
	p.closeOnce.Do(func() {
		// Closing the controlling end sends the hangup to the session. A child that ignores it is killed.
		err = p.master.Close()
		select {
		case <-p.done:
		default:
			_ = p.proc.Signal(syscall.SIGHUP)
		}
	})
	return err
}

// Kill ends the child without waiting for it to honour a hangup.
func (p *Pty) Kill() { _ = p.proc.Kill() }

// Foreground is the process group now in the foreground of the terminal: the shell at a prompt, or the job it runs.
func (p *Pty) Foreground() (int, error) {
	var pgrp int
	err := control(p.master, func(fd int) error {
		var err error
		pgrp, err = unix.IoctlGetInt(fd, unix.TIOCGPGRP)
		return err
	})
	return pgrp, err
}

// Process describes one process of the host.
type Process struct {
	// Name is the short command name.
	Name string
	// Dir is the working directory.
	Dir string
}

// Describe reads a process's name and working directory. A process that is gone reports an error.
func Describe(pid int) (Process, error) {
	if onDarwin {
		return describeDarwin(pid)
	}
	return describeLinux(pid)
}

// describeLinux reads the proc filesystem.
func describeLinux(pid int) (Process, error) {
	root := "/proc/" + strconv.Itoa(pid)
	name, err := os.ReadFile(root + "/comm")
	if err != nil {
		return Process{}, err
	}
	dir, err := os.Readlink(root + "/cwd")
	if err != nil {
		return Process{}, err
	}
	return Process{Name: strings.TrimSpace(string(name)), Dir: dir}, nil
}
