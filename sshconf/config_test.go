package sshconf

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// asked runs ssh itself for its own reading of the config.
func asked(t *testing.T, args []string, dest string) (map[string][]string, bool) {
	t.Helper()
	out, err := exec.Command("ssh", append(append(slices.Clone(args), "-G"), dest)...).Output()
	if err != nil {
		return nil, false
	}
	says := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, value, _ := strings.Cut(line, " ")
		says[name] = append(says[name], value)
	}
	return says, true
}

// agrees fails the test for each setting ssh reads another way.
func agrees(t *testing.T, args []string, dest string) {
	t.Helper()
	want, ok := asked(t, args, dest)
	got, err := Resolve(t.Context(), args, dest)
	if !ok {
		assert.Error(t, err, "%s: ssh refuses this config", dest)
		return
	}
	require.NoError(t, err, dest)
	assert.Equal(t, want["hostname"], []string{got.HostName}, dest)
	assert.Equal(t, want["user"], []string{got.User}, dest)
	assert.Equal(t, want["port"], []string{strconv.Itoa(got.Port)}, dest)
	for _, name := range []string{"identityfile", "certificatefile", "sendenv", "setenv"} {
		if name == "identityfile" && len(got.List(name)) == 0 {
			continue
		}
		assert.ElementsMatch(t, want[name], got.List(name), "%s: %s", dest, name)
	}
	for _, name := range []string{"proxycommand", "proxyjump", "hostkeyalias", "bindaddress", "preferredauthentications"} {
		value := got.Value(name)
		if strings.EqualFold(value, "none") {
			value = ""
		}
		assert.Equal(t, strings.Join(want[name], ""), value, "%s: %s", dest, name)
	}
	for _, name := range []string{"identitiesonly", "forwardagent", "compression", "batchmode", "forwardx11"} {
		// A newer ssh has no word for the value -C gives to Compression, which switches it on.
		on := want[name][0] == "yes" || want[name][0] == "true" || want[name][0] == "UNKNOWN"
		assert.Equal(t, on, got.Yes(name), "%s: %s", dest, name)
	}
	for _, name := range []string{"addressfamily", "numberofpasswordprompts", "connectionattempts", "serveralivecountmax"} {
		assert.Equal(t, want[name][0], got.Value(name), "%s: %s", dest, name)
	}
	own, _, err := got.KnownHosts()
	require.NoError(t, err)
	assert.Equal(t, want["userknownhostsfile"][0], strings.Join(own, " "), dest)
}

func write(t *testing.T, path, text string) string {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

const wide = `
# A comment
IgnoreUnknown Fancy*,Odd
FancyThing yes
Host web web-? !web-3
  HostName %h.example.com
  Port 2200
  User deploy   # who
  IdentityFile ~/.ssh/web_%r
  SendEnv LANG LC_*
Host=quoted
  HostName "quoted.example.com"
  SetEnv "A=one two" B=three
  UserKnownHostsFile "/tmp/a b" /tmp/c
Host far
  ProxyJump me@hop:2022,last
  ProxyCommand never %h
Host piped
  ProxyCommand nc -x "proxy:1080" %h %p # kept
  ProxyJump never
Host direct
  ProxyJump none
  ProxyCommand kept %h
Host web-*
  Port 9
  User other
  IdentityFile /keys/second
  SendEnv -LC_* MORE
  IdentitiesOnly yes
Match host *.example.com user deploy
  Compression yes
  HostKeyAlias shared
Match originalhost web-1,web-2 !user root
  ForwardAgent yes
Match user nobody-at-all
  ForwardX11 yes
Match exec "test %n = ran"
  NumberOfPasswordPrompts 7
  AddressFamily inet6
Match !exec "true"
  BatchMode yes
Match final host web.example.com
  ServerAliveCountMax 9
Host *
  ConnectionAttempts 2
  User fallback
  CertificateFile /certs/%u
Match all
  PreferredAuthentications publickey,password
`

// An older ssh takes the ProxyCommand all the same, so nothing asks it.
func TestAProxyJumpOfNoneTurnsOffALaterProxyCommand(t *testing.T) {
	file := write(t, filepath.Join(t.TempDir(), "config"), wide)
	conf, err := Resolve(t.Context(), []string{"-F", file}, "direct")
	require.NoError(t, err)
	assert.False(t, conf.Set("proxycommand"))
	assert.False(t, conf.Set("proxyjump"))
}

func TestResolveReadsAConfigAsSSHDoes(t *testing.T) {
	file := write(t, filepath.Join(t.TempDir(), "config"), wide)
	for _, dest := range []string{
		"web", "web-1", "web-3", "WEB", "me@web", "quoted", "far", "piped", "ran", "10.1.2.3", "plain",
		"ssh://you@web:77", "a@b@web",
	} {
		agrees(t, []string{"-F", file}, dest)
	}
	for _, args := range [][]string{
		{"-p", "44"}, {"-l", "cli", "-o", "Port=45"}, {"-oIdentityFile=/k", "-4"}, {"-J", "x@y:3"}, {"-AC"},
		{"-o", "User one", "-l", "two"}, {"-o", "ProxyCommand=sh -c 'x y'"}, {"-vT", "-x"},
	} {
		agrees(t, append([]string{"-F", file}, args...), "web-1")
	}
}

func TestResolveFollowsIncludesAsSSHDoes(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "10-first"), "Host box\n  Port 10\nHost other\n  Port 11\n")
	write(t, filepath.Join(dir, "20-second"), "Port 20\nUser second\n")
	write(t, filepath.Join(dir, "inner"), "User inner\nHost *\n  Port 30\n")
	t.Setenv("GMUX_CONF_DIR", dir)
	file := write(t, filepath.Join(dir, "config"), strings.Join([]string{
		"Host gated", "  Include " + dir + "/inner", "  Compression yes",
		"Host *", "  Include " + dir + "/none* " + dir + "/[12]0-*", "  Include ${GMUX_CONF_DIR}/inner", "  ForwardAgent yes",
	}, "\n"))
	for _, dest := range []string{"box", "other", "gated", "plain"} {
		agrees(t, []string{"-F", file}, dest)
	}
}

func TestResolveRefusesWhatItDoesNotFollow(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"unknown":                        "NoSuchSetting yes\n",
		"in a block that does not match": "Host other\n  NoSuchSetting yes\n",
		"quote":                          "User \"open\n",
		"empty":                          "Port\n",
		"port":                           "Port many\n",
		"two words":                      "Port 1 2\n",
		"token":                          "HostName %z\n",
		"value":                          "Host other\n  BatchMode perhaps\n",
		"number":                         "ConnectionAttempts few\n",
		"variable":                       "SetEnv NAME\n",
	} {
		file := write(t, filepath.Join(dir, "config"), text)
		_, err := Resolve(t.Context(), []string{"-F", file}, "box")
		assert.Error(t, err, name)
	}
	_, err := Resolve(t.Context(), []string{"-F", filepath.Join(dir, "gone")}, "box")
	assert.Error(t, err)
	for _, args := range [][]string{{"-W", "a:1"}, {"-p"}, {"word"}, {"-o", "Host=x"}} {
		_, err := Resolve(t.Context(), append([]string{"-F", "none"}, args...), "box")
		assert.Error(t, err, args)
	}
	for _, dest := range []string{"", "-oProxyCommand=x", "a b", "$(x)", "@box"} {
		_, err := Resolve(t.Context(), []string{"-F", "none"}, dest)
		assert.Error(t, err, dest)
	}
	loop := write(t, filepath.Join(dir, "loop"), "Include "+dir+"/loop\n")
	_, err = Resolve(t.Context(), []string{"-F", loop}, "box")
	assert.ErrorContains(t, err, "too many levels")
}

func TestJumpHostsHaveSettingsOfTheirOwn(t *testing.T) {
	file := write(t, filepath.Join(t.TempDir(), "config"),
		"Host far\n  HostName 10.0.0.9\n  User inside\n  ProxyJump first,me@second:2022\nHost second\n  HostName 192.0.2.2\n  User unused\n"+
			"Host first\n  Port 2021\nHost self\n  ProxyJump self\n")
	far, err := Resolve(t.Context(), []string{"-F", file, "-o", "Port=99"}, "far")
	require.NoError(t, err)
	second, err := far.Jump(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "192.0.2.2", second.HostName)
	assert.Equal(t, "me", second.User)
	assert.Equal(t, 2022, second.Port, "the port of the command line is the host's")
	first, err := second.Jump(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 2021, first.Port)
	none, err := first.Jump(t.Context())
	require.NoError(t, err)
	assert.Nil(t, none)

	self, err := Resolve(t.Context(), []string{"-F", file}, "self")
	require.NoError(t, err)
	_, err = self.Jump(t.Context())
	assert.Error(t, err)
}

func TestTheFilesOfASettingHaveTheirTokensPutIn(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	t.Setenv("GMUX_KEY", "mine")
	c, err := Resolve(t.Context(), []string{"-F", "none", "-o", "IdentityFile=~/.ssh/%n-%p-${GMUX_KEY}"}, "Box")
	require.NoError(t, err)
	files, named, err := c.Identities()
	require.NoError(t, err)
	assert.True(t, named)
	assert.Equal(t, []string{filepath.Join(home, ".ssh", "Box-22-mine")}, files)

	c, err = Resolve(t.Context(), []string{"-F", "none"}, "box")
	require.NoError(t, err)
	files, named, err = c.Identities()
	require.NoError(t, err)
	assert.False(t, named)
	var usual []string
	for _, file := range files {
		assert.Equal(t, filepath.Join(home, ".ssh"), filepath.Dir(file))
		usual = append(usual, filepath.Base(file))
	}
	assert.Equal(t, []string{
		"id_mldsa44_ed25519", "id_mldsa87_p384", "id_ecdsa384_sk", "id_ecdsa_sk", "id_ecdsa", "id_ed25519_sk", "id_ed25519", "id_rsa",
	}, usual)

	c, err = Resolve(t.Context(), []string{"-F", "none", "-o", "IdentityFile=none"}, "box")
	require.NoError(t, err)
	files, named, err = c.Identities()
	require.NoError(t, err)
	assert.True(t, named)
	assert.Empty(t, files)
}
