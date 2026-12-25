// untouched.go is a security key that signs with no touch. The keys of hosts and of authorities can be of that kind.

package sshtest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

const application = "ssh:"

type untouched struct {
	public ssh.PublicKey
	key    ed25519.PrivateKey
}

// Untouched is a new key of that kind.
func Untouched(t testing.TB) ssh.AlgorithmSigner {
	t.Helper()
	public, key, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	parsed, err := ssh.ParsePublicKey(ssh.Marshal(struct {
		Kind string
		Key  []byte
		App  string
	}{ssh.KeyAlgoSKED25519, public, application}))
	require.NoError(t, err)
	return untouched{parsed, key}
}

func (u untouched) PublicKey() ssh.PublicKey { return u.public }

func (u untouched) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return u.SignWithAlgorithm(rand, data, ssh.KeyAlgoSKED25519)
}

func (u untouched) SignWithAlgorithm(_ io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	// No flag is set, and the counter is at one.
	state := []byte{0, 0, 0, 0, 1}
	app, message := sha256.Sum256([]byte(application)), sha256.Sum256(data)
	signed := append(append(app[:], state...), message[:]...)
	return &ssh.Signature{Format: algorithm, Blob: ed25519.Sign(u.key, signed), Rest: state}, nil
}
