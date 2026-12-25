// handed.go holds shell.

package sshc

import (
	"context"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// shell runs a line of the config, as ssh runs it.
func shell(line string) *exec.Cmd {
	program := os.Getenv("SHELL")
	if program == "" {
		program = "/bin/sh"
	}
	cmd := exec.Command(program, "-c", line)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = time.Second
	return cmd
}

// handed runs the ProxyCommand of a config, which connects and hands its socket over. The program then ends.
func handed(ctx context.Context, conf *sshconf.Config, o Options) (net.Conn, error) {
	line, err := conf.Command("proxycommand")
	if err != nil {
		return nil, failed(Program, "ProxyCommand: %w", err)
	}
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(pair[0])
	syscall.CloseOnExec(pair[1])
	far, near := os.NewFile(uintptr(pair[0]), "proxy"), os.NewFile(uintptr(pair[1]), "ssh")
	defer near.Close()
	conn, err := net.FileConn(near)
	if err != nil {
		far.Close()
		return nil, err
	}
	defer conn.Close()
	cmd := shell(line)
	cmd.Stdin, cmd.Stdout = far, far
	if o.Console != nil {
		cmd.Stderr = o.Console
	}
	err = pty.Begin(cmd)
	far.Close()
	if err != nil {
		return nil, err
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	stop := context.AfterFunc(ctx, func() {
		// The program is not reaped before ended closes, so its group is still its own.
		select {
		case <-ended:
		default:
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
		conn.Close()
	})
	defer stop()
	oob := make([]byte, syscall.CmsgSpace(4))
	_, n, _, _, err := conn.(*net.UnixConn).ReadMsgUnix(make([]byte, 1), oob)
	if err != nil {
		return nil, failed(Network, "the proxy command handed no connection over: %w", err)
	}
	messages, err := syscall.ParseSocketControlMessage(oob[:n])
	if err != nil || len(messages) != 1 {
		return nil, failed(Network, "the proxy command handed no connection over")
	}
	fds, err := syscall.ParseUnixRights(&messages[0])
	if err != nil || len(fds) != 1 {
		return nil, failed(Network, "the proxy command handed no connection over")
	}
	syscall.CloseOnExec(fds[0])
	socket := os.NewFile(uintptr(fds[0]), "handed")
	defer socket.Close()
	return net.FileConn(socket)
}

// localCommand runs the LocalCommand of a config once the connection is up, and waits for it as ssh does.
func localCommand(ctx context.Context, conf *sshconf.Config, o Options, tunnel string) error {
	if !conf.Yes("permitlocalcommand") || !conf.Set("localcommand") {
		return nil
	}
	line, err := conf.Expand(conf.Value("localcommand"), false, map[byte]string{'T': tunnel})
	if err != nil {
		return failed(Program, "LocalCommand: %w", err)
	}
	cmd := shell(line)
	if o.Console != nil {
		cmd.Stdout, cmd.Stderr = o.Console, o.Console
	}
	if err := pty.Begin(cmd); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) })
	err = cmd.Wait()
	stop()
	if err != nil {
		o.logf("%s: the LocalCommand of the ssh config: %v", conf.Name, err)
	}
	return nil
}
