package forward

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func machine(t *testing.T) string {
	t.Helper()
	name, err := os.Hostname()
	require.NoError(t, err)
	return name
}

// cookies writes an authority file.
func cookies(t *testing.T, entries ...authority) string {
	t.Helper()
	var b []byte
	for _, a := range entries {
		b = binary.BigEndian.AppendUint16(b, a.family)
		for _, text := range []string{a.address, a.number, a.name, string(a.data)} {
			b = append(binary.BigEndian.AppendUint16(b, uint16(len(text))), text...)
		}
	}
	path := filepath.Join(t.TempDir(), "authority")
	write(t, path, string(b))
	return path
}

// xauth is a program that stands for xauth. It notes its arguments, and gives the entries of a file for generate.
func xauth(t *testing.T, made string) (program string, ran func() string) {
	t.Helper()
	dir := t.TempDir()
	program = filepath.Join(dir, "xauth")
	require.NoError(t, os.WriteFile(program, []byte(xauthSh), 0o700))
	if made != "" {
		require.NoError(t, os.Symlink(made, filepath.Join(dir, "made")))
	}
	return program, func() string {
		text, err := os.ReadFile(filepath.Join(dir, "notes"))
		require.NoError(t, err)
		return string(text)
	}
}

func TestTheCookieIsTheFirstOneXauthWouldList(t *testing.T) {
	here := machine(t)
	entry := func(family uint16, address, number, data string) authority {
		return authority{family, address, number, magicCookie, []byte(data)}
	}
	file := cookies(t,
		entry(familyLocal, "elsewhere", "0", "another machine"),
		entry(familyLocal, here, "1", "display 1"),
		entry(familyInternet, "\xc0\x00\x02\x07", "0", "an address"),
		entry(familyInternet6, string(netip.MustParseAddr("2001:db8::7").AsSlice()), "0", "a long address"),
		entry(familyLocal, here, "", "every number"),
		entry(familyLocal, here, "3", "too late"),
		entry(familyWild, "", "4", "every place"),
		authority{familyWild, "", "5", "", nil},
	)
	for name, want := range map[string]string{
		":1": "display 1", ":1.0": "display 1", "unix:1.3": "display 1", ":01": "display 1", ":3": "every number",
		"192.0.2.7:0": "an address", "192.0.2.7:4": "every place", "127.0.0.1:1": "display 1",
	} {
		got, err := cookieIn(t.Context(), file, name)
		require.NoError(t, err, name)
		assert.Equal(t, cookie{magicCookie, []byte(want)}, got, name)
	}
	for _, name := range []string{"192.0.2.8:0", "192.0.2.8:5", "no number", "a:b"} {
		_, err := cookieIn(t.Context(), file, name)
		assert.Error(t, err, name)
	}
	six := addressEntry(netip.MustParseAddr("2001:db8::7"), authority{number: "0"})
	assert.Equal(t, uint16(familyInternet6), six.family)
	local := authority{familyLocal, here, "0", "", nil}
	assert.Equal(t, local, addressEntry(netip.IPv6Loopback(), local))
}

func TestABrokenAuthorityFileGivesTheEntriesBeforeTheBreak(t *testing.T) {
	raw, err := os.ReadFile(cookies(t, authority{familyWild, "", "1", "a", []byte("b")}, authority{familyWild, "", "2", "c", []byte("d")}))
	require.NoError(t, err)
	for size := range raw {
		want := 0
		if size >= len(raw)/2 {
			want = 1
		}
		assert.Len(t, readAuthority(bytes.NewReader(raw[:size])), want, size)
	}
	assert.Len(t, readAuthority(bytes.NewReader(raw)), 2)
}

func TestTheAuthorityFileIsTheUsers(t *testing.T) {
	t.Setenv("XAUTHORITY", "")
	t.Setenv("HOME", "/home/me")
	file, err := authorityFile()
	require.NoError(t, err)
	assert.Equal(t, "/home/me/.Xauthority", file)
}

func TestTheProgramOfTheConfigAnswersForATrustedDisplay(t *testing.T) {
	t.Serial("the test shortens xauthWait, the one time limit that every run of the xauth program has")
	program, ran := xauth(t, "")
	conf := resolve(t, "XAuthLocation "+program)
	got, err := trusted(t.Context(), conf, ":7")
	require.NoError(t, err)
	assert.Equal(t, cookie{magicCookie, []byte{0, 0xff}}, got)
	assert.Equal(t, "list :7\n", ran())
	_, err = trusted(t.Context(), conf, ":6")
	assert.Error(t, err)

	t.Cleanup(func() { xauthWait = 10 * time.Second })
	xauthWait = 100 * time.Millisecond
	began := time.Now()
	_, err = trusted(t.Context(), conf, ":5")
	assert.ErrorContains(t, err, "gave no answer")
	assert.Less(t, time.Since(began), patience)

	_, err = trusted(t.Context(), resolve(t, "XAuthLocation /no/such/xauth"), ":7")
	assert.Error(t, err)
}

func TestAnUntrustedDisplayNeedsAGeneratedCookie(t *testing.T) {
	t.Setenv("XAUTHORITY", cookies(t, authority{familyWild, "", "", magicCookie, realCookie}))
	client, _ := peers(t)
	_, err := NewX11(client, resolve(t, "ForwardX11Trusted no", "XAuthLocation /no/such/xauth"), ":7", Options{})
	assert.ErrorContains(t, err, "untrusted X11 forwarding setup failed")

	program, ran := xauth(t, os.Getenv("XAUTHORITY"))
	_, err = untrusted(t.Context(), resolve(t, "XAuthLocation "+program), ":7", 0)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(ran(), " untrusted timeout 0\n"), ran())
}

func TestADisplayIsReadInEachOfItsForms(t *testing.T) {
	for name, want := range map[string]display{
		":0": {}, "unix:3": {number: 3}, "::4": {number: 4}, "box:0.1": {host: "box", screen: 1},
		"localhost:10": {host: "localhost", number: 10}, "box:1.500": {host: "box", number: 1}, "box:1.x": {host: "box", number: 1},
	} {
		want.name = name
		got, err := readDisplay(name)
		require.NoError(t, err, name)
		assert.Equal(t, want, got)
	}
	for _, name := range []string{"", "box", "box:", "box:x", "box:60000", ":0;reboot", "$(x):0", "/no/such/socket:0"} {
		_, err := readDisplay(name)
		assert.Error(t, err, name)
	}
}

//go:embed testdata/xauth.sh
var xauthSh string
