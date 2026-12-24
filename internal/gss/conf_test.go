package gss

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func confOf(t *testing.T, text string) config {
	path := filepath.Join(t.TempDir(), "krb5.conf")
	write(t, path, []byte(text))
	root, err := readProfile([]string{"/no/such/file", path})
	require.NoError(t, err)
	return config{root}
}

func TestTheConfigurationIsReadAsMITReadsIt(t *testing.T) {
	more, err := filepath.Abs("testdata/krb5.d")
	require.NoError(t, err)
	including := filepath.Join(t.TempDir(), "krb5.conf")
	write(t, including, []byte("includedir "+more+"\n"))
	root, err := readProfile([]string{"/no/such/file", "testdata/krb5.conf", including})
	require.NoError(t, err)
	conf := config{root}
	assert.Equal(t, []string{"first:88", "second", "third"}, conf.root.values("realms", home, "kdc"))
	assert.Equal(t, []string{"far"}, conf.root.values("realms", other, "kdc"))
	assert.Equal(t, home, conf.defaultRealm())
	name, _ := conf.root.first("libdefaults", "default_ccache_name")
	assert.Equal(t, `FILE:/tmp/a "b"`, name)
	assert.False(t, conf.flag("dns_lookup_kdc", true))
	assert.True(t, conf.flag("rdns", false))
	assert.True(t, conf.flag("odd", true))
	assert.False(t, conf.flag("absent", false))
	assert.Equal(t, 32700, conf.udpLimit())
	for host, realm := range map[string]string{
		"a.example.test": home, "b.a.example.test": home, "example.test": "TOP.TEST", "one.example.test": "ONE.TEST",
		"x.test": "X.TEST", "y.x.test": "X.TEST", "elsewhere": "", "a.b": "",
	} {
		assert.Equal(t, realm, conf.hostRealm(host), host)
	}
}

func TestABrokenConfigurationIsAnErrorWithItsLine(t *testing.T) {
	loop := filepath.Join(t.TempDir(), "loop")
	write(t, loop, []byte("include "+loop+"\n"))
	for text, want := range map[string]string{
		"[libdefaults\n":                  "line 1",
		"[a]\nb\n":                        "line 2",
		"a = b\n":                         "line 1",
		"[a]\n}\n":                        "line 2",
		"[a]\nb = {\n[c]\n":               "line 3",
		"include /no/such/file\n":         "/no/such/file",
		"includedir /no/such/directory\n": "/no/such/directory",
		"include " + loop + "\n":          "too many nested includes",
	} {
		path := filepath.Join(t.TempDir(), "krb5.conf")
		write(t, path, []byte(text))
		_, err := newClient(Options{}, testMachine(t, "", nil).with("KRB5_CONFIG", path))
		assert.ErrorContains(t, err, want, "%q", text)
		assert.NotErrorIs(t, err, ErrNoTickets, "%q", text)
	}
}

func TestTheCacheNameComesFromTheEnvironmentThenFromTheConfiguration(t *testing.T) {
	m := testMachine(t, "", nil)
	conf := confOf(t, "[libdefaults]\ndefault_ccache_name = KEYRING:persistent:%{uid}\n")
	name, set := m.with("KRB5CCNAME", "KCM:").cacheName(conf)
	assert.Equal(t, "KCM:", name)
	assert.True(t, set)
	m = m.with("KRB5CCNAME", "")
	name, set = m.cacheName(conf)
	assert.Equal(t, "KEYRING:persistent:1000", name)
	assert.True(t, set)
	name, set = m.cacheName(confOf(t, ""))
	assert.Equal(t, "FILE:/tmp/krb5cc_1000", name)
	assert.False(t, set)
	assert.Equal(t, "/tmp/alice_1000", m.expand("%{TEMP}/%{username}%{null}_%{euid}"))
	assert.Equal(t, "/var/tmp", m.with("TMPDIR", "/var/tmp").expand("%{TEMP}"))
}

func TestEachSystemHasItsConfigurationFiles(t *testing.T) {
	m := testMachine(t, "", nil).with("KRB5_CONFIG", "")
	assert.Equal(t, []string{"/etc/krb5.conf"}, m.configPaths())
	assert.Equal(t, []string{"/a", "/b"}, m.with("KRB5_CONFIG", "/a:/b").configPaths())
	m.darwin = true
	assert.Contains(t, m.configPaths(), "/Library/Preferences/edu.mit.Kerberos")
	assert.Contains(t, m.configPaths(), "/etc/krb5.conf")
	assert.NotEmpty(t, thisMachine().configPaths())
}

func TestTheConfigurationLimitsTheEncryptionTypes(t *testing.T) {
	for list, want := range map[string][]int32{
		"":                                    signingTypes,
		"permitted_enctypes = aes256-cts rc4": {18, 23},
		"permitted_enctypes = DEFAULT -rc4":   {18, 17, 20, 19},
		"permitted_enctypes = aes -aes128-sha2 -aes128-sha1":                {18, 20},
		"permitted_enctypes = des-cbc-crc":                                  signingTypes,
		"permitted_enctypes = rc4,aes\ndefault_tgs_enctypes = arcfour-hmac": {23},
	} {
		assert.Equal(t, want, confOf(t, "[libdefaults]\n"+list+"\n").encryptionTypes(), list)
	}
}

func TestTheServiceHostFollowsTheOptions(t *testing.T) {
	m := testMachine(t, "", nil, homeRealm(t).granting("alice"))
	m.resolver = names{
		hosts:   map[string][]string{"alias": {"10.0.0.1"}, "real.example.test.": {"10.0.0.1"}, "liar.example.test.": {"10.0.0.9"}, "lonely": {"10.0.0.2"}},
		reverse: map[string][]string{"10.0.0.1": {"liar.example.test.", "real.example.test."}},
	}
	for _, row := range []struct {
		options      Options
		target, want string
	}{
		{Options{}, "host@Alias.", "alias"},
		{Options{Server: "Service.example.test"}, "host@alias", "service.example.test"},
		{Options{TrustDNS: true}, "host@alias", "real.example.test"},
		{Options{TrustDNS: true}, "host@10.0.0.1", "real.example.test"},
		{Options{TrustDNS: true}, "host@lonely", "lonely"},
		{Options{TrustDNS: true}, "host@unknown", "unknown"},
	} {
		host, err := mustClient(t, row.options, m).serviceHost(context.Background(), row.target)
		require.NoError(t, err)
		assert.Equal(t, row.want, host, "%+v %s", row.options, row.target)
	}
}

func TestTheNameOfAHostFollowsTheConfiguration(t *testing.T) {
	kdc := homeRealm(t)
	dns := names{
		hosts:     map[string][]string{"short": {"10.0.0.1"}},
		canonical: map[string]string{"short": "Forward.example.test."},
		reverse:   map[string][]string{"10.0.0.1": {"reverse.example.test."}},
	}
	for defaults, want := range map[string][]string{
		"":                                  {"reverse.example.test"},
		"rdns = false":                      {"forward.example.test"},
		"dns_canonicalize_hostname = false": {"short"},
		"dns_canonicalize_hostname = false\nqualify_shortname = lan":               {"short.lan"},
		"dns_canonicalize_hostname = fallback":                                     {"short", "reverse.example.test"},
		"dns_canonicalize_hostname = fallback\nrdns = no\nqualify_shortname = lan": {"short.lan", "forward.example.test"},
	} {
		m := testMachine(t, defaults, nil, kdc.granting("alice"))
		m.resolver = dns
		c := mustClient(t, Options{}, m)
		assert.Equal(t, want, slices.Collect(c.hostNames(context.Background(), "short")), defaults)
		assert.Equal(t, "10.0.0.7", c.canonicalName(context.Background(), "10.0.0.7"))
	}
	m := testMachine(t, "", nil, kdc.granting("alice"))
	assert.Equal(t, []string{"nowhere"}, slices.Collect(mustClient(t, Options{}, m).hostNames(context.Background(), "nowhere")))
}
