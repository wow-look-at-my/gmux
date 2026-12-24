// cmdline.go reads the options of an ssh command into a Config.

package sshconf

import (
	"fmt"
	"os"
	"strings"

	"github.com/wow-look-at-my/go-containers/set"
)

// flags are the options with no value, and the settings each stands for.
var flags = map[byte][]string{
	'2': nil, 'T': {"requesttty=no"}, 't': {"requesttty=yes"}, 'n': {"stdinnull=yes"}, 'y': nil,
	'4': {"addressfamily=inet"}, '6': {"addressfamily=inet6"}, 'A': {"forwardagent=yes"}, 'a': {"forwardagent=no"},
	'C': {"compression=yes"}, 'f': {"forkafterauthentication=yes", "stdinnull=yes"}, 'g': {"gatewayports=yes"},
	'K': {"gssapiauthentication=yes", "gssapidelegatecredentials=yes"}, 'k': {"gssapidelegatecredentials=no"},
	'M': {"controlmaster=yes"}, 'N': {"sessiontype=none", "requesttty=no"}, 'q': {"loglevel=quiet"}, 's': {"sessiontype=subsystem"},
	'v': {"loglevel=debug1"}, 'X': {"forwardx11=yes"}, 'x': {"forwardx11=no"}, 'Y': {"forwardx11=yes", "forwardx11trusted=yes"},
}

// valued are the options that take a value and stand for a setting.
var valued = map[byte]string{
	'B': "bindinterface", 'b': "bindaddress", 'c': "ciphers", 'D': "dynamicforward", 'e': "escapechar", 'I': "pkcs11provider",
	'i': "identityfile", 'L': "localforward", 'l': "user", 'm': "macs", 'P': "tag", 'p': "port", 'R': "remoteforward",
	'S': "controlpath",
}

// elsewhere are the options that name a file of the ssh program's own.
var elsewhere = set.Of[byte]('E')

func (r *reader) commandLine(args []string) error {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if len(arg) < 2 || arg[0] != '-' {
			return fmt.Errorf("%q is not an option of ssh", arg)
		}
		for j := 1; j < len(arg); j++ {
			opt := arg[j]
			if settings, ok := flags[opt]; ok {
				for _, setting := range settings {
					name, value, _ := strings.Cut(setting, "=")
					r.c.first(name, value)
				}
				continue
			}
			value := arg[j+1:]
			if value == "" {
				i++
				if i >= len(args) {
					return fmt.Errorf("-%c has no value", opt)
				}
				value = args[i]
			}
			if err := r.option(opt, value); err != nil {
				return err
			}
			break
		}
	}
	return nil
}

func (r *reader) option(opt byte, value string) error {
	switch opt {
	case 'F':
		r.c.file = value
		return nil
	case 'J':
		r.jump(value)
		return nil
	case 'w':
		r.c.first("tunnel", "point-to-point")
		if !strings.Contains(value, ":") {
			value += ":any"
		}
		r.c.first("tunneldevice", value)
		return nil
	case 'o':
		keyword, _, _ := strings.Cut(strings.TrimLeft(strings.ReplaceAll(value, "=", " "), blank), " ")
		switch strings.ToLower(keyword) {
		case "host", "match", "include":
			return fmt.Errorf("-o %s is not an option", value)
		}
		return r.line(value, &block{active: true, own: true}, 0)
	}
	if elsewhere.Contains(opt) {
		return nil
	}
	keyword, ok := valued[opt]
	if !ok {
		return fmt.Errorf("-%c does not say how a host is reached", opt)
	}
	if opt == 'l' {
		r.typed = r.c.values["user"] == ""
	}
	if opt == 'i' {
		path, err := r.c.tilde(value)
		if err != nil {
			return err
		}
		if _, err := os.Stat(path); err != nil {
			return nil
		}
	}
	return r.set(keyword, value, []string{value}, true)
}
