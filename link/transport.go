// transport.go holds the transport: how a command reaches the host a link connects to.

package link

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Transport says how a command is run on a host.
type Transport struct {
	// Kind is "ssh", "command" or "local".
	Kind string
	// Dest is the ssh destination of an "ssh" transport.
	Dest string
	// Argv is the command prefix of a "command" transport, for example docker exec -i box.
	Argv []string
	// SSH is the ssh command of an "ssh" transport, with any options the user gave it. Empty is ssh.
	SSH []string
	// Options are the options gmux adds to the ssh command for one use of it.
	Options []string
	// Native is gmux's own ssh to the host.
	Native *Native
	// Forwards has the connection open the ports of the ssh config.
	Forwards bool
	// noTouch leaves out each key that waits for a touch.
	noTouch bool
	// Master is the socket of the control master gmux owns for the host.
	Master string
	// Persist is how long that master outlives its last connection.
	Persist time.Duration
	// Config is what the user's ssh config said last of the host.
	Config Config
	// Probe asks ssh what its config says now. It can take seconds: only a try that holds no lock calls it.
	Probe func() Config
}

// Config is what the user's ssh config says of a host and gmux must not talk over.
type Config struct {
	// Proxied is set for a host behind a jump host or a proxy command.
	Proxied bool
	// Timed is set when the config has a ConnectTimeout of its own.
	Timed   bool
	Command bool
}

// resolved is the transport with what Probe says now. A transport with no Probe is as it was.
func (t Transport) resolved() Transport {
	if t.Kind == "ssh" && t.Probe != nil {
		t.Config = t.Probe()
	}
	return t
}

// Ready makes the directory of the master's socket. A cleaner of temporary files can take it while the server runs.
func (t Transport) Ready() {
	if t.Kind == "ssh" && t.Master != "" {
		_ = os.MkdirAll(filepath.Dir(t.Master), 0o700)
	}
}

const (
	// ConnectWait is how long ssh may take to reach a host, in seconds. A busy host is slow to say its first word.
	ConnectWait = 10
	// ProxyWait is how long ssh may take to reach a host behind a jump host, in seconds.
	ProxyWait = 120
	// AliveEvery, in seconds, and AliveMisses make ssh end a connection whose host stopped answering.
	AliveEvery, AliveMisses = 2, 4
)

// Command is the argv that runs a remote command through the transport. An unknown kind has no argv.
func (t Transport) Command(remote []string) []string {
	switch t.Kind {
	case "local":
		return remote
	case "command":
		return append(append([]string(nil), t.Argv...), remote...)
	case "ssh":
		return append(append(t.ssh(), "-T", t.Dest, "--"), quoted(remote)...)
	}
	return nil
}

// Terminal is the argv that runs a remote command on a terminal. An "ssh" transport asks the host for one, on a
// connection of its own: the program ends with it. Any other transport uses the caller's terminal.
func (t Transport) Terminal(remote []string) []string {
	// The master of the host holds the ports, and not each program.
	t.Forwards = false
	if t.Kind != "ssh" {
		return t.Command(remote)
	}
	argv := append(append(t.base(), t.private()...), "-o", "ControlPath=none", "-tt", "-e", "none", t.Dest, "--")
	return append(argv, quoted(remote)...)
}

// remoteLine is a remote command as the login shell of the host reads it.
func remoteLine(remote []string) string { return strings.Join(quoted(remote), " ") }

func quoted(remote []string) []string {
	out := make([]string, len(remote))
	for i, word := range remote {
		out[i] = quote(word)
	}
	return out
}

// private keeps a connection of gmux apart from the user's own, and bounds how long it takes to reach the host.
func (t Transport) private() []string {
	var argv []string
	if !t.Forwards {
		argv = append(argv, "-o", "ClearAllForwardings=yes")
	}
	if t.Config.Command {
		argv = append(argv, "-o", "RemoteCommand=none")
	}
	switch {
	case t.Config.Timed:
		return argv
	case t.Config.Proxied:
		return append(argv, "-o", "ConnectTimeout="+strconv.Itoa(ProxyWait))
	}
	return append(argv, "-o", "ConnectTimeout="+strconv.Itoa(ConnectWait))
}

// alive makes ssh end a connection whose host stopped answering.
var alive = []string{"-o", "ServerAliveInterval=" + strconv.Itoa(AliveEvery), "-o", "ServerAliveCountMax=" + strconv.Itoa(AliveMisses)}

// base is the ssh command with the options of one use.
func (t Transport) base() []string {
	argv := []string{"ssh"}
	if len(t.SSH) > 0 {
		argv = append([]string(nil), t.SSH...)
	}
	return append(argv, t.Options...)
}

// ssh is the ssh command with the options gmux adds. Every connection is gmux's own: it rides the master gmux
// owns, or none. The control master of the user's ssh config carries nothing of gmux, and gmux sends it no command.
func (t Transport) ssh() []string {
	argv := append(append(t.base(), t.private()...), alive...)
	if t.Master == "" {
		return append(argv, "-o", "ControlPath=none")
	}
	return append(argv, "-o", "ControlMaster=auto", "-o", "ControlPath="+t.Master,
		"-o", "ControlPersist="+strconv.Itoa(max(1, int(t.Persist/time.Second))))
}

// quote makes a word reach the remote login shell whole. ssh joins its arguments with spaces, and that shell splits
// them again.
func quote(word string) string {
	if word == "" {
		return "''"
	}
	for i := 0; i < len(word); i++ {
		if !plainByte(word[i]) {
			return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
		}
	}
	return word
}

// plainByte reports whether a shell reads the byte as itself.
func plainByte(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	return strings.IndexByte("_@%+=:,./-", c) >= 0
}
