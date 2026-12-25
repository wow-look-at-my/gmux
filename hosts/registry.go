// registry.go holds the hosts the user named, kept in a file.

// Package hosts reaches the other hosts gmux runs programs on. It keeps one link to each host, and tmux on the far
// side keeps the programs alive between links.
package hosts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
)

// Host is a place programs run, and how to reach it.
type Host struct {
	Name string `json:"name"`
	// Kind is how the host is reached: "ssh", "command" or "local". Empty is "ssh".
	Kind string `json:"kind,omitempty"`
	// Dest is the ssh destination. Empty is the name.
	Dest string `json:"dest,omitempty"`
	// Via is the command of a "command" host, which runs a command on the host, such as docker exec -i box.
	Via []string `json:"via,omitempty"`
	// Tmux is the tmux command on the host. Empty is tmux.
	Tmux []string `json:"tmux,omitempty"`
	// Session is the tmux session that holds gmux's windows on the host. Empty is gmux.
	Session string `json:"session,omitempty"`
	// SSH is the ssh command of an ssh host, with any options of the user's, such as ssh -F file. Empty is ssh.
	SSH []string `json:"ssh,omitempty"`
	// Gmux says the host keeps the programs with a gmux of its own rather than with tmux.
	Gmux bool `json:"gmux,omitempty"`
	// Forwards has gmux open the ports and the tunnel of the ssh config.
	Forwards bool `json:"forwards,omitempty"`
	// Share has gmux run on the connection that the control master of the ssh config has, while it runs.
	Share bool `json:"share,omitempty"`
	// Lend has each ssh of the user run on the connection of gmux, where the ssh config has a ControlMaster.
	Lend bool `json:"lend,omitempty"`

	// controlDir is where gmux keeps the sockets of the masters it owns. The manager sets it.
	controlDir string
	// config is what the user's ssh config said last of the host. probe asks ssh again. The manager sets both.
	config link.Config
	probe  func() link.Config
	// unasked is set for a look nobody asked for. Such a look signs in with no key that waits for a touch.
	unasked bool
	// gate is the gate of the host's ssh destination, for a one-shot command. The manager sets it.
	gate *link.Gate
	// native is gmux's own ssh to the host. The manager sets it.
	native *link.Native
}

// Transport is how a link reaches the host.
func (h Host) Transport() link.Transport {
	switch h.Kind {
	case "local":
		return link.Transport{Kind: "local"}
	case "command":
		return link.Transport{Kind: "command", Argv: h.Via}
	}
	dest := h.Dest
	if dest == "" {
		dest = h.Name
	}
	t := link.Transport{Kind: "ssh", Dest: dest, SSH: h.SSH, Config: h.config, Probe: h.probe, Native: h.native, Forwards: h.Forwards}
	if h.Gmux {
		// The gmux there compresses the stream itself, so ssh must not compress it a second time.
		t.Options = []string{"-o", "Compression=no"}
	}
	dir := h.controlDir
	if dir == "" {
		dir = DefaultControlDir()
	}
	// A socket path that is too long leaves the host with no master: each connection then signs in for itself.
	if checkMasterSocket(dir, h.masterKey()) == nil {
		t.Master, t.Persist = masterSocket(dir, h.masterKey()), masterPersist
	}
	return t
}

// masterPersist is how long a master gmux owns outlives its last connection.
const masterPersist = time.Minute

// masterKey names the master gmux owns for the host: the host's name, and how
// ssh reaches it.
func (h Host) masterKey() string {
	words := append([]string{h.Name, h.Dest}, h.SSH...)
	if h.Forwards {
		words = append(words, "forwards")
	}
	if h.Share {
		words = append(words, "share")
	}
	if h.Lend {
		words = append(words, "lend")
	}
	return strings.Join(words, "\x00")
}

// maxMasterSocket is the longest path gmux gives ssh for the socket of a master.
const maxMasterSocket = 86

// masterSocket is the socket of the ssh master gmux owns for a host. ssh's
// own %C is too long.
func masterSocket(dir, host string) string {
	sum := sha256.Sum256([]byte(host))
	return filepath.Join(dir, hex.EncodeToString(sum[:8]))
}

// checkMasterSocket refuses a socket path that a host cannot take. ssh ends with no master when the path is too long.
func checkMasterSocket(dir, host string) error {
	socket := masterSocket(dir, host)
	if len(socket) > maxMasterSocket {
		return fmt.Errorf("the socket of the ssh master, %s, is %d bytes and a host takes %d: set XDG_RUNTIME_DIR to a shorter directory",
			socket, len(socket), maxMasterSocket)
	}
	return nil
}

// DefaultControlDir is where gmux keeps the sockets of the ssh masters it owns: a directory only the user reads.
func DefaultControlDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "gmux", "ssh")
	}
	return filepath.Join(os.TempDir(), "gmux-"+strconv.Itoa(os.Getuid()), "ssh")
}

// tmux is the tmux command on the host.
func (h Host) tmux() []string {
	switch {
	case len(h.Tmux) > 0:
		return h.Tmux
	case h.Gmux:
		return []string{"gmux"}
	}
	return []string{"tmux"}
}

// session is the tmux session that holds gmux's windows.
func (h Host) session() string {
	if h.Session == "" {
		return "gmux"
	}
	return h.Session
}

var (
	nameRule    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@:-]*$`)
	sessionRule = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// Check reports a host that cannot be reached as it is written.
func (h Host) Check() error {
	if !nameRule.MatchString(h.Name) {
		return fmt.Errorf("a host name is letters, digits and . _ @ : -, not %q", h.Name)
	}
	if h.Name == "local" {
		return errors.New("local names this machine, so no host takes it")
	}
	if h.Session != "" && !sessionRule.MatchString(h.Session) {
		return fmt.Errorf("a tmux session name is letters, digits, _ and -, not %q", h.Session)
	}
	if len(h.SSH) > 0 && h.Kind != "" && h.Kind != "ssh" {
		return errors.New("only an ssh host has an ssh command")
	}
	if h.Dest != "" && h.Kind != "" && h.Kind != "ssh" {
		return errors.New("only an ssh host has a destination")
	}
	switch h.Kind {
	case "", "ssh", "local":
	case "command":
		if len(h.Via) == 0 {
			return errors.New("a command host needs the command that reaches it")
		}
	default:
		return fmt.Errorf("a host is reached by ssh, a command or locally, not %q", h.Kind)
	}
	return nil
}

// Registry is the hosts the user named.
type Registry struct {
	Hosts []Host `json:"hosts"`
}

// FileEnv names the variable that overrides the file of the registry.
const FileEnv = "GMUX_CONFIG"

// DefaultFile is where the registry lives: the file the environment names, else the user's configuration
// directory.
func DefaultFile() string {
	if path := os.Getenv(FileEnv); path != "" {
		return path
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "gmux", "hosts.json")
}

// Load reads the registry. A file that does not exist is an empty registry.
func Load(path string) (Registry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Registry{}, nil
	}
	if err != nil {
		return Registry{}, err
	}
	var r Registry
	if err := json.Unmarshal(data, &r); err != nil {
		return Registry{}, fmt.Errorf("%s: %w", path, err)
	}
	for _, h := range r.Hosts {
		if err := h.Check(); err != nil {
			return Registry{}, fmt.Errorf("%s: %w", path, err)
		}
	}
	return r, nil
}

// Save writes the registry. Another reader sees the file or the new one,
// never half of one.
func (r Registry) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "\t")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hosts-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Put adds a host, or replaces the one of the same name.
func (r *Registry) Put(h Host) {
	for i := range r.Hosts {
		if r.Hosts[i].Name == h.Name {
			r.Hosts[i] = h
			return
		}
	}
	r.Hosts = append(r.Hosts, h)
}

// Remove takes a host away, and reports whether it was there.
func (r *Registry) Remove(name string) bool {
	for i := range r.Hosts {
		if r.Hosts[i].Name == name {
			r.Hosts = append(r.Hosts[:i], r.Hosts[i+1:]...)
			return true
		}
	}
	return false
}

// Find is the host of a name. A name nobody registered is an ssh destination.
func (r Registry) Find(name string) Host {
	for _, h := range r.Hosts {
		if h.Name == name {
			return h
		}
	}
	return Host{Name: name}
}
