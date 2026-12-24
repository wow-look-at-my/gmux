// once.go holds a one-shot command: one remote command through the transport, with no terminal and no link.

package link

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
)

// onceWaitDelay is how long a one-shot command's pipes may stay open after its process group got SIGKILL.
const onceWaitDelay = time.Second

// OnceError is why a one-shot command failed.
type OnceError struct {
	Failure Failure
	Status  int
	// Stderr is what the command wrote on its standard error.
	Stderr string
	// Message is one short line for the user.
	Message string
}

func (e *OnceError) Error() string { return e.Message }

// noTouch takes the keys of a security key out of a sign-in. Each use of such a key waits for a touch.
var noTouch = []string{"-o", "PubkeyAcceptedKeyTypes=-sk-*"}

// NoTouch is the transport for a command nobody asked for. An "ssh" transport then signs in with no key that
// waits for a touch.
func (t Transport) NoTouch() Transport {
	if t.Kind == "ssh" {
		t.noTouch = true
		t.Options = append(append([]string(nil), noTouch...), t.Options...)
	}
	return t
}

// Once runs one command on the host and returns what it wrote on its standard output. input goes to its standard
// input. It never waits for a person. The command has no controlling terminal, and ssh runs in batch mode, so a
// password or a host key question fails at once. A command that does not end before ctx is done is killed.
func (t Transport) Once(ctx context.Context, remote []string, input string) (string, error) {
	if t.Native != nil {
		if out, err := t.nativeOnce(ctx, remote, input, true); !errors.Is(err, errProgram) {
			return out, err
		}
	}
	once := t.resolved()
	if t.Kind == "ssh" {
		once.Options = append(append([]string(nil), t.Options...), "-o", "BatchMode=yes")
	}
	once.Ready()
	argv := once.Command(remote)
	if len(argv) == 0 {
		return "", &OnceError{Failure: Unknown, Status: -1, Message: fmt.Sprintf("no command for the transport %q", t.Kind)}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(input), &stdout, &stderr
	// A session of its own has no controlling terminal, so nothing it starts can ask the user a question.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = onceWaitDelay
	err := pty.Run(cmd)
	if err == nil {
		return stdout.String(), nil
	}
	said := strings.TrimSpace(stderr.String())
	if ctx.Err() != nil {
		return stdout.String(), &OnceError{Failure: Network, Status: -1, Stderr: said, Message: "no answer in time"}
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		failure := Unknown
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			failure = Missing
		}
		return stdout.String(), &OnceError{Failure: failure, Status: -1, Stderr: said, Message: cut(err.Error())}
	}
	return stdout.String(), ended(ctx, exit.ExitCode(), said)
}

// ended is the error of a one-shot command that ended with a status other than zero. said is its standard error.
func ended(ctx context.Context, status int, said string) error {
	if ctx.Err() != nil {
		return &OnceError{Failure: Network, Status: -1, Stderr: said, Message: "no answer in time"}
	}
	failure := Classify(status, said)
	return &OnceError{
		Failure: failure, Status: status, Stderr: said, Message: or(lastLine([]byte(said)), failureText(failure, status)),
	}
}
