// proxy.go reaches a host through the ProxyCommand of its config.

package sshc

import (
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// proxied runs the ProxyCommand of a config and speaks through its input and
// output. The config names a program here, so this is started.
func proxied(conf *sshconf.Config, o Options) (net.Conn, error) {
	line, err := conf.Command("proxycommand")
	if err != nil {
		return nil, failed(Program, "ProxyCommand: %w", err)
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer inR.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		inW.Close()
		return nil, err
	}
	defer outW.Close()
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell, "-c", "exec "+line)
	cmd.Stdin, cmd.Stdout = inR, outW
	if o.Console != nil {
		cmd.Stderr = o.Console
	}
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := pty.Begin(cmd); err != nil {
		inW.Close()
		outR.Close()
		return nil, err
	}
	gone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(gone)
	}()
	return &piped{Reader: outR, WriteCloser: inW, out: outR, pid: cmd.Process.Pid, gone: gone, to: conf.HostName}, nil
}

// proxyGrace is how long a proxy command has to end by itself and say why.
const proxyGrace = 200 * time.Millisecond

// piped is the connection through a proxy command.
type piped struct {
	io.Reader
	io.WriteCloser
	out  *os.File
	pid  int
	gone chan struct{}
	to   string
	once sync.Once
}

func (p *piped) Close() error {
	p.once.Do(func() {
		p.WriteCloser.Close()
		select {
		case <-p.gone:
		case <-time.After(proxyGrace):
			// The program is not reaped before gone closes, so its group is still its own.
			_ = syscall.Kill(-p.pid, syscall.SIGTERM)
		}
		p.out.Close()
	})
	return nil
}

func (p *piped) LocalAddr() net.Addr              { return named("proxy command") }
func (p *piped) RemoteAddr() net.Addr             { return named(net.JoinHostPort(p.to, "0")) }
func (p *piped) SetDeadline(time.Time) error      { return os.ErrNoDeadline }
func (p *piped) SetReadDeadline(time.Time) error  { return os.ErrNoDeadline }
func (p *piped) SetWriteDeadline(time.Time) error { return os.ErrNoDeadline }

// named is the address of an end that has only a name.
type named string

func (n named) Network() string { return "proxy" }
func (n named) String() string  { return string(n) }
