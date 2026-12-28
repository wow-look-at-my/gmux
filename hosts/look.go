// look.go holds what gmux asks a host without a keeper: one command through the host's transport, which starts
// nothing there and leaves nothing behind.

package hosts

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// lookHost is the host of a name, ready for a one-shot command.
func (m *Manager) lookHost(name string) (Host, error) {
	cfg, err := m.find(name)
	if err != nil {
		return Host{}, err
	}
	if err := cfg.Check(); err != nil {
		return Host{}, err
	}
	cfg = m.mastered(cfg)
	cfg.gate = m.gate(cfg)
	return cfg, nil
}

// mastered gives an ssh host the place of the control master gmux owns for it. Every connection of gmux to the
// host rides that master, so one sign-in serves them all. The master of the user's ssh config carries none.
func (m *Manager) mastered(cfg Host) Host {
	cfg.controlDir = m.o.ControlDir
	if cfg.Transport().Kind != "ssh" {
		return cfg
	}
	key := cfg.masterKey()
	plain := cfg.Transport()
	m.gateMu.Lock()
	last, known := m.owned[key]
	if !known {
		m.owned[key] = configAnswer{}
		m.natives[key] = link.NewNative(cfg.Name, cfg.SSH, plain.Dest, link.Uses{Forwards: cfg.Forwards, Share: cfg.Share, Lend: cfg.Lend}, masterPersist, m.o.Logf)
	}
	cfg.native = m.natives[key]
	m.gateMu.Unlock()
	if cfg.native != nil {
		known = true
	}
	// The caller can hold the locks of the multiplexer, so ssh is asked later, by the try that connects.
	cfg.config = last.config
	cfg.probe = func() link.Config { return m.configNow(cfg.Name, key, plain) }
	if known {
		return cfg
	}
	if err := checkMasterSocket(m.o.ControlDir, key); err != nil {
		m.o.Logf("%s: gmux keeps no control master, and each connection signs in for itself: %v", cfg.Name, err)
	}
	return cfg
}

// configAnswer is what ssh said last of its config for a host, and when. The zero value is no answer yet.
type configAnswer struct {
	config link.Config
	at     time.Time
}

const (
	// configWait bounds the question to ssh of what its config says.
	configWait = 5 * time.Second
	// configFresh is how long an answer stands. A config can pick a jump host by the network of the moment.
	configFresh = time.Minute
)

// configNow is what the user's ssh config says of a host now. It asks ssh when the last answer is old, and keeps
// the last answer when ssh gives none. It runs a program, so its caller holds no lock.
func (m *Manager) configNow(name, key string, t link.Transport) link.Config {
	m.gateMu.Lock()
	last := m.owned[key]
	m.gateMu.Unlock()
	if !last.at.IsZero() && time.Since(last.at) < configFresh {
		return last.config
	}
	config, ok := sshConfig(t)
	if !ok {
		return last.config
	}
	m.gateMu.Lock()
	m.owned[key] = configAnswer{config: config, at: time.Now()}
	m.gateMu.Unlock()
	if config.Proxied && !config.Timed && !last.config.Proxied {
		m.o.Logf("%s: ssh reaches it through another host, so a connect gets %d seconds", name, link.ProxyWait)
	}
	return config
}

// sshConfig is what the user's ssh config says of a host. ssh answers from its config and connects nowhere. ok is
// false for an ssh that gives no answer.
func sshConfig(t link.Transport) (config link.Config, ok bool) {
	argv := []string{"ssh"}
	if len(t.SSH) > 0 {
		argv = append([]string(nil), t.SSH...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:], "-G", t.Dest)...)
	cmd.WaitDelay = time.Second
	out, err := pty.Output(cmd)
	if err != nil {
		return config, false
	}
	for _, line := range strings.Split(string(out), "\n") {
		name, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		value = strings.TrimSpace(value)
		set := value != "" && !strings.EqualFold(value, "none")
		switch strings.ToLower(name) {
		case "proxyjump", "proxycommand":
			config.Proxied = config.Proxied || set
		case "connecttimeout":
			config.Timed = set
		case "remotecommand":
			config.Command = set
		}
	}
	return config, true
}

// look runs one command on a host, and waits at most wait for it.
func look(cfg Host, wait time.Duration, remote ...string) (string, *link.OnceError) {
	return once(cfg, wait, append(append([]string(nil), cfg.tmux()...), remote...))
}

// once runs one argv on a host, and waits at most wait for it.
func once(cfg Host, wait time.Duration, argv []string) (string, *link.OnceError) {
	if cfg.gate != nil && carried(cfg.Transport()) {
		// The command only rides the master: it never signs in beside a link. A ride that fails takes a turn.
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		out, err := cfg.Transport().Ride(ctx, argv, "")
		cancel()
		var failed *link.OnceError
		if err == nil {
			return out, nil
		}
		if errors.As(err, &failed) && failed.Failure != link.Auth && failed.Failure != link.Network {
			return out, failed
		}
	}
	if cfg.gate != nil {
		// One sign-in to a host at a time: a look beside a link that signs in asks the user a second time.
		turn, cancel := context.WithTimeout(context.Background(), wait)
		leave := cfg.gate.Enter(turn)
		cancel()
		if leave == nil {
			return "", &link.OnceError{Failure: link.Network, Status: -1, Message: signInWait}
		}
		defer leave()
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	t := cfg.Transport()
	if cfg.unasked {
		t = t.NoTouch()
	}
	out, err := t.Once(ctx, argv, "")
	if err == nil {
		return out, nil
	}
	var failed *link.OnceError
	if !errors.As(err, &failed) {
		failed = &link.OnceError{Failure: link.Unknown, Status: -1, Message: err.Error()}
	}
	return out, failed
}

// masterAsk bounds the question to a control master of whether it runs.
const masterAsk = 5 * time.Second

// carried reports whether a control master of an ssh host runs. It then carries a one-shot command with no
// sign-in, and the command waits behind no link.
func carried(t link.Transport) bool {
	ctx, cancel := context.WithTimeout(context.Background(), masterAsk)
	defer cancel()
	return t.MasterRuns(ctx) && ctx.Err() == nil
}

// lookError says why a host did not answer a one-shot command.
func lookError(name string, err *link.OnceError) error {
	if err.Failure == link.Auth {
		return fmt.Errorf("%s did not answer: %s. ssh has no terminal here to ask for a password or a host key: open a pane on %s to answer it",
			name, err.Message, name)
	}
	return fmt.Errorf("%s did not answer: %s", name, err.Message)
}

// noSessions reports the words of a tmux with no session: no server runs, or the one that runs has none left.
func noSessions(stderr string) bool {
	return strings.Contains(stderr, "no server running") || strings.Contains(stderr, "no current target") ||
		strings.Contains(stderr, "error connecting to") && strings.Contains(stderr, "No such file or directory")
}

// Sessions lists the sessions on a host, those of its gmux and those of its tmux.
func (m *Manager) Sessions(name string) ([]string, error) {
	names, _, err := m.sessions(name, false)
	return names, err
}

// signInWait is the message of a look that never got its turn: a link signs in to the host, and may wait for the user.
const signInWait = "a link signs in to the host: answer it in a pane of the host"

// errSignIn is the answer to a look nobody asked for while a link signs in to the host.
var errSignIn = errors.New(signInWait)

// sessions is Sessions. A look nobody asked for asks the user for nothing: it uses no key that waits for a touch.
// It gives way to a link that signs in to the host. whole is false when the tmux of the host gave no answer, so the
// host can have more than names.
func (m *Manager) sessions(name string, unasked bool) (names []string, whole bool, err error) {
	cfg, err := m.lookHost(name)
	if err != nil {
		return nil, false, err
	}
	cfg.unasked = unasked
	if cfg.auto() {
		out, failed := once(cfg, sessionsWait, autoSessions(m.o.ID))
		if unasked && failed != nil && failed.Message == signInWait {
			return nil, false, errSignIn
		}
		whole = failed == nil || noSessions(failed.Stderr)
		if !whole && !gmuxAnswered(out) {
			return nil, false, lookError(name, failed)
		}
		m.tmuxSaid(name, whole, failed)
		m.serverSeen(name, serverOf(out, tmuxMark))
		return autoNames(out, m.holder(name)), whole, nil
	}
	var out string
	var failed *link.OnceError
	if cfg.Gmux {
		// A gmux there lists the sessions a user made, and prints nothing when no server runs.
		out, failed = gmuxNames(cfg, m.o.ID)
	} else {
		// A tmux that is not told to write UTF-8 writes another character for each a plain locale has not.
		out, failed = look(cfg, sessionsWait, "-u", "display-message", "-p", serverLine, ";", "list-windows", "-a", "-F", listFormat)
		if failed != nil && noSessions(failed.Stderr) {
			return nil, true, nil
		}
	}
	if unasked && failed != nil && failed.Message == signInWait {
		return nil, false, errSignIn
	}
	if failed != nil {
		return nil, false, lookError(name, failed)
	}
	lines := strings.Split(out, "\n")
	if !cfg.Gmux {
		m.serverSeen(name, serverOf(out, ""))
		return tmuxNames(lines, m.holder(name)), true, nil
	}
	for _, line := range lines {
		if line != "" {
			names = append(names, line)
		}
	}
	return names, true, nil
}

// gmuxAnswered reports a line whose host has a gmux, which answered before the tmux there was asked.
func gmuxAnswered(out string) bool { return slices.Contains(strings.Split(out, "\n"), gmuxHere) }

// tmuxSaid keeps whether the tmux of a host answered, and logs each new reason of one that did not.
func (m *Manager) tmuxSaid(name string, answered bool, failed *link.OnceError) {
	why := ""
	if !answered {
		// A shell line puts the name of the program before its words.
		why = strings.TrimPrefix(failed.Message, "tmux: ")
	}
	m.follow.mu.Lock()
	news := m.follow.silent[name] != why
	if m.follow.silent == nil {
		m.follow.silent = map[string]string{}
	}
	m.follow.silent[name] = why
	m.follow.mu.Unlock()
	if news && why != "" {
		m.o.Logf("%s: its tmux did not answer, so gmux shows no session of that tmux: %s", name, why)
	}
}

// holder reports, for a host, the tag of a window that a pane of this server shows as a program of its own.
func (m *Manager) holder(name string) func(tag string) bool {
	return func(tag string) bool {
		key, ok := strings.CutPrefix(tag, m.o.Owner+"/")
		if !ok {
			return false
		}
		m.mu.Lock()
		h := m.hosts[name]
		m.mu.Unlock()
		if h == nil {
			return false
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, r := range h.remotes {
			if r.key == key {
				return true
			}
		}
		return false
	}
}

// heldElsewhere reports whether a pane holds the program of a key through another keeper than h.
func (m *Manager) heldElsewhere(h *host, key string) bool {
	m.mu.Lock()
	others := make([]*host, 0, len(m.hosts))
	for _, other := range m.hosts {
		if other != h {
			others = append(others, other)
		}
	}
	m.mu.Unlock()
	for _, other := range others {
		other.mu.Lock()
		// A program that is to end under the other name is that keeper's too, and so is one it took as an orphan.
		_, held := other.orphans[key]
		held = held || slices.Contains(other.kills, key)
		for _, r := range other.remotes {
			held = held || r.key == key
		}
		other.mu.Unlock()
		if held {
			return true
		}
	}
	return false
}

// retag reads the windows of each tmux session this server shows of a host again. A window got its tag.
func (m *Manager) retag(name string) {
	m.mu.Lock()
	mirrors := append([]*host(nil), m.mirrors...)
	m.mu.Unlock()
	for _, h := range mirrors {
		if h.cfg.Name != name {
			continue
		}
		if c := h.connection(); c != nil {
			h.refreshStructure(c)
		}
	}
}

// listed is the line of a session in the plain listing of a gmux: its name, then how many windows it has.
var listed = regexp.MustCompile(`^(.*): \d+ windows \(created `)

// mirrorLine is the end of the line of a mirror in that listing: the host whose session it shows.
var mirrorLine = regexp.MustCompile(` @[^ ]*$`)

// gmuxNames asks the gmux of a host for the names of the sessions a user made there, a line each. A gmux that
// runs no server has none. A gmux from before the flag that prints names is asked for its plain listing, which
// starts no server either. The names are read from that. The server id lists none of its own: a server that shows
// itself shows each view as a session again.
func gmuxNames(cfg Host, id string) (string, *link.OnceError) {
	asks := [][]string{{"session", "list", "--names"}}
	if id != "" {
		asks = append([][]string{{"session", "list", "--names", "--" + UnlessFlag, id}}, asks...)
	}
	for _, ask := range asks {
		out, failed := look(cfg, sessionsWait, ask...)
		if failed == nil || !strings.Contains(failed.Stderr, "unknown flag") {
			return out, failed
		}
	}
	out, failed := look(cfg, sessionsWait, "session", "list")
	if failed != nil {
		if strings.Contains(failed.Stderr, "no server is running") {
			return "", nil
		}
		return "", failed
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if found := listed.FindStringSubmatch(line); found != nil && !mirrorLine.MatchString(line) {
			names = append(names, found[1])
		}
	}
	return strings.Join(names, "\n"), nil
}

// probe checks that a host answers, and that it has a gmux or a tmux gmux speaks to. It makes nothing there.
func probe(cfg Host) error {
	if cfg.Gmux {
		if _, failed := gmuxNames(cfg, ""); failed != nil {
			return lookError(cfg.Name, failed)
		}
		return nil
	}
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
	if said := strings.TrimSpace(out); cfg.auto() && (said == "gmux" || said == probedShell) {
		// A host with neither still runs programs: script keeps them, or they end with their connection.
		return nil
	}
	version, ok := strings.CutPrefix(strings.TrimSpace(out), "tmux ")
	if !ok {
		return fmt.Errorf("%s did not say a tmux version: %q", cfg.Name, strings.TrimSpace(out))
	}
	if !supported(version) {
		return fmt.Errorf("%s runs tmux %s, and gmux needs tmux %s or later", cfg.Name, version, minimumTmux)
	}
	return nil
}

// holdsOurs reports whether a host holds a program of this server that a keeper takes back. This covers a
// window of gmux's session in its tmux, or a program it keeps with script. A gmux host is not asked, and holds
// none.
func (m *Manager) holdsOurs(cfg Host) (bool, error) {
	if cfg.Gmux {
		return false, nil
	}
	var out string
	var failed *link.OnceError
	// A keeper for a tmux the user named takes back only what is in the session with the mark of this server.
	marked := ""
	if cfg.auto() {
		out, failed = once(cfg, sessionsWait, autoWindows(m.o.Owner))
	} else {
		marked = m.o.Owner + " "
		out, failed = look(cfg, sessionsWait, "list-windows", "-a", "-F", "#{"+keeperMark+"} #{"+tagOption+"}")
	}
	// A tmux with no session holds no window. The line still listed the rest.
	answered := failed == nil || noSessions(failed.Stderr)
	if !answered && !gmuxAnswered(out) {
		return false, lookError(cfg.Name, failed)
	}
	m.tmuxSaid(cfg.Name, answered, failed)
	for _, tag := range strings.Split(out, "\n") {
		if strings.HasPrefix(tag, marked+m.o.Owner+"/") {
			return true, nil
		}
	}
	return false, nil
}

// anchorGuard is true in a session that a server marked as its own and that
// holds nothing but its anchor: one window.
func anchorGuard(owner string) string {
	return "#{?#{==:#{" + keeperMark + "}," + owner + "},#{?#{==:#{session_windows},1},#{?" + innerMark + ",1,0},0},0}"
}

// unanchor takes the session of a server away from a tmux host when it holds nothing but its anchor window. One
// tmux command checks and kills, so a window another client makes meanwhile keeps the session. id is the id of the
// session. A session without the mark of this server stays, whatever its name and its windows.
func unanchor(cfg Host, owner, id string, wait time.Duration) error {
	quoted, err := tmuxctl.Quote(id)
	if err != nil {
		return err
	}
	var failed *link.OnceError
	if cfg.auto() {
		_, failed = once(cfg, wait, autoUnanchor(owner, id, anchorGuard(owner), "kill-session -t "+quoted))
	} else {
		_, failed = look(cfg, wait, "if-shell", "-F", "-t", id+":", anchorGuard(owner), "kill-session -t "+quoted)
	}
	if failed != nil && !noSessions(failed.Stderr) {
		return lookError(cfg.Name, failed)
	}
	return nil
}
