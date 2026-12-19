// transport.go holds the transport: how a command reaches the host a link connects to.

package link

import "strings"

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
	// Options are the options gmux adds to the ssh command: only those of a control master.
	Options []string
}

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

// Terminal is the argv that runs a remote command on a terminal. An "ssh" transport asks the host for one, and
// leaves every byte the user types to the command. Any other transport runs the command on the caller's terminal.
func (t Transport) Terminal(remote []string) []string {
	if t.Kind != "ssh" {
		return t.Command(remote)
	}
	argv := append(t.ssh(), "-tt", "-e", "none", t.Dest, "--")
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

// ssh is the ssh command with the options gmux adds.
func (t Transport) ssh() []string {
	argv := []string{"ssh"}
	if len(t.SSH) > 0 {
		argv = append([]string(nil), t.SSH...)
	}
	return append(argv, t.Options...)
}

// StopMaster is the argv that tells the control master of an "ssh" transport
// to take no new channel.
func (t Transport) StopMaster() []string {
	if t.Kind != "ssh" {
		return nil
	}
	return append(t.ssh(), "-O", "stop", t.Dest)
}

// Config is the argv that prints what the ssh of an "ssh" transport reads in its config for the host. It reaches
// no host.
func (t Transport) Config() []string {
	if t.Kind != "ssh" {
		return nil
	}
	return append(t.ssh(), "-G", t.Dest)
}

// CheckMaster is the argv that asks the control master of an "ssh" transport
// whether it runs.
func (t Transport) CheckMaster() []string {
	if t.Kind != "ssh" {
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
