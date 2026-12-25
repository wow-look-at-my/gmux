// local.go listens on this machine and opens a channel for each connection.

package forward

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/internal/names"
)

// listen starts one local forward.
func (f *Forwards) listen(rule Rule) (Rule, error) {
	open := f.listenPort
	if rule.ListenPath != "" {
		open = f.listenSocket
	}
	listeners, err := open(rule)
	if err != nil {
		return rule, failed("local", rule, err)
	}
	for _, listener := range listeners {
		context.AfterFunc(f.ctx, func() { listener.Close() })
		f.work.Go(func() { f.accept(listener, rule) })
	}
	f.mu.Lock()
	f.bound = append(f.bound, rule)
	f.listeners[rule] = listeners
	f.mu.Unlock()
	return rule, nil
}

// addresses are what a local forward listens on. ssh takes localhost as no address, for each family.
func (f *Forwards) addresses(host string) ([]string, error) {
	var pair []string
	switch {
	case host == "*" || host == "" && f.conf.Yes("gatewayports"):
		pair = []string{"0.0.0.0", "::"}
	case host == "" || host == "localhost":
		pair = []string{"127.0.0.1", "::1"}
	default:
		found, err := names.Lookup(f.ctx, f.conf.Network(), host)
		if err != nil {
			return nil, err
		}
		for _, address := range found.Addresses {
			pair = append(pair, address.String())
		}
		return pair, nil
	}
	switch f.conf.Network() {
	case "tcp4":
		return pair[:1], nil
	case "tcp6":
		return pair[1:], nil
	}
	return pair, nil
}

// listenPort listens on each address of a rule. One that works is enough, as in ssh.
func (f *Forwards) listenPort(rule Rule) ([]net.Listener, error) {
	addresses, err := f.addresses(rule.ListenHost)
	if err != nil {
		return nil, err
	}
	var listeners []net.Listener
	var failures []error
	for _, address := range addresses {
		network := "tcp4"
		if strings.Contains(address, ":") {
			network = "tcp6"
		}
		listener, err := listenConfig(f.conf).Listen(f.ctx, network, net.JoinHostPort(address, strconv.Itoa(rule.ListenPort)))
		if err != nil {
			failures = append(failures, err)
			continue
		}
		listeners = append(listeners, listener)
	}
	if len(listeners) == 0 {
		return nil, errors.Join(failures...)
	}
	for _, failure := range failures {
		// A machine with no IPv6 has no such address, and that is no news.
		if !errors.Is(failure, syscall.EADDRNOTAVAIL) && !errors.Is(failure, syscall.EAFNOSUPPORT) {
			f.logf("%v", failure)
		}
	}
	return listeners, nil
}

// listenSocket listens on a unix socket with the mode StreamLocalBindMask leaves it.
func (f *Forwards) listenSocket(rule Rule) ([]net.Listener, error) {
	mask, err := strconv.ParseUint(f.conf.Value("streamlocalbindmask"), 8, 32)
	if err != nil || mask > 0o777 {
		return nil, fmt.Errorf("streamlocalbindmask: %q is not a mask", f.conf.Value("streamlocalbindmask"))
	}
	mode := 0o777 &^ uint32(mask)
	if f.conf.Yes("streamlocalbindunlink") {
		if err := syscall.Unlink(rule.ListenPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			f.logf("unlink %s: %v", rule.ListenPath, err)
		}
	}
	// The umask is of the whole process. Linux makes the file with the mode the socket has before it gets its name.
	config := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		return raw.Control(func(fd uintptr) { _ = syscall.Fchmod(int(fd), mode) })
	}}
	listener, err := config.Listen(f.ctx, "unix", socketPath(rule.ListenPath))
	if err != nil {
		return nil, err
	}
	own := &ownSocket{UnixListener: listener.(*net.UnixListener), path: rule.ListenPath}
	own.SetUnlinkOnClose(false)
	err = os.Chmod(rule.ListenPath, fs.FileMode(mode))
	if err == nil {
		own.file, err = os.Lstat(rule.ListenPath)
	}
	if err != nil {
		own.Close()
		return nil, err
	}
	return []net.Listener{own}, nil
}

// ownSocket is a listener that takes its file away when it closes. Another forward can have put its own there since.
type ownSocket struct {
	*net.UnixListener
	path string
	file fs.FileInfo
}

func (o *ownSocket) Close() error {
	// The number of the file goes to no other one while the listener is open.
	if now, err := os.Lstat(o.path); err == nil && o.file != nil && os.SameFile(now, o.file) {
		_ = syscall.Unlink(o.path)
	}
	return o.UnixListener.Close()
}

// socketPath keeps package net from reading a path as an abstract name.
func socketPath(path string) string {
	if strings.HasPrefix(path, "@") {
		return "./" + path
	}
	return path
}

// accept takes the connections of a listener until the forwards end.
func (f *Forwards) accept(listener net.Listener, rule Rule) {
	for {
		conn, err := listener.Accept()
		switch {
		case err == nil:
			f.work.Go(func() { f.outward(conn, rule) })
		case f.ctx.Err() != nil, errors.Is(err, net.ErrClosed):
			return
		default:
			f.logf("%v", err)
			select {
			case <-time.After(acceptPause):
			case <-f.ctx.Done():
				return
			}
		}
	}
}

// outward carries a connection of a local listener to its target on the host's side.
func (f *Forwards) outward(conn net.Conn, rule Rule) {
	defer conn.Close()
	defer context.AfterFunc(f.ctx, func() { conn.Close() })()
	near := bufio.NewReader(conn)
	to := request{host: rule.Host, port: rule.Port}
	if rule.socks() {
		var err error
		if to, err = readSocks(near, conn); err != nil {
			return
		}
	}
	host, port := origin(conn)
	kind, payload := "direct-tcpip", ssh.Marshal(struct {
		Host   string
		Port   uint32
		Origin string
		From   uint32
	}{to.host, uint32(to.port), host, port})
	if rule.Path != "" {
		kind, payload = "direct-streamlocal@openssh.com", ssh.Marshal(struct {
			Path   string
			Origin string
			From   uint32
		}{rule.Path, host, port})
	}
	channel, requests, err := f.client.OpenChannel(kind, payload)
	if err != nil {
		if f.ctx.Err() == nil {
			f.logf("%s: open failed: %v", rule.Listens(), err)
		}
		return
	}
	if _, err := conn.Write(to.granted); err != nil {
		channel.Close()
		refuse(requests)
		return
	}
	join(f.ctx, conn, near, far{channel, channel, requests})
}
