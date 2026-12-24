// algorithms.go lists the algorithms of OpenSSH's client, in its order.

package sshc

import (
	"slices"

	"golang.org/x/crypto/ssh"
)

var (
	usualKeys = []string{
		ssh.CertAlgoED25519v01, ssh.CertAlgoECDSA256v01, ssh.CertAlgoECDSA384v01, ssh.CertAlgoECDSA521v01,
		ssh.CertAlgoSKED25519v01, ssh.CertAlgoSKECDSA256v01, ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01,
		ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
	}
	weakKeys = []string{ssh.CertAlgoRSAv01, ssh.KeyAlgoRSA}

	// usualAlgorithms are what the client offers by default.
	usualAlgorithms = ssh.Algorithms{
		KeyExchanges: []string{
			ssh.KeyExchangeMLKEM768X25519, ssh.KeyExchangeMLKEM768P256,
			ssh.KeyExchangeSNTRUP761X25519, ssh.KeyExchangeSNTRUP761X25519OpenSSH,
			ssh.KeyExchangeCurve25519, "curve25519-sha256@libssh.org",
			ssh.KeyExchangeECDHP256, ssh.KeyExchangeECDHP384, ssh.KeyExchangeECDHP521,
			ssh.KeyExchangeDHGEXSHA256, ssh.KeyExchangeDH16SHA512, ssh.KeyExchangeDH18SHA512, ssh.KeyExchangeDH14SHA256,
		},
		Ciphers: []string{
			ssh.CipherChaCha20Poly1305, ssh.CipherAES128GCM, ssh.CipherAES256GCM,
			ssh.CipherAES128CTR, ssh.CipherAES192CTR, ssh.CipherAES256CTR,
		},
		MACs: []string{
			ssh.UMAC64ETM, ssh.UMAC128ETM, ssh.HMACSHA256ETM, ssh.HMACSHA512ETM, ssh.HMACSHA1ETM,
			ssh.UMAC64, ssh.UMAC128, ssh.HMACSHA256, ssh.HMACSHA512, ssh.HMACSHA1,
		},
		HostKeys:       usualKeys,
		PublicKeyAuths: usualKeys,
	}
	// weakAlgorithms are what the client uses only for a config that names them.
	weakAlgorithms = ssh.Algorithms{
		KeyExchanges: []string{
			ssh.InsecureKeyExchangeDHGEXSHA1, ssh.InsecureKeyExchangeDH14SHA1, ssh.InsecureKeyExchangeDH1SHA1,
		},
		Ciphers: []string{
			ssh.InsecureCipherAES128CBC, ssh.InsecureCipherAES192CBC, ssh.InsecureCipherAES256CBC, ssh.InsecureCipherTripleDESCBC,
		},
		MACs: []string{
			ssh.InsecureHMACSHA196ETM, ssh.InsecureHMACMD5ETM, ssh.InsecureHMACMD596ETM,
			ssh.InsecureHMACSHA196, ssh.InsecureHMACMD5, ssh.InsecureHMACMD596,
		},
		HostKeys:       weakKeys,
		PublicKeyAuths: weakKeys,
	}
)

// algorithms works out the list of a keyword. pick takes the list out of a set of algorithms.
func (s *signIn) algorithms(keyword string, pick func(ssh.Algorithms) []string) ([]string, error) {
	names, err := assemble(s.conf.Value(keyword), pick(usualAlgorithms), slices.Concat(pick(usualAlgorithms), pick(weakAlgorithms)))
	return slices.Clone(names), err
}

// hostKeyNames are the kinds of key. The lists for hosts and for users are the same.
func hostKeyNames(a ssh.Algorithms) []string { return a.HostKeys }
