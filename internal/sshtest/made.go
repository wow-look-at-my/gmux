// made.go has the files that the development source of OpenSSH after 10.6p2 made. No release has each of their kinds of key.

package sshtest

import (
	"embed"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

//go:embed made
var made embed.FS

// Made is a file that made/make.sh writes.
func Made(t testing.TB, name string) []byte {
	t.Helper()
	text, err := made.ReadFile("made/" + name)
	require.NoError(t, err)
	return text
}

// MadeKey is the public key or the certificate of a file that made/make.sh writes.
func MadeKey(t testing.TB, name string) ssh.PublicKey {
	t.Helper()
	key, _, _, _, err := ssh.ParseAuthorizedKey(Made(t, name))
	require.NoError(t, err)
	return key
}
