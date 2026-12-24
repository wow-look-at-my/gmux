package sshhelper

import (
	"context"
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

// The files of testdata are of ssh-keygen: one key without a passphrase, and the same key with each cipher.
func TestAKeyFileOfSSHKeygenOpensWithEachCipher(t *testing.T) {
	read := func(name, passphrase string) (*keyHandle, error) {
		file, err := os.ReadFile(filepath.Join("testdata", name))
		require.NoError(t, err)
		return readKeyFile(t.Context(), file, []byte(passphrase))
	}
	plain, err := read("plain-ed25519", "")
	require.NoError(t, err)
	assert.Equal(t, ssh.KeyAlgoSKED25519, plain.public.Type())
	assert.Equal(t, byte(skUserPresence), plain.flags)

	for _, name := range []string{"3des-cbc", "aes128-cbc", "aes192-cbc", "aes256-cbc", "aes128-ctr", "aes192-ctr",
		"aes256-ctr", "aes128-gcm", "aes256-gcm", "chacha20-poly1305"} {
		sealed, err := read(name, "a passphrase")
		require.NoError(t, err, name)
		assert.Equal(t, plain, sealed, name)

		_, err = read(name, "another passphrase")
		require.ErrorIs(t, err, x509.IncorrectPasswordError, name)
		_, err = read(name, "")
		var missing *ssh.PassphraseMissingError
		require.ErrorAs(t, err, &missing, name)
		assert.Equal(t, plain.public, missing.PublicKey, name)
	}

	ecdsa, err := read("plain-ecdsa", "a passphrase the file does not need")
	require.NoError(t, err)
	assert.Equal(t, ssh.KeyAlgoSKECDSA256, ecdsa.public.Type())

	ecdsa, err = readKeyFile(t.Context(), sshtest.Made(t, "ecdsa384_sk"), nil)
	require.NoError(t, err)
	assert.Equal(t, sshtest.MadeKey(t, "ecdsa384_sk.pub").Marshal(), ecdsa.public.Marshal())
}

func TestTheKeyDerivationStopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := deriveKey(ctx, []byte("a passphrase"), []byte("salt"), 1<<30, 48)
	require.ErrorIs(t, err, context.Canceled)
	_, err = deriveKey(t.Context(), []byte("a passphrase"), []byte("salt"), 0, 48)
	require.Error(t, err)
}

func TestAKeyFileThatHoldsNoSecurityKeyIsAnError(t *testing.T) {
	key, other := newSKKey(t, ssh.KeyAlgoSKED25519, 1), newSKKey(t, ssh.KeyAlgoSKED25519, 1)
	plain := joined(str(ssh.KeyAlgoED25519), str(make([]byte, 32)))
	for name, c := range map[string]struct {
		file []byte
		says string
	}{
		"no key file":           {[]byte("hello"), "not a private key file of OpenSSH"},
		"a key of no device":    {keyFile(plain, plain), "a key of type ssh-ed25519"},
		"another private key":   {keyFile(key.public, other.private), "not of the same key"},
		"a private part cut":    {keyFile(key.public, key.public), "the private part of the key file"},
		"an unknown public key": {keyFile(str("x"), key.private), "the public key in the private key file"},
	} {
		_, err := NewSecurityKey(t.Context(), c.file, nil, SecurityKeyOptions{})
		require.ErrorContains(t, err, c.says, name)
	}
	_, err := openKeyFile(t.Context(), "rot13", "bcrypt", nil, nil, nil, nil)
	require.ErrorContains(t, err, `unknown cipher "rot13"`)
	_, err = openKeyFile(t.Context(), "aes256-ctr", "scrypt", nil, nil, nil, nil)
	require.ErrorContains(t, err, `unknown key derivation "scrypt"`)
	_, err = openKeyFile(t.Context(), "aes256-ctr", "bcrypt", joined(str("salt"), num(1)), []byte("short"), nil, nil)
	require.ErrorContains(t, err, "the wrong length")
}
