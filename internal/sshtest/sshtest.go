// Package sshtest runs an sshd on the loopback interface for a test. The test reaches it as host t through an ssh
// config file of its own, so the user's ssh config plays no part.
package sshtest

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-containers/set"
)

// program is the OpenSSH server on the PATH, or else where the packages put it. sshd wants its whole path.
func program(t testing.TB) string {
	if path, err := exec.LookPath("sshd"); err == nil {
		return path
	}
	const path = "/usr/sbin/sshd"
	_, err := os.Stat(path)
	require.NoError(t, err, "this test drives a real sshd: install openssh-server")
	return path
}

// patience is the line that lets a test fail many sign-ins. Without it, a newer sshd refuses this machine for a while.
// An older one has no such limit, and does not start with the line.
func patience(sshd string) []string {
	const line = "PerSourcePenalties no"
	if exec.Command(sshd, "-G", "-f", os.DevNull, "-o", line).Run() != nil {
		return nil
	}
	return []string{line}
}

// Kinds are the kinds of plain key that the installed ssh makes with no device.
func Kinds(t testing.TB) []string {
	t.Helper()
	out, err := exec.Command("ssh", "-Q", "key-plain").Output()
	require.NoError(t, err, "this test drives a real ssh: install openssh-client")
	return slices.DeleteFunc(strings.Fields(string(out)), func(name string) bool {
		return name == "ssh-dss" || name == "ssh-mldsa44-ed25519@openssh.com" || strings.HasPrefix(name, "sk-")
	})
}

// Server is an sshd of the test's own. The test's end stops it and every session it serves.
type Server struct {
	t    testing.TB
	Dir  string
	Port int
	cmd  *exec.Cmd
	// Key is the key the server takes, and KnownHosts a file that names the server's host key.
	Key, KnownHosts string
	configs         []string
}

// Start starts an sshd that takes a key of the test's own. A machine with no OpenSSH fails the test. Each line
// given goes into the server's config, such as a SetEnv that gives its sessions a PATH of the test's own.
func Start(t testing.TB, lines ...string) *Server {
	t.Helper()
	sshd := program(t)
	_, err := exec.LookPath("ssh")
	require.NoError(t, err, "this test drives a real ssh: install openssh-client")
	// A control socket's path has a small limit, so the directory is short rather than the test's own.
	dir, err := os.MkdirTemp("", "ss")
	require.NoError(t, err)
	s := &Server{t: t, Dir: dir, Key: filepath.Join(dir, "user"), KnownHosts: filepath.Join(dir, "known")}
	t.Cleanup(s.stop)
	for _, key := range []string{"host", "user", "stranger"} {
		out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, key)).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	pub, err := os.ReadFile(s.Key + ".pub")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "authorized_keys"), pub, 0o600))
	s.Port = freePort(t)
	hostPub, err := os.ReadFile(filepath.Join(dir, "host.pub"))
	require.NoError(t, err)
	known := fmt.Sprintf("[127.0.0.1]:%d %s", s.Port, hostPub)
	require.NoError(t, os.WriteFile(s.KnownHosts, []byte(known), 0o600))
	config := filepath.Join(dir, "sshd_config")
	require.NoError(t, os.WriteFile(config, []byte(strings.Join(slices.Concat([]string{
		// A port the host picks is then free on the address the tests connect to, and not only on that of IPv6.
		"AddressFamily inet", "Port " + strconv.Itoa(s.Port), "ListenAddress 127.0.0.1", "HostKey " + filepath.Join(dir, "host"),
		"AuthorizedKeysFile " + filepath.Join(dir, "authorized_keys"), "PidFile " + filepath.Join(dir, "sshd.pid"),
		"PasswordAuthentication no", "KbdInteractiveAuthentication no", "PermitRootLogin yes", "StrictModes no",
		"UsePAM no",
	}, patience(sshd), lines, []string{""}), "\n")), 0o600))
	// sshd run by root needs its privilege separation directory. Run by anyone else, it serves only that user.
	if os.Getuid() == 0 {
		_ = os.MkdirAll("/run/sshd", 0o755)
	}
	s.cmd = exec.Command(sshd, "-D", "-e", "-f", config)
	log, err := os.Create(filepath.Join(dir, "sshd.log"))
	require.NoError(t, err)
	s.cmd.Stdout, s.cmd.Stderr = log, log
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, s.cmd.Start())
	require.Eventually(t, func() bool {
		conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(s.Port))
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}, 10*time.Second, 10*time.Millisecond, "sshd never listened: %s", s.log())
	return s
}

func freePort(t testing.TB) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func (s *Server) log() string {
	out, _ := os.ReadFile(filepath.Join(s.Dir, "sshd.log"))
	return string(out)
}

// Logins counts the sign-ins the server took.
func (s *Server) Logins() int { return strings.Count(s.log(), "Accepted ") }

// Config writes an ssh config file that reaches the server as host t, and returns its path. A line given here takes
// the place of the default for its option. That matters for IdentityFile, which ssh collects rather than replaces.
func (s *Server) Config(lines ...string) string {
	s.t.Helper()
	me, err := user.Current()
	require.NoError(s.t, err)
	block := []string{"Host t"}
	given := set.New[string]()
	for _, line := range lines {
		block = append(block, "\t"+line)
		keyword, _, _ := strings.Cut(line, " ")
		given.Add(strings.ToLower(keyword))
	}
	for _, line := range []string{
		"HostName 127.0.0.1", "Port " + strconv.Itoa(s.Port), "User " + me.Username, "IdentityFile " + s.Key,
		"IdentitiesOnly yes", "UserKnownHostsFile " + s.KnownHosts, "StrictHostKeyChecking yes", "BatchMode no",
		"LogLevel ERROR", "ControlMaster no",
	} {
		keyword, _, _ := strings.Cut(line, " ")
		if !given.Contains(strings.ToLower(keyword)) {
			block = append(block, "\t"+line)
		}
	}
	path := filepath.Join(s.Dir, "config"+strconv.Itoa(len(s.configs)))
	require.NoError(s.t, os.WriteFile(path, []byte(strings.Join(block, "\n")+"\n"), 0o600))
	s.configs = append(s.configs, path)
	return path
}

// Reload makes the server read its files again.
func (s *Server) Reload() {
	s.t.Helper()
	require.NoError(s.t, s.cmd.Process.Signal(syscall.SIGHUP))
	require.Eventually(s.t, func() bool { return strings.Count(s.log(), "Server listening") > 1 }, 10*time.Second, 10*time.Millisecond,
		"sshd never came back: %s", s.log())
}

// Stranger is a key the server does not take.
func (s *Server) Stranger() string { return filepath.Join(s.Dir, "stranger") }

// Sessions are the processes sshd runs for its connections: every process under the listener.
func (s *Server) Sessions() []int {
	parents := map[int][]int{}
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		// The command name sits in parentheses and may hold spaces. The parent comes fields after it.
		_, rest, ok := strings.Cut(string(stat), ") ")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 2 {
			continue
		}
		ppid, _ := strconv.Atoi(fields[1])
		parents[ppid] = append(parents[ppid], pid)
	}
	var out []int
	queue := append([]int(nil), parents[s.cmd.Process.Pid]...)
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		out = append(out, pid)
		queue = append(queue, parents[pid]...)
	}
	return out
}

// Freeze stops every process sshd runs for its connections, as a network that drops everything does. The listener
// still takes new connections.
func (s *Server) Freeze() []int {
	pids := s.Sessions()
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGSTOP)
	}
	s.t.Cleanup(func() {
		for _, pid := range pids {
			_ = syscall.Kill(pid, syscall.SIGCONT)
		}
	})
	return pids
}

// Stall stops the listener too, as a host out of reach: a new connection gets no answer. It returns the function
// that lets the server and its sessions run again.
func (s *Server) Stall() func() {
	pids := append(s.Freeze(), s.cmd.Process.Pid)
	_ = syscall.Kill(s.cmd.Process.Pid, syscall.SIGSTOP)
	wake := func() {
		for _, pid := range pids {
			_ = syscall.Kill(pid, syscall.SIGCONT)
		}
	}
	s.t.Cleanup(wake)
	return wake
}

// stop ends every master the test's configs started, the server and its sessions.
func (s *Server) stop() {
	for _, config := range s.configs {
		_ = exec.Command("ssh", "-F", config, "-O", "exit", "t").Run()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		for _, pid := range s.Sessions() {
			_ = syscall.Kill(pid, syscall.SIGCONT)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		_ = s.cmd.Wait()
	}
	os.RemoveAll(s.Dir)
}
