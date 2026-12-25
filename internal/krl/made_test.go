package krl

import (
	"crypto/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

func TestTheNewKindsOfKeyAreRevoked(t *testing.T) {
	names := []string{"mldsa44_ed25519", "mldsa87_p384", "ecdsa384_sk"}
	list, err := Parse(sshtest.Made(t, "revoked.krl"))
	require.NoError(t, err)
	for _, name := range names {
		assert.Equal(t, name != "mldsa44_ed25519", list.Revoked(sshtest.MadeKey(t, name+".pub")), name)
		assert.True(t, list.Revoked(sshtest.MadeKey(t, name+"-cert.pub")), "the list has the serial of %s", name)
	}
	assert.False(t, list.Revoked(sshtest.MadeKey(t, "ca.pub")))

	for _, name := range names {
		list, err := Parse(sshtest.Made(t, name+".pub"))
		require.NoError(t, err)
		for _, other := range names {
			assert.Equal(t, other == name, list.Revoked(sshtest.MadeKey(t, other+".pub")))
		}
		// The authority of a certificate is a key as well.
		list, err = Parse(sshtest.Made(t, name+"-cert.pub"))
		require.NoError(t, err)
		assert.True(t, list.Revoked(sshtest.MadeKey(t, name+"-cert.pub")))
	}

	// A line can start with the name of a signature.
	for _, file := range []string{"ecdsa384_sk.pub", "ecdsa384_sk-cert.pub"} {
		list, err := Parse([]byte("webauthn-" + string(sshtest.Made(t, file))))
		require.NoError(t, err)
		assert.True(t, list.Revoked(sshtest.MadeKey(t, "ecdsa384_sk.pub")))
	}
	_, err = Parse([]byte("webauthn-" + strings.Replace(string(sshtest.Made(t, "ecdsa384_sk.pub")), "nistp384", "nistp256", 1)))
	assert.Error(t, err)
}

func TestNobodyTouchesTheSecurityKeyOfAnAuthority(t *testing.T) {
	key := sshtest.MadeKey(t, "mldsa44_ed25519.pub")
	cert := &ssh.Certificate{Key: key, CertType: ssh.UserCert, ValidPrincipals: []string{"me"}, ValidBefore: ssh.CertTimeInfinity}
	require.NoError(t, cert.SignCert(rand.Reader, sshtest.Untouched(t)))
	list, err := Parse(ssh.MarshalAuthorizedKey(cert))
	require.NoError(t, err)
	assert.True(t, list.Revoked(cert))
}
