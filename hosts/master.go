// master.go holds the choice of a control master for an ssh host: the user's, or one gmux owns.

package hosts

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
)

// configWait bounds the time ssh may take to print its config for a host.
const configWait = 5 * time.Second

// mastered gives an ssh host a master gmux owns when the user's ssh keeps none that lasts. Every connection of
// gmux to the host then rides one sign-in, and a user with a security key touches it one time. The answer for a
// host is kept, so all its links agree. A host whose socket path is too long keeps the connections it has.
func (m *Manager) mastered(cfg Host) Host {
	t := cfg.Transport()
	if t.Kind != "ssh" || cfg.OwnMaster {
		return cfg
	}
	key := cfg.masterKey()
	m.gateMu.Lock()
	own, known := m.owned[key]
	m.gateMu.Unlock()
	if !known {
		own = m.needsMaster(cfg)
		m.gateMu.Lock()
		m.owned[key] = own
		m.gateMu.Unlock()
	}
	cfg.OwnMaster = own
	return cfg
}

// needsMaster reports whether gmux must own the master of a host, and can.
func (m *Manager) needsMaster(cfg Host) bool {
	ctx, cancel := context.WithTimeout(context.Background(), configWait)
	defer cancel()
	argv := cfg.Transport().Config()
	out, err := pty.Output(exec.CommandContext(ctx, argv[0], argv[1:]...))
	if err != nil {
		m.o.Logf("%s: gmux keeps no control master: %s did not print the config: %v", cfg.Name, strings.Join(argv, " "), err)
		return false
	}
	if userMaster(string(out)) {
		return false
	}
	if err := checkMasterSocket(m.o.ControlDir, cfg.masterKey()); err != nil {
		m.o.Logf("%s: gmux keeps no control master: %v", cfg.Name, err)
		return false
	}
	if err := os.MkdirAll(m.o.ControlDir, 0o700); err != nil {
		m.o.Logf("%s: gmux keeps no control master: %v", cfg.Name, err)
		return false
	}
	m.o.Logf("%s: ssh keeps no control master that lasts %v, so gmux keeps one", cfg.Name, masterPersist)
	return true
}

// userMaster reports whether an ssh config, as `ssh -G` prints it, keeps a control master that outlives its last
// connection by masterPersist.
func userMaster(config string) bool {
	values := map[string]string{}
	lines := bufio.NewScanner(strings.NewReader(config))
	for lines.Scan() {
		key, value, _ := strings.Cut(lines.Text(), " ")
		values[strings.ToLower(key)] = strings.TrimSpace(value)
	}
	switch strings.ToLower(values["controlmaster"]) {
	case "", "false", "no":
		return false
	}
	if path := values["controlpath"]; path == "" || path == "none" {
		return false
	}
	switch persist := strings.ToLower(values["controlpersist"]); persist {
	case "yes", "true":
		return true
	default:
		seconds, err := strconv.Atoi(persist)
		// Zero is a master with no end.
		return err == nil && (seconds == 0 || time.Duration(seconds)*time.Second >= masterPersist)
	}
}
