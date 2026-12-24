package sshc

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/crypto/ssh"
)

func TestTheDefaultsAreThoseOfOpenSSH(t *testing.T) {
	own := map[string][]string{
		"kexalgorithms": usualAlgorithms.KeyExchanges, "ciphers": usualAlgorithms.Ciphers, "macs": usualAlgorithms.MACs,
		"hostkeyalgorithms": usualAlgorithms.HostKeys, "pubkeyacceptedalgorithms": usualAlgorithms.HostKeys,
		"hostbasedacceptedalgorithms": usualAlgorithms.HostKeys, "casignaturealgorithms": usualAuthorities,
	}
	for line := range strings.Lines(read(t, filepath.Join("testdata", "defaults"))) {
		keyword, list, _ := strings.Cut(strings.TrimSpace(line), " ")
		assert.Equal(t, strings.Split(list, ","), own[keyword], keyword)
		delete(own, keyword)
	}
	assert.Empty(t, own)
}

func TestAnAlgorithmNamesItsKindOfKey(t *testing.T) {
	for _, name := range usualKeys {
		plain, certified := signature(name)
		assert.NotContains(t, plain, "-cert", name)
		assert.Equal(t, strings.Contains(name, "-cert"), certified, name)
		assert.Contains(t, usualKeys, plain, name)
	}
	for name, kind := range map[string]string{
		ssh.CertAlgoMLDSA87P384: ssh.KeyAlgoMLDSA87P384, ssh.CertAlgoED25519v01: ssh.KeyAlgoED25519, ssh.CertAlgoRSASHA512v01: ssh.KeyAlgoRSA,
		ssh.KeyAlgoWebAuthnSKECDSA384: ssh.KeyAlgoSKECDSA384, ssh.CertAlgoWebAuthnSKECDSA256v01: ssh.KeyAlgoSKECDSA256,
	} {
		assert.Equal(t, kind, kindOf(name), name)
	}
	assert.True(t, fits(ssh.KeyAlgoSKECDSA384, bare{ssh.KeyAlgoSKECDSA384}))
	assert.False(t, fits(ssh.KeyAlgoWebAuthnSKECDSA384, bare{ssh.KeyAlgoSKECDSA384}))
	assert.False(t, fits(ssh.CertAlgoSKECDSA384v01, bare{ssh.KeyAlgoSKECDSA384}))
}

func TestTheLibraryHasEveryAlgorithm(t *testing.T) {
	names := ssh.Config{
		KeyExchanges: slices.Concat(usualAlgorithms.KeyExchanges, otherAlgorithms.KeyExchanges),
		Ciphers:      slices.Concat(usualAlgorithms.Ciphers, otherAlgorithms.Ciphers),
		MACs:         slices.Concat(usualAlgorithms.MACs, otherAlgorithms.MACs),
	}
	// This drops each name that the library does not have.
	kept := names
	kept.SetDefaults()
	assert.ElementsMatch(t, names.KeyExchanges, kept.KeyExchanges)
	assert.Equal(t, names.Ciphers, kept.Ciphers)
	assert.Equal(t, names.MACs, kept.MACs)
	known := slices.Concat(ssh.SupportedAlgorithms().PublicKeyAuths, ssh.InsecureAlgorithms().PublicKeyAuths)
	for _, name := range slices.Concat(usualKeys, otherKeys, usualAuthorities) {
		plain, _ := signature(name)
		assert.Contains(t, known, plain)
	}
}
