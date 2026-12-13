// sshargs.go reads the host of an ssh command a user ran, from its arguments.

package hosts

import (
	"github.com/wow-look-at-my/go-containers/set"
	"path/filepath"
	"strings"
)

// The options of ssh that take a value, and those of them that say how the host is reached.
const (
	sshValued = "BbcDEeFIiJLlmOopQRSWw"
	sshReach  = "FiJlop"
)

// sshNoHost are the options of ssh with which it opens no session of a shell on a host.
const sshNoHost = "OQVW"

// sshOwn are the -o options that belong to the connection the user made, and
// not to a second one.
var sshOwn = set.Of[string]("remotecommand", "requesttty", "localforward", "remoteforward", "dynamicforward", "controlmaster", "controlpath",
	"controlpersist", "forkafterauthentication", "sessiontype", "stdinnull", "batchmode")

// FromSSH reads the host an ssh command reaches. The arguments are those of the process: the program first. The
// host has the options of the command that say how it is reached, such as the port and the key. ok is false for a
// command that is not ssh, and for one that opens no shell session.
func FromSSH(argv []string) (h Host, ok bool) {
	if len(argv) < 2 || filepath.Base(argv[0]) != "ssh" {
		return Host{}, false
	}
	var reach []string
	port, dest := "", ""
	for i := 1; i < len(argv) && dest == ""; i++ {
		arg := argv[i]
		if arg == "--" {
			if i+1 < len(argv) {
				dest = argv[i+1]
			}
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			dest = arg
			break
		}
		// One argument can hold several options, and the value of the last one.
		for j := 1; j < len(arg); j++ {
			opt := arg[j]
			if strings.IndexByte(sshNoHost, opt) >= 0 {
				return Host{}, false
			}
			if strings.IndexByte(sshValued, opt) < 0 {
				if opt == '4' || opt == '6' {
					reach = append(reach, "-"+string(opt))
				}
				continue
			}
			value := arg[j+1:]
			if value == "" {
				i++
				if i >= len(argv) {
					return Host{}, false
				}
				value = argv[i]
			}
			if opt == 'p' {
				port = value
			}
			if strings.IndexByte(sshReach, opt) >= 0 && (opt != 'o' || !ownOption(value)) {
				reach = append(reach, "-"+string(opt), value)
			}
			break
		}
	}
	if dest == "" || strings.HasPrefix(dest, "-") {
		return Host{}, false
	}
	h = Host{Name: dest, Dest: dest}
	if port != "" {
		// Ports of one machine are hosts.
		h.Name = dest + ":" + port
	}
	if len(reach) > 0 {
		h.SSH = append([]string{"ssh"}, reach...)
	}
	return h, true
}

// ownOption reports whether the value of a -o option belongs to the user's own connection.
func ownOption(value string) bool {
	key, _, _ := strings.Cut(strings.ReplaceAll(value, "=", " "), " ")
	key = strings.ToLower(strings.TrimSpace(key))
	for own := range sshOwn.All() {
		if key == own {
			return true
		}
	}
	return false
}
