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
	// Master is the socket of the control master gmux owns for the host.
	Master string
	// Persist is how long that master outlives its last connection.
	Persist time.Duration
	// Proxied says the user's ssh config reaches the host through a jump host or a proxy command.
	Proxied bool
	// Probe asks ssh how it reaches the host now. It can take seconds: only a try that holds no lock calls it.
	Probe func() bool
}

// resolved is the transport with what Probe says now. A transport with no Probe is as it was.
func (t Transport) resolved() Transport {
	if t.Kind == "ssh" && t.Probe != nil {
		t.Proxied = t.Probe()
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
	// AliveEvery, in seconds, and AliveMisses make ssh end a connection whose host stopped answering. Together they
	// give a busy host ten seconds.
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
		argv := append(t.ssh(), "-T", t.Dest, "--")
		for _, word := range remote {
			argv = append(argv, quote(word))
		}
		return argv
	}
	return nil
}

// Terminal is the argv that runs a remote command on a terminal. An "ssh" transport asks the host for one, on a
// connection of its own: the program ends with it. Any other transport uses the caller's terminal.
func (t Transport) Terminal(remote []string) []string {
	if t.Kind != "ssh" {
		return t.Command(remote)
	}
	argv := append(append(t.base(), t.private()...), "-o", "ControlPath=none", "-tt", "-e", "none", t.Dest, "--")
	for _, word := range remote {
		argv = append(argv, quote(word))
	}
	return argv
}

// riding makes an ssh open its channel on a control master that runs, and nowhere else: it makes no master.
var riding = []string{"-o", "ControlMaster=no", "-o", "PubkeyAuthentication=no", "-o", "BatchMode=yes"}

// Riding is the transport for a try that a control master carries. Any transport but "ssh" is as it was.
func (t Transport) Riding() Transport {
	if t.Kind == "ssh" {
		// ssh keeps the first value of an option, so these go before the options gmux adds.
		t.Options = append(append([]string(nil), riding...), t.Options...)
	}
	return t
}

// private keeps a connection of gmux apart from the user's own, and bounds how long it takes to reach the host.
func (t Transport) private() []string {
	wait := ConnectWait
	if t.Proxied {
		wait = ProxyWait
	}
	return []string{"-o", "ClearAllForwardings=yes", "-o", "ConnectTimeout=" + strconv.Itoa(wait)}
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

// CheckMaster is the argv that asks the control master gmux owns for an "ssh"
// transport whether it runs.
func (t Transport) CheckMaster() []string {
	if t.Kind != "ssh" || t.Master == "" {
		return nil
	}
	return append(t.ssh(), "-O", "check", t.Dest)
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
