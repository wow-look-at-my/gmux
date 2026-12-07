// look.go holds what gmux asks a host without a keeper: one command through the host's transport, which starts
// nothing there and leaves nothing behind.

package hosts

import (
	"context"
	"errors"
	"fmt"
	"os"
<<<<<<< HEAD
=======
	"regexp"
>>>>>>> origin/master
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// lookHost is the host of a name, ready for a one-shot command.
func (m *Manager) lookHost(name string) (Host, error) {
	reg, err := m.o.Registry()
	if err != nil {
		return Host{}, err
	}
	cfg := reg.Find(name)
	if err := cfg.Check(); err != nil {
		return Host{}, err
	}
	cfg.controlDir = m.o.ControlDir
	if cfg.OwnMaster {
		if err := checkMasterSocket(m.o.ControlDir, cfg.Name); err != nil {
			return Host{}, err
		}
		if err := os.MkdirAll(m.o.ControlDir, 0o700); err != nil {
			return Host{}, err
		}
	}
	return cfg, nil
}

// look runs one command on a host, and waits at most wait for it.
func look(cfg Host, wait time.Duration, remote ...string) (string, *link.OnceError) {
<<<<<<< HEAD
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	argv := append(append([]string(nil), cfg.tmux()...), remote...)
=======
	return once(cfg, wait, append(append([]string(nil), cfg.tmux()...), remote...))
}

// once runs one argv on a host, and waits at most wait for it.
func once(cfg Host, wait time.Duration, argv []string) (string, *link.OnceError) {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
>>>>>>> origin/master
	out, err := cfg.Transport().Once(ctx, argv, "")
	if err == nil {
		return out, nil
	}
	var failed *link.OnceError
	if !errors.As(err, &failed) {
		failed = &link.OnceError{Failure: link.Unknown, Status: -1, Message: err.Error()}
	}
	return out, failed
}

// lookError says why a host did not answer a one-shot command.
func lookError(name string, err *link.OnceError) error {
	if err.Failure == link.Auth {
		return fmt.Errorf("%s did not answer: %s. ssh has no terminal here to ask for a password or a host key: open a pane on %s to answer it",
			name, err.Message, name)
	}
	return fmt.Errorf("%s did not answer: %s", name, err.Message)
}

// noServer reports a tmux that found no server: a host with no sessions.
func noServer(stderr string) bool {
	return strings.Contains(stderr, "no server running") ||
		strings.Contains(stderr, "error connecting to") && strings.Contains(stderr, "No such file or directory")
}

<<<<<<< HEAD
// Sessions lists the tmux sessions on a host, but for the gmux keeps its own
// programs in. It asks once through the host's transport, starts no keeper
// and makes no session there. A host whose tmux runs no server has none.
=======
// Sessions lists the sessions on a host, those of its gmux and those of its
// tmux, but for the gmux keeps its own programs in. It asks once through the
// host's transport, starts no keeper and makes no session there. A host that
// runs no server has none.
>>>>>>> origin/master
func (m *Manager) Sessions(name string) ([]string, error) {
	cfg, err := m.lookHost(name)
	if err != nil {
		return nil, err
	}
<<<<<<< HEAD
=======
	if cfg.auto() {
		out, failed := once(cfg, sessionsWait, autoSessions())
		// A tmux with no server has no sessions, and the gmux there listed its own before it.
		if failed != nil && !noServer(failed.Stderr) {
			return nil, lookError(name, failed)
		}
		return autoNames(out, cfg.session()), nil
	}
>>>>>>> origin/master
	var out string
	var failed *link.OnceError
	if cfg.Gmux {
		// A gmux there lists the sessions a user made, and prints nothing when no server runs.
<<<<<<< HEAD
		out, failed = look(cfg, sessionsWait, "session", "list", "--names")
=======
		out, failed = gmuxNames(cfg)
>>>>>>> origin/master
	} else {
		out, failed = look(cfg, sessionsWait, "list-sessions", "-F", "#{session_name}")
		if failed != nil && noServer(failed.Stderr) {
			return nil, nil
		}
	}
	if failed != nil {
		return nil, lookError(name, failed)
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if line != "" && (cfg.Gmux || line != cfg.session()) {
			names = append(names, line)
		}
	}
	return names, nil
}

<<<<<<< HEAD
// probe checks that a host answers, and that its tmux is one gmux speaks to. It makes nothing there.
func probe(cfg Host) error {
	if cfg.Gmux {
		if _, failed := look(cfg, sessionsWait, "session", "list", "--names"); failed != nil {
=======
// listed is the line of a session in the plain listing of a gmux: its name, then how many windows it has.
var listed = regexp.MustCompile(`^(.*): \d+ windows \(created `)

// gmuxNames asks the gmux of a host for the names of the sessions a user made there, a line each. A gmux that
// runs no server has none. A gmux from before the flag that prints names is asked for its plain listing, which
// starts no server either. The names are read from that.
func gmuxNames(cfg Host) (string, *link.OnceError) {
	out, failed := look(cfg, sessionsWait, "session", "list", "--names")
	if failed == nil || !strings.Contains(failed.Stderr, "unknown flag") {
		return out, failed
	}
	out, failed = look(cfg, sessionsWait, "session", "list")
	if failed != nil {
		if strings.Contains(failed.Stderr, "no server is running") {
			return "", nil
		}
		return "", failed
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if found := listed.FindStringSubmatch(line); found != nil {
			names = append(names, found[1])
		}
	}
	return strings.Join(names, "\n"), nil
}

// probe checks that a host answers, and that it has a gmux or a tmux gmux speaks to. It makes nothing there.
func probe(cfg Host) error {
	if cfg.Gmux {
		if _, failed := gmuxNames(cfg); failed != nil {
>>>>>>> origin/master
			return lookError(cfg.Name, failed)
		}
		return nil
	}
<<<<<<< HEAD
	out, failed := look(cfg, sessionsWait, "-V")
	if failed != nil {
		return lookError(cfg.Name, failed)
	}
=======
	var out string
	var failed *link.OnceError
	if cfg.auto() {
		out, failed = once(cfg, sessionsWait, autoProbe())
	} else {
		out, failed = look(cfg, sessionsWait, "-V")
	}
	if failed != nil {
		return lookError(cfg.Name, failed)
	}
	if cfg.auto() && strings.TrimSpace(out) == "gmux" {
		return nil
	}
>>>>>>> origin/master
	version, ok := strings.CutPrefix(strings.TrimSpace(out), "tmux ")
	if !ok {
		return fmt.Errorf("%s did not say a tmux version: %q", cfg.Name, strings.TrimSpace(out))
	}
	if !supported(version) {
		return fmt.Errorf("%s runs tmux %s, and gmux needs tmux %s or later", cfg.Name, version, minimumTmux)
	}
	return nil
}

// holdsOurs reports whether gmux's session on a tmux host holds a window of this server: a program a keeper takes
// back. A gmux host is not asked, and holds none.
func (m *Manager) holdsOurs(cfg Host) (bool, error) {
	if cfg.Gmux {
		return false, nil
	}
<<<<<<< HEAD
	out, failed := look(cfg, sessionsWait, "list-windows", "-t", "="+cfg.session(), "-F", "#{"+tagOption+"}")
=======
	var out string
	var failed *link.OnceError
	if cfg.auto() {
		out, failed = once(cfg, sessionsWait, autoWindows(cfg.session()))
	} else {
		out, failed = look(cfg, sessionsWait, "list-windows", "-t", "="+cfg.session(), "-F", "#{"+tagOption+"}")
	}
>>>>>>> origin/master
	if failed != nil {
		if noServer(failed.Stderr) || strings.Contains(failed.Stderr, "can't find session") {
			return false, nil
		}
		return false, lookError(cfg.Name, failed)
	}
	for _, tag := range strings.Split(out, "\n") {
		if strings.HasPrefix(tag, m.o.Owner+"/") {
			return true, nil
		}
	}
	return false, nil
}

// anchorGuard is true in a session that is gmux's keeper session and holds nothing but its anchor window: one
// window, which no server tagged.
func anchorGuard(session string) string {
	return "#{?@" + tagOption[1:] + ",0,#{?#{==:#{session_windows},1},#{==:#{session_name}," + session + "},0}}"
}

// unanchor takes gmux's session away from a tmux host when it holds nothing but its anchor window. One tmux
// command checks and kills, so a window another client makes meanwhile keeps the session. id is the session's id
// when a connection learned it. Empty names the session by its name.
func unanchor(cfg Host, id string, wait time.Duration) error {
	target := "=" + cfg.session()
	if id != "" {
		target = id
	}
	quoted, err := tmuxctl.Quote(target)
	if err != nil {
		return err
	}
<<<<<<< HEAD
	_, failed := look(cfg, wait, "if-shell", "-F", "-t", target+":", anchorGuard(cfg.session()), "kill-session -t "+quoted)
=======
	var failed *link.OnceError
	if cfg.auto() {
		_, failed = once(cfg, wait, autoUnanchor(target, anchorGuard(cfg.session()), "kill-session -t "+quoted))
	} else {
		_, failed = look(cfg, wait, "if-shell", "-F", "-t", target+":", anchorGuard(cfg.session()), "kill-session -t "+quoted)
	}
>>>>>>> origin/master
	if failed != nil && !noServer(failed.Stderr) {
		return lookError(cfg.Name, failed)
	}
	return nil
}
