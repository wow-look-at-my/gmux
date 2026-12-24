// store_test.go signs in with tickets that are in the store of macOS.

package gss

import (
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jcmturner/gokrb5/v8/keytab"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	appleKinit    = "/usr/bin/kinit"
	appleKdestroy = "/usr/bin/kdestroy"
	// hostKeytab names the keys of the host for the program that signs in.
	hostKeytab = "GMUX_TEST_KEYTAB"
)

// The library of macOS reads the environment that its process started with. So the test runs its own program again.
func TestTicketsInTheStoreOfMacOSSignIn(t *testing.T) {
	if path := os.Getenv(hostKeytab); path != "" {
		signInFromTheStore(t, path)
		return
	}
	if !onDarwin() {
		return
	}
	dir := t.TempDir()
	env := startKDC(t, dir)
	// A store of its own, so the tickets of the user stay as they are.
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	store := fmt.Sprintf("API:%X-%X-%X-%X-%X", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	env = append(env, "KRB5CCNAME="+store, hostKeytab+"="+dir+"/host.keytab")
	run := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() { _, _ = run(appleKdestroy, "-c", store) })
	said := ""
	if !assert.Eventually(t, func() bool {
		var err error
		said, err = run(appleKinit, "-c", store, "--no-change-default", "-f", "-k", "-t", dir+"/alice.keytab", "alice@"+home)
		return err == nil
	}, 20*time.Second, 200*time.Millisecond) {
		require.FailNow(t, "kinit", said)
	}

	exe, err := os.Executable()
	require.NoError(t, err)
	out, err := run("/bin/sh", "-c", `exec "$0" "$@"`, exe, "-test.run=^"+t.Name()+"$", "-test.v")
	require.NoError(t, err, out)
	assert.Contains(t, out, "--- PASS: "+t.Name())
}

// signInFromTheStore signs in with and without a name, and with and without the ticket for the host to use.
func signInFromTheStore(t *testing.T, path string) {
	keys, err := keytab.Load(path)
	require.NoError(t, err)
	for _, client := range []string{"", "alice"} {
		for _, delegate := range []bool{false, true} {
			c, err := New(Options{Client: client, Delegate: delegate})
			if !canLoad() {
				require.Empty(t, os.Getenv("GMUX_TEST_HOSTLIB"), "this toolchain reaches the libraries of macOS")
				require.ErrorIs(t, err, ErrUnsupportedCache)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, c.native, "only the library reads the store")
			require.NoError(t, c.Check(target))
			s := &service{t: t, keys: keys, ownKey: true}
			establish(t, c, s)
			assert.Equal(t, delegate, s.forwarded != nil)
			if delegate {
				require.Len(t, s.forwarded.DecryptedEncPart.TicketInfo, 1)
				info := s.forwarded.DecryptedEncPart.TicketInfo[0]
				assert.Equal(t, "alice@"+home, principal{info.PName, info.PRealm}.String())
			}
			mic, err := c.GetMIC([]byte("a message"))
			require.NoError(t, err)
			require.NoError(t, s.VerifyMIC([]byte("a message"), mic))
			require.NoError(t, c.VerifyMIC([]byte("from the host"), s.sign("from the host")))
			assert.Error(t, c.VerifyMIC([]byte("another"), s.sign("from the host")))
			require.NoError(t, c.DeleteSecContext())
		}
	}
	c, err := New(Options{})
	require.NoError(t, err)
	assert.Error(t, c.Check("host@none-such.example.test"))
	c, err = New(Options{Client: "bob"})
	require.NoError(t, err)
	assert.Error(t, c.Check(target), "the store has no ticket of bob")
}

// startKDC starts the KDC of MIT for a realm with a user and a host. It returns the environment of the clients.
func startKDC(t *testing.T, dir string) []string {
	port := 0
	require.Eventually(t, func() bool {
		tcp, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return false
		}
		defer tcp.Close()
		udp, err := net.ListenPacket("udp", tcp.Addr().String())
		if err != nil {
			return false
		}
		port = tcp.Addr().(*net.TCPAddr).Port
		return udp.Close() == nil
	}, 10*time.Second, time.Millisecond)

	write := func(name, format string, args ...any) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, format, args...), 0o600))
		return path
	}
	env := []string{
		"KRB5_CONFIG=" + write("krb5.conf", `[libdefaults]
 default_realm = %[1]s
 dns_canonicalize_hostname = false
 dns_lookup_kdc = false
 dns_lookup_realm = false
 rdns = false
 forwardable = true
[realms]
 %[1]s = {
  kdc = 127.0.0.1:%[2]d
 }
[domain_realm]
 .example.test = %[1]s
`, home, port),
		"KRB5_KDC_PROFILE=" + write("kdc.conf", `[kdcdefaults]
 kdc_ports = %[2]d
 kdc_tcp_ports = %[2]d
[realms]
 %[1]s = {
  database_name = %[3]s/principal
  key_stash_file = %[3]s/stash
  acl_file = %[3]s/acl
  kdc_ports = %[2]d
  kdc_tcp_ports = %[2]d
 }
[logging]
 kdc = FILE:%[3]s/kdc.log
`, home, port, dir),
	}
	run := func(name string, args ...string) {
		cmd := exec.Command(name, args...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s %v: %s", name, args, out)
	}
	run("kdb5_util", "create", "-s", "-r", home, "-P", "master")
	for name, file := range map[string]string{"alice": "alice.keytab", "host/server.example.test": "host.keytab"} {
		run("kadmin.local", "-q", "addprinc -randkey "+name)
		run("kadmin.local", "-q", "ktadd -k "+filepath.Join(dir, file)+" "+name)
	}
	kdc := exec.Command("krb5kdc", "-n")
	kdc.Env = append(os.Environ(), env...)
	require.NoError(t, kdc.Start())
	t.Cleanup(func() { _ = kdc.Process.Kill(); _ = kdc.Wait() })
	return env
}
