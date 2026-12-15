package hosts

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAnSSHCommandNamesItsHostAndHowItIsReached(t *testing.T) {
	for name, c := range map[string]struct {
		argv []string
		want Host
	}{
		"plain":             {[]string{"ssh", "box"}, Host{Name: "box", Dest: "box"}},
		"a path and a user": {[]string{"/usr/bin/ssh", "me@box"}, Host{Name: "me@box", Dest: "me@box"}},
		"a port names another host": {
			[]string{"ssh", "-p", "2222", "box"}, Host{Name: "box:2222", Dest: "box", SSH: []string{"ssh", "-p", "2222"}},
		},
		"a value in the same argument": {
			[]string{"ssh", "-p2222", "box"}, Host{Name: "box:2222", Dest: "box", SSH: []string{"ssh", "-p", "2222"}},
		},
		"options with no value, in one argument": {
			[]string{"ssh", "-tt4", "-A", "box"}, Host{Name: "box", Dest: "box", SSH: []string{"ssh", "-4"}},
		},
		"a config, a key, a jump and a user": {
			[]string{"ssh", "-F", "cfg", "-i", "key", "-J", "jump", "-l", "me", "box"},
			Host{Name: "box", Dest: "box", SSH: []string{"ssh", "-F", "cfg", "-i", "key", "-J", "jump", "-l", "me"}},
		},
		"a command on the host is not part of it": {
			[]string{"ssh", "box", "tmux", "-p", "9"}, Host{Name: "box", Dest: "box"},
		},
		"the user's own forwards and master stay with the user": {
			[]string{"ssh", "-L", "8080:localhost:80", "-o", "ControlMaster=yes", "-o", "LocalForward 1 a:2", "-o", "ProxyJump=j", "box"},
			Host{Name: "box", Dest: "box", SSH: []string{"ssh", "-o", "ProxyJump=j"}},
		},
		"after two dashes": {[]string{"ssh", "-v", "--", "box"}, Host{Name: "box", Dest: "box"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := FromSSH(c.argv)
			assert.True(t, ok)
			assert.Equal(t, c.want, got)
			assert.NoError(t, got.Check(), "the host can be reached as it is written")
		})
	}
}

func TestACommandThatOpensNoShellOnAHostNamesNone(t *testing.T) {
	for name, argv := range map[string][]string{
		"not ssh":             {"scp", "file", "box:"},
		"no arguments":        {"ssh"},
		"no destination":      {"ssh", "-v"},
		"a master command":    {"ssh", "-O", "exit", "box"},
		"a query":             {"ssh", "-Q", "cipher"},
		"the version":         {"ssh", "-V"},
		"a forward of stdio":  {"ssh", "-W", "a:22", "jump"},
		"an option cut short": {"ssh", "-p"},
	} {
		t.Run(name, func(t *testing.T) {
			_, ok := FromSSH(argv)
			assert.False(t, ok)
		})
	}
}
