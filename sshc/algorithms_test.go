package sshc

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/crypto/ssh"
)

func TestTheDefaultsAreThoseOfOpenSSH(t *testing.T) {
	assert.Equal(t, "mlkem768x25519-sha256,mlkem768nistp256-sha256,sntrup761x25519-sha512,sntrup761x25519-sha512@openssh.com,"+
		"curve25519-sha256,curve25519-sha256@libssh.org,ecdh-sha2-nistp256,ecdh-sha2-nistp384,ecdh-sha2-nistp521,"+
		"diffie-hellman-group-exchange-sha256,diffie-hellman-group16-sha512,diffie-hellman-group18-sha512,"+
		"diffie-hellman-group14-sha256", strings.Join(usualAlgorithms.KeyExchanges, ","))
	assert.Equal(t, "chacha20-poly1305@openssh.com,aes128-gcm@openssh.com,aes256-gcm@openssh.com,"+
		"aes128-ctr,aes192-ctr,aes256-ctr", strings.Join(usualAlgorithms.Ciphers, ","))
	assert.Equal(t, "umac-64-etm@openssh.com,umac-128-etm@openssh.com,hmac-sha2-256-etm@openssh.com,"+
		"hmac-sha2-512-etm@openssh.com,hmac-sha1-etm@openssh.com,umac-64@openssh.com,umac-128@openssh.com,"+
		"hmac-sha2-256,hmac-sha2-512,hmac-sha1", strings.Join(usualAlgorithms.MACs, ","))
	assert.Equal(t, "ssh-ed25519-cert-v01@openssh.com,ecdsa-sha2-nistp256-cert-v01@openssh.com,"+
		"ecdsa-sha2-nistp384-cert-v01@openssh.com,ecdsa-sha2-nistp521-cert-v01@openssh.com,"+
		"sk-ssh-ed25519-cert-v01@openssh.com,sk-ecdsa-sha2-nistp256-cert-v01@openssh.com,"+
		"rsa-sha2-512-cert-v01@openssh.com,rsa-sha2-256-cert-v01@openssh.com,ssh-ed25519,ecdsa-sha2-nistp256,"+
		"ecdsa-sha2-nistp384,ecdsa-sha2-nistp521,sk-ssh-ed25519@openssh.com,sk-ecdsa-sha2-nistp256@openssh.com,"+
		"rsa-sha2-512,rsa-sha2-256", strings.Join(usualAlgorithms.HostKeys, ","))
}

func TestTheLibraryHasEveryAlgorithm(t *testing.T) {
	names := ssh.Config{
		KeyExchanges: slices.Concat(usualAlgorithms.KeyExchanges, weakAlgorithms.KeyExchanges),
		Ciphers:      slices.Concat(usualAlgorithms.Ciphers, weakAlgorithms.Ciphers),
		MACs:         slices.Concat(usualAlgorithms.MACs, weakAlgorithms.MACs),
	}
	// This drops each name that the library does not have.
	kept := names
	kept.SetDefaults()
	assert.ElementsMatch(t, names.KeyExchanges, kept.KeyExchanges)
	assert.Equal(t, names.Ciphers, kept.Ciphers)
	assert.Equal(t, names.MACs, kept.MACs)
	keys := slices.Concat(ssh.SupportedAlgorithms().HostKeys, ssh.InsecureAlgorithms().HostKeys)
	assert.Subset(t, append(keys, ssh.SupportedAlgorithms().PublicKeyAuths...), usualAlgorithms.HostKeys)
}
