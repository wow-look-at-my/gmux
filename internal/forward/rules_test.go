package forward

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-containers/set"

	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// dumped writes a rule as ssh -G writes a forward.
func dumped(rule Rule) string {
	place := func(host, path string, port int) string {
		if path != "" {
			return " " + path
		}
		return fmt.Sprintf(" [%s]:%d", host, port)
	}
	listen := place(strings.TrimSuffix(rule.ListenHost, "*"), rule.ListenPath, rule.ListenPort)
	if rule.ListenHost == "" && rule.ListenPath == "" {
		listen = fmt.Sprintf(" %d", rule.ListenPort)
	}
	switch rule.Kind {
	case Local:
		return "localforward" + listen + place(rule.Host, rule.Path, rule.Port)
	case Dynamic:
		return "dynamicforward" + listen
	case RemoteDynamic:
		return "remoteforward" + listen + " [socks]:0"
	}
	return "remoteforward" + listen + place(rule.Host, rule.Path, rule.Port)
}

func TestTheForwardsOfAConfigAreTheOnesSSHReads(t *testing.T) {
	t.Setenv("FORWARD_PLACE", "/tmp/of env.sock")
	t.Setenv("FORWARD_PORT", "8099")
	lines := []string{
		"LocalForward 8080 db:5432",
		"LocalForward 8080 db:5432",
		"LocalForward 8081 [::1]:80",
		"LocalForward [::1]:8082 db:http",
		"LocalForward localhost:8083 db:80",
		"LocalForward :8084 db:80",
		"LocalForward /tmp/a.sock /tmp/b.sock",
		"LocalForward 8085 /tmp/b.sock",
		"LocalForward 127.0.0.1:8086 /tmp/b.sock",
		"LocalForward /tmp/a2.sock db:80",
		`LocalForward 8087 /tmp/with\\:colon`,
		"LocalForward ${FORWARD_PORT} ${FORWARD_PLACE}",
		"DynamicForward 1080",
		"DynamicForward [::1]:1081",
		"RemoteForward 9000 db:80",
		"RemoteForward 0 db:80",
		"RemoteForward box:9001 db:80",
		"RemoteForward /tmp/r.sock db:80",
		"RemoteForward /tmp/r2.sock /tmp/b.sock",
		"RemoteForward 9002",
		"RemoteForward 0.0.0.0:9003",
	}
	conf := resolve(t, lines...)
	rules, err := Rules(conf)
	require.NoError(t, err)
	var ours []string
	for _, rule := range rules {
		ours = append(ours, dumped(rule))
	}
	config := filepath.Join(t.TempDir(), "config")
	write(t, config, "Host t\n"+strings.Join(lines, "\n")+"\n")
	out, err := exec.Command("ssh", "-G", "-F", config, "t").Output()
	require.NoError(t, err)
	// ssh lists a local forward to a socket as a dynamic one too.
	twice := set.New[string]()
	var theirs []string
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSpace(line)
		word, rest, _ := strings.Cut(line, " ")
		if word == "localforward" {
			listen, _, _ := strings.Cut(rest, " ")
			twice.Add("dynamicforward " + listen)
		}
		if strings.HasSuffix(word, "forward") {
			theirs = append(theirs, line)
		}
	}
	theirs = slices.DeleteFunc(theirs, twice.Contains)
	assert.ElementsMatch(t, theirs, ours)
}

func TestAPathWithASpaceIsOnePath(t *testing.T) {
	rules, err := Rules(resolve(t, `LocalForward "/tmp/a b.sock" /tmp/c`, `RemoteForward 9000 "/tmp/d e"`))
	require.NoError(t, err)
	assert.Equal(t, []Rule{
		{Kind: Local, ListenPath: "/tmp/a b.sock", Path: "/tmp/c"}, {Kind: Remote, ListenPort: 9000, Path: "/tmp/d e"},
	}, rules)
	conf, err := sshconf.Resolve(t.Context(), []string{"-F", "none", "-L", "/tmp/a b.sock:db:80"}, "box")
	require.NoError(t, err)
	rules, err = Rules(conf)
	require.NoError(t, err)
	assert.Equal(t, []Rule{{Kind: Local, ListenPath: "/tmp/a b.sock", Host: "db", Port: 80}}, rules)
	for _, line := range []string{"LocalForward 8080 db:80 more", "DynamicForward 1080 1081"} {
		config := filepath.Join(t.TempDir(), "config")
		write(t, config, line+"\n")
		_, err := sshconf.Resolve(t.Context(), []string{"-F", config}, "box")
		assert.Error(t, err, line)
	}
}

func TestTheCommandLineAddsForwardsInOneWord(t *testing.T) {
	conf, err := sshconf.Resolve(t.Context(), []string{
		"-F", "none", "-L", "[::1]:8080:db:5432", "-L", "/tmp/%n.sock:/tmp/%%b", "-R", "9000:db:80", "-R", "9001", "-D", "*:1080",
	}, "box")
	require.NoError(t, err)
	rules, err := Rules(conf)
	require.NoError(t, err)
	assert.Equal(t, []Rule{
		{Kind: Local, ListenHost: "::1", ListenPort: 8080, Host: "db", Port: 5432},
		{Kind: Local, ListenPath: "/tmp/box.sock", Path: "/tmp/%b"},
		{Kind: Dynamic, ListenHost: "*", ListenPort: 1080},
		{Kind: Remote, ListenPort: 9000, Host: "db", Port: 80},
		{Kind: RemoteDynamic, ListenPort: 9001},
	}, rules)
}

func TestABadForwardIsRefused(t *testing.T) {
	for _, line := range []string{
		"LocalForward 0 db:80", "LocalForward 8080 db", "LocalForward 8080 db:0", "LocalForward 8080 db:x:80",
		"LocalForward 70000 db:80", "LocalForward [::1:8080 db:80", "LocalForward [::1]x:8080 db:80",
		"LocalForward 8080", "LocalForward /tmp/a:80 /tmp/b", "LocalForward 1:2:3 db:80", `LocalForward 8080 "db:80\\"`,
		"LocalForward 8080 ${FORWARD_NOT_SET}:80", "LocalForward 8080 /tmp/%Q", "LocalForward 8080 /" + strings.Repeat("a", 108),
		"DynamicForward 0", "DynamicForward 1:2:3", "DynamicForward nosuchservice", "RemoteForward 1:2:3:4:5",
	} {
		_, err := Rules(resolve(t, line))
		assert.Error(t, err, line)
	}
}

func TestClearAllForwardingsLeavesNone(t *testing.T) {
	conf := resolve(t, "LocalForward 8080 db:80", "ClearAllForwardings yes", "Tunnel yes")
	rules, err := Rules(conf)
	require.NoError(t, err)
	assert.Empty(t, rules)
	tunnel, name, err := OpenTunnel(nil, conf, Options{})
	require.NoError(t, err)
	assert.Nil(t, tunnel)
	assert.Empty(t, name)
}

func TestPermitRemoteOpenBoundsTheTargets(t *testing.T) {
	for _, one := range []struct {
		line        string
		yes, no     []string
		wrong, open bool
	}{
		{line: "PermitRemoteOpen any", open: true},
		{line: "PermitRemoteOpen none", no: []string{"db"}},
		{line: "PermitRemoteOpen db:80 [::1]:*", yes: []string{"db", "::1"}, no: []string{"DB", "other"}},
		{line: "PermitRemoteOpen *:80", yes: []string{"db", "other"}},
		{line: "PermitRemoteOpen db", wrong: true},
		{line: "PermitRemoteOpen db:0", wrong: true},
	} {
		list, all, err := permits(resolve(t, one.line))
		if one.wrong {
			assert.Error(t, err, one.line)
			continue
		}
		require.NoError(t, err, one.line)
		assert.Equal(t, one.open, all, one.line)
		f := &Forwards{permits: list, everywhere: all}
		for _, host := range one.yes {
			assert.True(t, f.permitted(host, 80), "%s: %s", one.line, host)
		}
		for _, host := range one.no {
			assert.False(t, f.permitted(host, 80), "%s: %s", one.line, host)
		}
	}
	list, _, err := permits(resolve(t, "PermitRemoteOpen db:80"))
	require.NoError(t, err)
	assert.False(t, list[0].allows("db", 81))
}
