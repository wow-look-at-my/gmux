// proc.go holds the running transport of an attempt: a process, or a session on a connection there is already.

package link

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/sshmux"
	"github.com/wow-look-at-my/go-tmux/pty"
	"golang.org/x/sys/unix"
)

// ctrlC is what the console gets for that key.
const ctrlC = 3

// carried is a session on a connection there is already.
type carried interface {
	// wait returns the status of the session's command once it is over.
	wait() int
	close()
}

// ridden is a session on the control master of gmux.
type ridden struct{ *sshmux.Session }

func (r ridden) wait() int { return r.Wait() }
func (r ridden) close()    { r.Close() }

// proc is a running transport: a process, or a session on a connection there is already.
type proc struct {
	// cmd is the process. A session has none, and has ride.
	cmd  *exec.Cmd
	ride carried
	// kept is set for a session that uses its ends of the pipes and the terminal in this process, until it is over.
	kept   bool
	theirs func()
	// master is the console end of the transport's terminal.
	master *os.File
	// stdin is the transport's input and stdout its output. in reads stdout for the driver.
	stdin, stdout *os.File
	in            *watched

	// awaitExit returns once the leader has exited and is not reaped yet.
	awaitExit func(pid int) error

	exited chan struct{}
	// status and waitErr are valid once exited is closed. waitErr is why the host could not wait for the leader.
	status  int
	waitErr error
	// reaped is set before the leader is reaped. Its process id is free after the reap, so nothing signals it.
	reapMu sync.Mutex
	reaped bool
}

// start runs argv with pipes for its input and output, and a terminal of its own for everything else.
func start(argv []string, awaitExit func(pid int) error) (*proc, error) {
	return wire(func(p *proc, stdin, stdout, console *os.File) error {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, console
		// The child leads a session whose terminal is the console. Ctty names the child's standard error.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 2}
		p.cmd, p.awaitExit = cmd, awaitExit
		return pty.Begin(cmd)
	})
}

// startOnMaster runs a line of the host's shell in a session on a control master.
func startOnMaster(ctx context.Context, socket, line string) (*proc, error) {
	return wire(func(p *proc, stdin, stdout, console *os.File) error {
		r, err := sshmux.Start(ctx, socket, sshmux.Command{Line: line, Files: [3]*os.File{stdin, stdout, console}})
		if err != nil {
			return err
		}
		p.ride = ridden{r}
		return nil
	})
}

// wire makes the pipes and the terminal of a transport, and gives begin the ends of the transport.
func wire(begin func(p *proc, stdin, stdout, console *os.File) error) (*proc, error) {
	master, slave, err := pty.Open(consoleCols, consoleRows)
	if err != nil {
		return nil, err
	}
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		slave.Close()
		master.Close()
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		slave.Close()
		master.Close()
		stdinR.Close()
		stdinW.Close()
		return nil, err
	}

	p := &proc{master: master, stdin: stdinW, stdout: stdoutR, in: &watched{r: stdoutR}, exited: make(chan struct{})}
	p.theirs = func() {
		stdinR.Close()
		stdoutW.Close()
		slave.Close()
	}
	if err := begin(p, stdinR, stdoutW, slave); err != nil {
		p.theirs()
		master.Close()
		stdinW.Close()
		stdoutR.Close()
		return nil, err
	}
	if !p.kept {
		p.theirs()
	}
	go p.wait()
	return p, nil
}

// pid is the process of the transport. A session on a control master has none here.
func (p *proc) pid() int {
	if p.cmd == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// awaitExit returns once the process has exited, and leaves it a zombie. An error means the host cannot tell.
func awaitExit(pid int) error {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if err != unix.EINTR {
			return err
		}
	}
}

// wait reaps the leader and records its status.
func (p *proc) wait() {
	if p.ride != nil {
		p.status = p.ride.wait()
		if p.kept {
			p.theirs()
		}
		close(p.exited)
		return
	}
	// The leader stays a zombie until it is reaped below, so its process group cannot be another's meanwhile.
	waitErr := p.awaitExit(p.cmd.Process.Pid)
	p.reapMu.Lock()
	if waitErr != nil {
		// Nothing tells when the leader exits, so the group ends now, while the leader is not reaped.
		p.waitErr = waitErr
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	}
	p.reaped = true
	p.reapMu.Unlock()
	err := p.cmd.Wait()
	var exit *exec.ExitError
	switch {
	case err == nil:
		p.status = 0
	case errors.As(err, &exit):
		p.status = exit.ExitCode()
	default:
		p.status = -1
	}
	close(p.exited)
}

// signal sends sig to the transport's process group while its leader is not reaped.
func (p *proc) signal(sig syscall.Signal) {
	if p.ride != nil {
		p.ride.close()
		return
	}
	p.reapMu.Lock()
	defer p.reapMu.Unlock()
	if !p.reaped {
		_ = syscall.Kill(-p.cmd.Process.Pid, sig)
	}
}

// stop ends the transport's process group: SIGTERM, then SIGKILL when it does not go. It returns once the leader is
// reaped.
func (p *proc) stop() {
	p.signal(syscall.SIGTERM)
	select {
	case <-p.exited:
	case <-time.After(killGrace):
		p.signal(syscall.SIGKILL)
		<-p.exited
	}
}

// watched reads the transport's output for the driver, and records whether anything came and whether it ended.
type watched struct {
	r              io.Reader
	traffic, ended atomic.Bool
}

func (w *watched) Read(b []byte) (int, error) {
	n, err := w.r.Read(b)
	if n > 0 {
		w.traffic.Store(true)
	}
	if err != nil {
		w.ended.Store(true)
	}
	return n, err
}
