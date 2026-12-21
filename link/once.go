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

// Knock opens one channel to the host of an "ssh" transport and signs in with
// no key and no question. It asks the user for nothing. A control master that
// works carries the channel, and Knock returns nil.
func (t Transport) Knock(ctx context.Context) error {
	knock := t
	// ssh keeps the first value of an option, so these go before the options gmux adds.
	knock.Options = append([]string{"-o", "ControlMaster=no", "-o", "PubkeyAuthentication=no"}, t.Options...)
	_, err := knock.Once(ctx, []string{"true"}, "")
	return err
}

// noTouch takes the keys of a security key out of a sign-in. Each use of such a key waits for a touch.
var noTouch = []string{"-o", "PubkeyAcceptedKeyTypes=-sk-*"}

// NoTouch is the transport for a command nobody asked for. An "ssh" transport then signs in with no key that
// waits for a touch.
func (t Transport) NoTouch() Transport {
	if t.Kind == "ssh" {
		t.Options = append(append([]string(nil), noTouch...), t.Options...)
	}
	return t
}

// Reaches reports whether the host of an "ssh" transport answers a connection of its own. The connection rides no
// control master and signs in with no key, so it asks the user for nothing. A host that refuses that sign-in
// answers.
func (t Transport) Reaches(ctx context.Context) bool {
	fresh := t
	fresh.Options = append([]string{"-o", "ControlPath=none", "-o", "PubkeyAuthentication=no"}, t.Options...)
	_, err := fresh.Once(ctx, []string{"true"}, "")
	var failed *OnceError
	return err == nil || errors.As(err, &failed) && failed.Failure == Auth
}

// MasterRuns reports whether a control master of an "ssh" transport runs. A master that gives no answer before
// ctx is done runs.
func (t Transport) MasterRuns(ctx context.Context) bool {
	argv := t.CheckMaster()
	if argv == nil {
		return false
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = onceWaitDelay
	return pty.Run(cmd) == nil || ctx.Err() != nil
}

// Once runs one command on the host and returns what it wrote on its standard output. input goes to its standard
// input. It never waits for a person. The command has no controlling terminal, and ssh runs in batch mode, so a
// password or a host key question fails at once. A command that does not end before ctx is done is killed.
func (t Transport) Once(ctx context.Context, remote []string, input string) (string, error) {
	once := t
	if t.Kind == "ssh" {
		once.Options = append(append([]string(nil), t.Options...), "-o", "BatchMode=yes")
	}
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
	status := exit.ExitCode()
	failure := Classify(status, said)
	return stdout.String(), &OnceError{
		Failure: failure, Status: status, Stderr: said, Message: or(lastLine([]byte(said)), failureText(failure, status)),
	}
}
