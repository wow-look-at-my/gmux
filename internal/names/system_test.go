package names

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAShortAddressIsAnAddress(t *testing.T) {
	for text, want := range map[string]string{
		"0": "0.0.0.0", "127.1": "127.0.0.1", "10.1.258": "10.1.1.2", "0x7f.1": "127.0.0.1", "192.0.2.7": "192.0.2.7", "::1": "::1",
		"3232235777": "192.168.1.1",
	} {
		got, ok := literal(text)
		assert.True(t, ok, text)
		assert.Equal(t, want, got.String(), text)
	}
	for _, text := range []string{"", "box", "1.2.3.4.5", "256.1.1.1", "1..2", "1.2.3.", "0b1", "1_0", "4294967296", "fe"} {
		_, ok := literal(text)
		assert.False(t, ok, text)
	}
}

func TestTheOtherSourcesOfTheMachineAreAskedForAName(t *testing.T) {
	t.Serial("the test puts another nsswitch.conf in place of the one of the machine")
	real := nsswitch
	t.Cleanup(func() { nsswitch = real })
	dir := t.TempDir()
	nsswitch = filepath.Join(dir, "nsswitch.conf")
	getent, err := os.ReadFile(filepath.Join("testdata", "getent.sh"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "getent"), getent, 0o700))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("DNSSD_UDS_PATH", filepath.Join(dir, "none"))

	sources := func(line string) {
		require.NoError(t, os.WriteFile(nsswitch, []byte("passwd: files\n"+line+"\n"), 0o600))
	}
	sources("hosts: files dns # mdns")
	_, err = system(t.Context(), "tcp", "pi.local")
	assert.ErrorIs(t, err, errNoSource)
	sources("hosts: files mdns4_minimal [NOTFOUND=return] dns")
	got, err := system(t.Context(), "tcp", "pi.local")
	require.NoError(t, err)
	assert.Equal(t, Host{Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.9"), netip.MustParseAddr("2001:db8::9")}, Canonical: "pi.local"}, got)
	_, err = system(t.Context(), "tcp4", "pi.local")
	require.NoError(t, err)
	asked, err := os.ReadFile(filepath.Join(dir, "asked"))
	require.NoError(t, err)
	assert.Equal(t, "ahosts\nahostsv4\n", string(asked))
	for _, host := range []string{"other.local", "-x"} {
		_, err = system(t.Context(), "tcp", host)
		assert.Error(t, err, host)
	}
	nsswitch = filepath.Join(dir, "gone")
	assert.False(t, otherSources())
}

func TestAServiceThatSaysNothingIsLeftSoon(t *testing.T) {
	dir, err := os.MkdirTemp("", "md")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	t.Setenv("DNSSD_UDS_PATH", path)
	began := time.Now()
	_, err = asked(t.Context(), "tcp", "box")
	assert.ErrorIs(t, err, errNoResponder, "Go's own look-up stands in")
	assert.Less(t, time.Since(began), wait)
}

func TestTheNextDNSServerStandsInForOneThatFails(t *testing.T) {
	serveDNS(t, 2, false)
	first, err := os.ReadFile(resolvConf)
	require.NoError(t, err)
	serveDNS(t, 0, false, record(typeSSHFP, []byte{4, 2, 7}))
	second, err := os.ReadFile(resolvConf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(resolvConf, append(first, second...), 0o600))
	got, _, err := Fingerprints(t.Context(), "box")
	require.NoError(t, err)
	assert.Len(t, got, 1)
	require.NoError(t, os.WriteFile(resolvConf, first, 0o600))
	_, _, err = Fingerprints(t.Context(), "box")
	assert.ErrorContains(t, err, "error 2")
}
