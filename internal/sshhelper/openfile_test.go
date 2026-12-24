package sshhelper

import (
	"crypto/x509"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestEachSealedKeyFileOpensWithItsPassphrase(t *testing.T) {
	run := func(name string, args ...string) {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		require.NoError(t, err, "%s %v: %s", name, args, out)
	}
	dir := t.TempDir()
	// openssl made these. The openssl of macOS does not have each of the ways.
	made := filepath.Join("testdata", "sealed")
	text, err := os.ReadFile(filepath.Join(made, "plain"))
	require.NoError(t, err)
	raw, err := OpenFile(t.Context(), text, nil)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(raw)
	require.NoError(t, err)
	want := signer.PublicKey().Marshal()

	files := map[string]string{}
	for _, name := range []string{"pbkdf2-aes256", "pbkdf2-aes128-sha512", "pbkdf2-3des", "scrypt"} {
		files[name] = filepath.Join(made, name)
	}
	for _, cipher := range []string{"aes256-ctr", "aes128-cbc", "aes256-gcm@openssh.com", "chacha20-poly1305@openssh.com"} {
		files[cipher] = filepath.Join(dir, cipher)
		require.NoError(t, os.WriteFile(files[cipher], text, 0o600))
		run("ssh-keygen", "-q", "-p", "-P", "", "-N", "sesame", "-Z", cipher, "-f", files[cipher])
	}
	files["old PEM"] = filepath.Join(dir, "old")
	require.NoError(t, os.WriteFile(files["old PEM"], text, 0o600))
	run("ssh-keygen", "-q", "-p", "-m", "PEM", "-P", "", "-N", "sesame", "-f", files["old PEM"])

	for name, path := range files {
		sealed, err := os.ReadFile(path)
		require.NoError(t, err)
		raw, err := OpenFile(t.Context(), sealed, []byte("sesame"))
		if assert.NoError(t, err, name) {
			signer, err := ssh.NewSignerFromKey(raw)
			require.NoError(t, err, name)
			assert.Equal(t, want, signer.PublicKey().Marshal(), name)
		}
		_, err = OpenFile(t.Context(), sealed, []byte("wrong"))
		assert.ErrorIs(t, err, x509.IncorrectPasswordError, name)
		_, err = OpenFile(t.Context(), sealed, nil)
		var missing *ssh.PassphraseMissingError
		assert.ErrorAs(t, err, &missing, name)
	}
	_, err = OpenFile(t.Context(), []byte("nothing"), nil)
	assert.Error(t, err)
}
