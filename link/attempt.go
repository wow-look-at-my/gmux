// attempt.go holds one attempt: one run of the transport process, from its start until it is gone.

package link

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
	"golang.org/x/sys/unix"
)

const (
	// tailMax is how much of the transport's raw terminal output an attempt keeps for Classify and the message.
	tailMax = 4 << 10
	// exitGrace is how long the transport or the driver gets to end by itself once the other one ended.
	exitGrace = 100 * time.Millisecond
	// drainGrace is how long the console reads output still in the terminal once the transport is gone.
	drainGrace = 200 * time.Millisecond
	// killGrace is how long a transport has to honour SIGTERM before SIGKILL.
	killGrace = 500 * time.Millisecond
)

// attempt is one run of the transport.
type attempt struct {
	link *Link
	// prev is the attempt before this. This starts its process once prev is gone.
	prev     *attempt
	ctx      context.Context
	cancel   context.CancelFunc
	finished chan struct{}

	// The link's lock guards these.
	up, wrote, running bool
	// status is what the transport exited with by itself, else minus one.
	status int
	// again is set when the driver asked for the next attempt at once.
	again bool
	pid   int
	tail  []byte

	inMu     sync.Mutex
	in       []byte
	inSignal chan struct{}
}

// run waits for the attempt before, runs the transport, and reports how it ended.
func (a *attempt) run() {
	defer a.link.attempts.Done()
	defer close(a.finished)
	if a.prev != nil {
		select {
		case <-a.prev.finished:
		case <-a.ctx.Done():
			return
		}
	}
	if a.ctx.Err() != nil {
		return
	}
	failure, message := a.connect()
	a.link.finish(a, failure, message)
}

// connect runs the transport and its driver until the connection ends, cleans up, and says why it ended.
func (a *attempt) connect() (Failure, string) {
	l := a.link
	transport := l.o.Transport
	leave := func() {}
	// A try that a connection there is already carries signs in nowhere, so it takes no turn.
	rides := l.o.Gate != nil && !l.walks.Load() && l.carried(a.ctx)
	if !rides && l.o.Gate != nil {
		if leave = l.o.Gate.Enter(a.ctx); leave == nil {
			return None, ""
		}
		defer func() {
			if !l.isUp(a) && a.ctx.Err() == nil {
				l.o.Gate.missed()
			}
			leave()
		}()
	}
	// A ride that does not come up is followed by a try with a turn and a sign-in of its own.
	l.walks.Store(rides)
	command := l.o.Driver.Command()
	var begin func() (*proc, error)
	native := transport.Native.Live()
	l.console.separate()
	if !rides && transport.Native != nil {
		err := a.signIn(transport)
		if native = err == nil; !native && !errors.Is(err, errProgram) {
			if a.ctx.Err() != nil {
				return None, ""
			}
			return nativeFailure(err)
		}
	}
	if native {
		begin = func() (*proc, error) { return startNative(transport.Native, remoteLine(command)) }
	} else if rides && transport.Master != "" {
		begin = func() (*proc, error) {
			ctx, cancel := context.WithTimeout(a.ctx, l.o.Patience)
			defer cancel()
			return startOnMaster(ctx, transport.Master, remoteLine(command))
		}
	} else {
		// This goroutine holds no lock, so it can ask ssh what its config says.
		transport = transport.resolved()
		transport.Ready()
		argv := transport.Command(command)
		if len(argv) == 0 {
			return Unknown, fmt.Sprintf("no command for the transport %q", l.o.Transport.Kind)
		}
		begin = func() (*proc, error) { return start(argv, l.awaitExit) }
	}
	p, err := begin()
	if err != nil {
		if rides {
			return Network, "the connection that carried the link is gone"
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return Missing, cut(err.Error())
		}
		return Unknown, cut(err.Error())
	}
	l.mu.Lock()
	a.running, a.pid = true, p.pid()
	l.mu.Unlock()

	readDone := make(chan struct{})
	go a.read(p.master, readDone)
	stopWrite, writeDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(writeDone)
		a.write(p, stopWrite)
	}()
	dctx, dcancel := context.WithCancel(a.ctx)
	defer dcancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- l.o.Driver.Run(dctx, p.in, p.stdin, func() {
			l.up(a)
			leave()
		})
	}()

	patience := time.NewTimer(l.o.Patience)
	defer patience.Stop()
	var (
		runErr                     error
		runEnded, exited, noAnswer bool
	)
wait:
	for {
		select {
		case <-p.exited:
			exited = true
			break wait
		case runErr = <-runDone:
			runEnded = true
			break wait
		case <-a.ctx.Done():
			break wait
		case <-patience.C:
			// A transport that wrote something may be waiting for the user, who has
			// all the time they need.
			if l.quiet(a) && !l.signsIn(a) {
				noAnswer = true
				break wait
			}
		}
	}
	stopped := a.ctx.Err() != nil
	if !stopped && runEnded && !exited {
		// A driver that stopped can mean the transport is on its way out, with a status of its own.
		select {
		case <-p.exited:
			exited = true
		case <-time.After(exitGrace):
		}
	}
	if !stopped && exited && !runEnded {
		// The driver reads what the transport wrote before it exited.
		select {
		case runErr = <-runDone:
			runEnded = true
		case <-time.After(exitGrace):
		}
	}
	protocol := runEnded && runErr != nil && !exited && !p.in.ended.Load() && (l.isUp(a) || p.in.traffic.Load())
	// A driver that ended with the transport may know what the remote command said on its output.
	var said string
	if !stopped && runEnded && runErr != nil {
		said = cut(strings.Join(strings.Fields(runErr.Error()), " "))
	}

	dcancel()
	close(stopWrite)
	if !exited {
		p.stop()
	}
	<-p.exited
	select {
	case <-readDone:
	case <-time.After(drainGrace):
	}
	l.mu.Lock()
	a.running = false
	if exited {
		a.status = p.status
	}
	l.mu.Unlock()
	p.master.Close()
	<-readDone
	<-writeDone
	l.mu.Lock()
	tail := append([]byte(nil), a.tail...)
	l.mu.Unlock()
	p.stdin.Close()
	p.stdout.Close()
	if !runEnded {
		runErr = <-runDone
	}

	line := lastLine(tail)
	switch {
	case stopped:
		return None, ""
	case p.waitErr != nil:
		return Unknown, cut("wait for the transport: " + p.waitErr.Error())
	case noAnswer:
		return Network, "no answer"
	case protocol && !errors.Is(runErr, ErrAgain):
		return Protocol, said
	case l.isUp(a) && errors.Is(runErr, ErrAgain):
		l.mu.Lock()
		a.again = true
		l.mu.Unlock()
		return None, ""
	case l.isUp(a):
		// A connection that worked and then ended is a network failure.
		return Network, or(line, "the connection ended")
	}
	if rides {
		// The next try takes its turn and signs in.
		return Network, "the connection that carried the link is gone"
	}
	failure := Classify(p.status, string(tail)+"\n"+said)
	return failure, or(line, or(said, failureText(failure, p.status)))
}

// masterCheckWait bounds the question to a control master of whether it runs.
const masterCheckWait = 5 * time.Second

const (
	// signInNotice is what the console says of an ssh that signs in and writes nothing.
	signInNotice = "gmux: ssh has not answered yet. It may wait for the host,\r\n" +
		"or for a touch of a security key. Ctrl-C starts it again."
	// signInMessage is the state's line for the same.
	signInMessage = "ssh has not answered: it may wait for a security key"
)

// signsIn reports whether the silent transport of an attempt is an ssh that
// makes a connection of its own. No control master carries it, so ssh signs
// in. The console then says that ssh may wait for the user, and the link
// waits with it.
func (l *Link) signsIn(a *attempt) bool {
	t := l.o.Transport
	if t.Kind != "ssh" {
		return false
	}
	ctx, cancel := context.WithTimeout(a.ctx, masterCheckWait)
	defer cancel()
	if t.MasterRuns(ctx) {
		return false
	}
	l.maySignIn(a)
	return true
}

// maySignIn says on the console and in the state that a silent sign-in may wait for the user.
func (l *Link) maySignIn(a *attempt) {
	l.console.separate()
	l.console.write([]byte(signInNotice + "\r\n"))
	l.mu.Lock()
	defer l.unlock()
	if l.cur == a && l.state.Phase == Connecting && !l.state.Prompt {
		s := l.state
		s.Prompt, s.Message = true, signInMessage
		l.setLocked(s)
	}
}

// failureText is the message of a failure the transport wrote nothing about.
func failureText(f Failure, status int) string {
	switch f {
	case Network:
		return "the host was out of reach"
	case Auth:
		return "the host refused the sign-in"
	case Missing:
		return "the remote command was not found"
	}
	return fmt.Sprintf("the transport exited with status %d", status)
}

func or(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}

// read feeds the transport's terminal to the console until the terminal closes.
func (a *attempt) read(master *os.File, done chan<- struct{}) {
	defer close(done)
	buf := make([]byte, 16<<10)
	for {
		n, err := master.Read(buf)
		if n > 0 {
			a.link.console.write(buf[:n])
			a.link.wrote(a, buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// write sends what the user typed to the transport's terminal. Typing goes through a queue so that no caller waits
// on a transport that does not read.
func (a *attempt) write(p *proc, stop <-chan struct{}) {
	for {
		select {
		case <-a.inSignal:
		case <-stop:
			return
		}
		for {
			a.inMu.Lock()
			pending := a.in
			a.in = nil
			a.inMu.Unlock()
			if len(pending) == 0 {
				break
			}
			if p.ride != nil {
				// No program here reads the console. Ctrl-C ends the session, as it ends an ssh.
				if bytes.IndexByte(pending, ctrlC) >= 0 {
					p.ride.close()
				}
				continue
			}
			if _, err := p.master.Write(pending); err != nil {
				return
			}
		}
	}
}

// queue holds bytes for the transport's terminal.
func (a *attempt) queue(b []byte) {
	a.inMu.Lock()
	a.in = append(a.in, b...)
	a.inMu.Unlock()
	select {
	case a.inSignal <- struct{}{}:
	default:
	}
}

// ctrlC is what the console gets for that key.
const ctrlC = 3

// carried is a session on a connection there is already.
type carried interface {
	// wait returns the status of the session's command once it is over.
	wait() int
	close()
}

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
		r, err := startRide(ctx, socket, line, [3]*os.File{stdin, stdout, console})
		if err != nil {
			return err
		}
		p.ride = r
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
