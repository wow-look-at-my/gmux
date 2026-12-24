package sshconf

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/names"
)

// zone plays the names of a network. A name stands for the one at the end of its aliases.
func zone(t *testing.T, hosts map[string]string) *[]string {
	t.Serial("the test puts other names in place of the ones of the network")
	real := lookup
	t.Cleanup(func() { lookup = real })
	var asked []string
	lookup = func(_ context.Context, _, host string) (names.Host, error) {
		asked = append(asked, host)
		canonical, ok := hosts[host]
		if !ok {
			return names.Host{}, errors.New("no such host")
		}
		return names.Host{Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.1")}, Canonical: canonical}, nil
	}
	return &asked
}

func TestAHostGetsItsCanonicalName(t *testing.T) {
	asked := zone(t, map[string]string{
		"box.b.example.": "box.b.example", "www.b.example.": "Web7.farm.example", "full.name.example.": "full.name.example",
		"far": "far.other.example", "a.b.c": "a.b.c", "lost": "lost", "box": "box",
	})
	file := write(t, filepath.Join(t.TempDir(), "config"), `
CanonicalizeHostname yes
CanonicalDomains a.example B.example
CanonicalizePermittedCNAMEs *.b.example:*.farm.example
Host box.b.example
  User canonical
Host web7.farm.example
  Port 77
Match canonical host box.b.example
  Tag seen
Match originalhost box
  HostKeyAlias first
`)
	resolve := func(dest string, args ...string) *Config {
		c, err := Resolve(t.Context(), append([]string{"-F", file}, args...), dest)
		require.NoError(t, err, dest)
		return c
	}
	box := resolve("BOX")
	assert.Equal(t, "box.b.example", box.HostName)
	assert.Equal(t, "canonical", box.User, "the blocks of the full name count too")
	assert.Equal(t, "seen", box.Value("tag"))
	assert.Equal(t, []string{"box.a.example.", "box.b.example."}, *asked)

	web := resolve("www")
	assert.Equal(t, "web7.farm.example", web.HostName, "a permitted alias is followed")
	assert.Equal(t, 77, web.Port)
	assert.Equal(t, "full.name.example", resolve("full.name.example.").HostName)
	assert.Equal(t, "a.b.c", resolve("a.b.c").HostName, "a name with enough dots stays")
	assert.Equal(t, "lost", resolve("lost").HostName)
	assert.Equal(t, "2001:db8::1", resolve("2001:DB8:0::1").HostName)

	before := len(*asked)
	assert.Equal(t, "box", resolve("box", "-J", "hop").HostName, "the jump host finds the name")
	assert.Len(t, *asked, before)
	assert.Equal(t, "box.b.example", resolve("box", "-J", "hop", "-o", "CanonicalizeHostname=always").HostName)

	_, err := Resolve(t.Context(), []string{"-F", file, "-o", "CanonicalizeFallbackLocal=no"}, "missing")
	assert.ErrorContains(t, err, "could not resolve host")
	_, err = Resolve(t.Context(), []string{"-F", "none", "-o", "CanonicalizePermittedCNAMEs=*:*"}, "gone")
	assert.ErrorContains(t, err, "could not resolve hostname gone")
}

func TestMatchSeesTheReleaseTheCommandAndTheSession(t *testing.T) {
	file := write(t, filepath.Join(t.TempDir(), "config"), strings.Join([]string{
		"Match version OpenSSH_1?.*", "  Port 10", "Match command \"\"", "  User plain", "Match command *", "  User other",
		"Match sessiontype shell", "  Tag shell", "Match sessiontype none", "  Tag none", "Match tagged none", "  Compression yes",
	}, "\n"))
	c, err := Resolve(t.Context(), []string{"-F", file}, "box")
	require.NoError(t, err)
	assert.Equal(t, 10, c.Port)
	assert.Equal(t, "plain", c.User)
	assert.Equal(t, "shell", c.Value("tag"))
	c, err = Resolve(t.Context(), []string{"-F", file, "-N"}, "box")
	require.NoError(t, err)
	assert.True(t, c.Yes("compression"))
}

func TestTokensStandForWhatSSHPutsThere(t *testing.T) {
	t.Setenv("GMUX_WHO", "me")
	c, err := Resolve(t.Context(), []string{"-F", "none", "-J", "a,hop:3", "-o", "User=${GMUX_WHO}-%n", "-o", "SetEnv=A=%h B=${GMUX_WHO} A=2"}, "box")
	require.NoError(t, err)
	assert.Equal(t, "me-box", c.User)
	set, err := c.Environment()
	require.NoError(t, err)
	assert.Equal(t, []string{"A=box", "B=me"}, set)
	machine, err := os.Hostname()
	require.NoError(t, err)
	sum := sha1.Sum([]byte(machine + "box22me-boxhop"))
	got, err := c.Expand("%C %j %T %%", false, map[byte]string{'T': "tun0"})
	require.NoError(t, err)
	assert.Equal(t, hex.EncodeToString(sum[:])+" hop tun0 %", got)
	for _, user := range []string{"%r", "%C", "a;b${GMUX_WHO}"} {
		_, err := Resolve(t.Context(), []string{"-F", "none", "-o", "User=" + user}, "box")
		assert.Error(t, err, user)
	}
	_, err = Resolve(t.Context(), []string{"-F", "none", "-l", "-bad"}, "box")
	assert.Error(t, err)
}

func TestARefusedConnectionSaysSo(t *testing.T) {
	file := write(t, filepath.Join(t.TempDir(), "config"), "Host old\n  RefuseConnection \"moved to new\"\n")
	_, err := Resolve(t.Context(), []string{"-F", file}, "old")
	assert.ErrorIs(t, err, ErrRefused)
	assert.ErrorContains(t, err, "moved to new")
	_, err = Resolve(t.Context(), []string{"-F", file}, "new")
	assert.NoError(t, err)
}

func TestEachOptionOfTheCommandLineCounts(t *testing.T) {
	for _, args := range [][]string{
		{"-I", "/lib/p11.so"}, {"-e", "none"}, {"-S", "/run/x"}, {"-B", "eth0"}, {"-b", "10.0.0.1"}, {"-qgn"}, {"-K"}, {"-k"},
		{"-Y"}, {"-MNT"}, {"-E", filepath.Join(t.TempDir(), "log")}, {"-o", "Tunnel=yes"}, {"-t"}, {"-D", "1080"}, {"-L", "1:b:2"}, {"-R", "3:c:4"}, {"-w", "1:2"},
	} {
		agrees(t, append([]string{"-F", "none"}, args...), "box")
	}
	c, err := Resolve(t.Context(), []string{"-F", "none", "-w", "3", "-L", "1:b:2", "-Y"}, "box")
	require.NoError(t, err)
	assert.Equal(t, "3:any", c.Value("tunneldevice"))
	assert.Equal(t, []string{"1:b:2"}, c.List("localforward"))
	assert.True(t, c.Yes("forwardx11trusted"))
}

func TestAnIncludeTakesTheFilesThatSSHTakes(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "all"), 0o700))
	for name, port := range map[string]string{"one": "11", ".parked": "12", "!x": "13", "apple": "14"} {
		write(t, filepath.Join(dir, "all", name), "Host "+strings.Trim(name, ".!")+"\n  Port "+port+"\n")
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "all", "folder"), 0o700))
	for _, pattern := range []string{"all/*", "all/.p*", "all/[!a]*", "all/[a]*", "*/one", "all/folder"} {
		file := write(t, filepath.Join(dir, "config"), "Include "+filepath.Join(dir, pattern)+"\n")
		for _, dest := range []string{"one", "parked", "x", "apple"} {
			agrees(t, []string{"-F", file}, dest)
		}
	}
}

func TestTimesAreReadAsSSHReadsThem(t *testing.T) {
	for text, want := range map[string]int64{"0": 0, "90": 90, "1h30m": 5400, "2W": 1209600, "1m5": 65} {
		got, err := Seconds(text)
		require.NoError(t, err, text)
		assert.Equal(t, want, got, text)
	}
	for _, text := range []string{"", "h", "1x", "-1", "1.5s"} {
		_, err := Seconds(text)
		assert.Error(t, err, text)
	}
}
