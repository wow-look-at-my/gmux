// process.go holds a helper that runs, and the messages to and from it. The length of a message stands before it.

package sshhelper

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
)

const (
	// maxMessage is the longest message ssh takes from a helper.
	maxMessage = 256 * 1024
	// endWait is how long a helper has to end after its input is closed.
	endWait = 5 * time.Second
	// maxSaid is how much of the end of a helper's standard error is kept.
	maxSaid = 8 * 1024
)

// process is one helper that runs, in a session of its own.
type process struct {
	name    string
	ctx     context.Context
	in, out *os.File
	said    errorText
	kill    context.CancelFunc
	unwatch func() bool
	// ended is closed when the helper is over, and state then says how.
	ended chan struct{}
	state error
}

// start starts a helper. It ends when ctx is done. files are its descriptors after the standard ones.
func start(ctx context.Context, path string, args []string, files ...*os.File) (*process, error) {
	running, kill := context.WithCancel(ctx)
	p := &process{name: filepath.Base(path), ctx: ctx, kill: kill, ended: make(chan struct{})}
	cmd := exec.CommandContext(running, path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	cmd.Stderr = &p.said
	cmd.ExtraFiles = files

	stdin, in, err := os.Pipe()
	if err != nil {
		kill()
		return nil, fmt.Errorf("%s: %w", p.name, err)
	}
	out, stdout, err := os.Pipe()
	if err != nil {
		kill()
		return nil, fmt.Errorf("%s: %w", p.name, errors.Join(err, stdin.Close(), in.Close()))
	}
	cmd.Stdin, cmd.Stdout = stdin, stdout
	p.in, p.out = in, out
	err = pty.Begin(cmd)
	stdin.Close()
	stdout.Close()
	if err != nil {
		kill()
		in.Close()
		out.Close()
		return nil, fmt.Errorf("%s: %w", p.name, err)
	}
	// A program the helper started can still hold the pipes, so a read ends with ctx and not with the helper.
	p.unwatch = context.AfterFunc(running, p.closePipes)
	go func() {
		p.state = cmd.Wait()
		close(p.ended)
	}()
	return p, nil
}

func (p *process) closePipes() {
	p.in.Close()
	p.out.Close()
}

// send writes one message.
func (p *process) send(message []byte) error {
	framed := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(message)), uint32(len(message)))
	_, err := p.in.Write(append(framed, message...))
	return err
}

// receive reads one message.
func (p *process) receive() ([]byte, error) {
	var size [4]byte
	if _, err := io.ReadFull(p.out, size[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 || n > maxMessage {
		return nil, fmt.Errorf("a message of %d bytes", n)
	}
	message := make([]byte, n)
	if _, err := io.ReadFull(p.out, message); err != nil {
		return nil, err
	}
	return message, nil
}

// ask sends one message and reads its answer.
func (p *process) ask(message []byte) ([]byte, error) {
	if err := p.send(message); err != nil {
		return nil, p.fail(err)
	}
	answer, err := p.receive()
	if err != nil {
		return nil, p.fail(err)
	}
	return answer, nil
}

// end closes the input of the helper, waits for it, and returns how it ended. One that does not end is killed.
func (p *process) end() error {
	p.in.Close()
	killed := false
	timer := time.NewTimer(endWait)
	defer timer.Stop()
	select {
	case <-p.ended:
	case <-timer.C:
		killed = true
		p.kill()
		<-p.ended
	}
	p.unwatch()
	p.kill()
	p.closePipes()
	if killed || errors.Is(p.state, exec.ErrWaitDelay) {
		return nil
	}
	return p.state
}

// fail ends the helper and returns the error of a request it did not answer well.
func (p *process) fail(cause error) error {
	state := p.end()
	if err := p.ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", p.name, err)
	}
	gone := errors.Is(cause, io.EOF) || errors.Is(cause, io.ErrUnexpectedEOF) || errors.Is(cause, syscall.EPIPE)
	if gone && state != nil {
		cause = fmt.Errorf("the helper ended before it answered: %w", state)
	} else if gone {
		cause = errors.New("the helper ended before it answered")
	}
	return p.explain(cause)
}

// unreadable is fail for an answer with the wrong fields.
func (p *process) unreadable(cause error) error {
	return p.fail(fmt.Errorf("the answer is not readable: %w", cause))
}

// explain adds what the helper wrote to its standard error.
func (p *process) explain(cause error) error {
	if said := p.said.String(); said != "" {
		return fmt.Errorf("%s: %w: %s", p.name, cause, said)
	}
	return fmt.Errorf("%s: %w", p.name, cause)
}

// errorText keeps the end of what a helper writes to its standard error.
type errorText struct {
	mu   sync.Mutex
	text []byte
}

func (e *errorText) Write(p []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.text = append(e.text, p...)
	if extra := len(e.text) - maxSaid; extra > 0 {
		e.text = append([]byte(nil), e.text[extra:]...)
	}
	return len(p), nil
}

// String is the text as one line, without the debug lines of a helper that runs with -v.
func (e *errorText) String() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var kept []string
	for line := range strings.Lines(string(e.text)) {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "debug") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "; ")
}
