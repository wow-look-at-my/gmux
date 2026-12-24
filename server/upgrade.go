// upgrade.go holds the upgrade: the server replaces its own program with
// another gmux, in the same process. The programs of the panes stay its
// children, their terminals stay open, and the next server reads the sessions
// from a file this wrote. The clients attach again by themselves.

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/ui"
	"golang.org/x/sys/unix"
)

// HandoffEnv names the variable that holds the path of the file a server left for the one that replaces it.
const HandoffEnv = "GMUX_HANDOFF"

// detachWait is how long an upgrade waits for the attached clients to give their terminals back.
const detachWait = 2 * time.Second

// handoff is what the file holds: every session, the programs to end on other hosts, and the listening socket.
type handoff struct {
	mux.State
	Kills    map[string][]string `json:"kills,omitempty"`
	Listener int                 `json:"listener"`
}

// viaShell is how a gmux is started: a portable executable is one a shell can start on every host.
func viaShell(exe string, args ...string) []string {
	return append([]string{"/bin/sh", "-c", `exec "$0" "$@"`, exe}, args...)
}

// replace runs another program in place of this: Options.Exec, or the exec of
// the host.
func (s *Server) replace(argv, env []string) error {
	if s.opts.Exec != nil {
		return s.opts.Exec(argv, env)
	}
	return syscall.Exec(argv[0], argv, env)
}

// checkUpgrade reports why a program cannot take this server's place. It runs the program once, so a file that
// does not start on this machine is refused while the sessions are still whole.
func checkUpgrade(exe string) error {
	if exe == "" {
		return errors.New("name the gmux to run")
	}
	argv := viaShell(exe, "--help")
	if out, err := pty.Combined(exec.Command(argv[0], argv[1:]...)); err != nil {
		return fmt.Errorf("%s does not start: %v: %s", exe, err, out)
	}
	return nil
}

// upgrade hands every session to exe and replaces this server with it. It returns only when that failed.
func (s *Server) upgrade(exe string) error {
	h := s.mux.Handoff()
	// The clients give their terminals back first. Each attaches again once the next server answers.
	s.mu.Lock()
	for _, a := range s.attached {
		a.client.Close(a.program, ui.ServerRestarts)
	}
	for c := range s.controls {
		c.close()
	}
	s.mu.Unlock()
	deadline := time.Now().Add(detachWait)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		left := len(s.attached)
		s.mu.Unlock()
		if left == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The programs on other hosts are let go as a kill that keeps them does, and the next server takes them back.
	s.freeze()
	s.save()
	kills := s.hosts.PendingKills()
	s.mux.ReleaseRemote()
	s.hosts.Shutdown(shutdownWait)

	fail := func(err error) error {
		h.Thaw()
		s.mu.Lock()
		s.restarting = false
		s.mu.Unlock()
		s.resume <- struct{}{}
		s.opts.Logf("error: the upgrade to %s failed, and this server runs on: %v", exe, err)
		return err
	}
	listener, err := s.ln.File()
	if err != nil {
		return fail(err)
	}
	defer listener.Close()
	// A copy made with dup stays open across the exec.
	lfd, err := unix.Dup(int(listener.Fd()))
	if err != nil {
		return fail(err)
	}
	defer unix.Close(lfd)

	h.Freeze()
	h.Late()
	// The file holds the screens and the environment of the sessions.
	file, err := os.CreateTemp(filepath.Dir(s.opts.Socket), "handoff-*.json")
	if err != nil {
		return fail(err)
	}
	path := file.Name()
	data, err := json.Marshal(handoff{State: h.State, Kills: kills, Listener: lfd})
	if err == nil {
		_, err = file.Write(data)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
		return fail(err)
	}
	s.opts.Logf("handing %d sessions to %s", len(h.State.Sessions)+len(h.State.Mirrors), exe)
	err = s.replace(viaShell(exe, os.Args[1:]...), append(os.Environ(), HandoffEnv+"="+path))
	os.Remove(path)
	return fail(fmt.Errorf("cannot run %s: %w", exe, err))
}

// pause stops the server from accepting: who connects from here on waits on
// the socket for the next server. It reports false when an upgrade holds the socket already.
func (s *Server) pause() bool {
	s.mu.Lock()
	already := s.restarting
	s.restarting = true
	s.mu.Unlock()
	if already {
		return false
	}
	_ = s.ln.SetDeadline(time.Now())
	return true
}

// paused reports whether an upgrade holds the socket.
func (s *Server) paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restarting
}

// takeHandoff reads the file a server left for this, and removes it. ok is
// false when there is none.
func takeHandoff() (h handoff, ok bool, err error) {
	path := os.Getenv(HandoffEnv)
	if path == "" {
		return handoff{}, false, nil
	}
	// A program this server starts must not read the variable as its own.
	os.Unsetenv(HandoffEnv)
	// The file names descriptors and processes this server takes as its own, so it must be this user's alone.
	info, err := os.Lstat(path)
	if err != nil {
		return handoff{}, false, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !ok || int(owner.Uid) != os.Getuid() {
		return handoff{}, false, fmt.Errorf("the handoff %s is not a file of this user alone, and is not read", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return handoff{}, false, err
	}
	os.Remove(path)
	if err := json.Unmarshal(data, &h); err != nil {
		return handoff{}, false, fmt.Errorf("cannot read the handoff %s: %w", path, err)
	}
	return h, true, nil
}

// inherit takes the listening socket a server left open for this.
func inherit(fd int) (*net.UnixListener, error) {
	file := os.NewFile(uintptr(fd), "listener")
	defer file.Close()
	ln, err := net.FileListener(file)
	if err != nil {
		return nil, fmt.Errorf("cannot take the socket of the server before this one: %w", err)
	}
	unixListener, ok := ln.(*net.UnixListener)
	if !ok {
		ln.Close()
		return nil, errors.New("the socket of the server before this one is not a unix socket")
	}
	// The path is this server's now, and goes when it closes.
	unixListener.SetUnlinkOnClose(true)
	return unixListener, nil
}
