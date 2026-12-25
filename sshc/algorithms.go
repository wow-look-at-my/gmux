// algorithms.go lists the algorithms of OpenSSH's client, in its order.

package sshc

import (
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
)

var (
	usualKeys = []string{
		ssh.CertAlgoMLDSA44Ed25519, ssh.CertAlgoMLDSA87P384,
		ssh.CertAlgoECDSA384v01, ssh.CertAlgoECDSA521v01, ssh.CertAlgoED25519v01, ssh.CertAlgoECDSA256v01,
		ssh.CertAlgoSKECDSA384v01, ssh.CertAlgoWebAuthnSKECDSA384v01, ssh.CertAlgoSKED25519v01,
		ssh.CertAlgoSKECDSA256v01, ssh.CertAlgoWebAuthnSKECDSA256v01, ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01,
		ssh.KeyAlgoMLDSA44Ed25519, ssh.KeyAlgoMLDSA87P384,
		ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256,
		ssh.KeyAlgoSKECDSA384, ssh.KeyAlgoWebAuthnSKECDSA384, ssh.KeyAlgoSKED25519,
		ssh.KeyAlgoSKECDSA256, ssh.KeyAlgoWebAuthnSKECDSA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
	}
	otherKeys = []string{ssh.CertAlgoRSAv01, ssh.KeyAlgoRSA}

	// usualAuthorities are the signatures of a certificate that the client takes by default.
	usualAuthorities = []string{
		ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA384, ssh.KeyAlgoSKECDSA256,
		ssh.KeyAlgoWebAuthnSKECDSA384, ssh.KeyAlgoWebAuthnSKECDSA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
		ssh.KeyAlgoMLDSA44Ed25519, ssh.KeyAlgoMLDSA87P384,
	}

	// usualAlgorithms are what the client offers by default.
	usualAlgorithms = ssh.Algorithms{
		KeyExchanges: []string{
			ssh.KeyExchangeMLKEM768X25519, ssh.KeyExchangeSNTRUP761X25519, ssh.KeyExchangeSNTRUP761X25519OpenSSH,
			ssh.KeyExchangeECDHP384, ssh.KeyExchangeECDHP521, ssh.KeyExchangeCurve25519, "curve25519-sha256@libssh.org",
			ssh.KeyExchangeECDHP256,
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
	// otherAlgorithms are what the client uses only for a config that names them. All but the first are weak.
	otherAlgorithms = ssh.Algorithms{
		KeyExchanges: []string{
			ssh.KeyExchangeMLKEM768P256,
			ssh.InsecureKeyExchangeDHGEXSHA1, ssh.InsecureKeyExchangeDH14SHA1, ssh.InsecureKeyExchangeDH1SHA1,
		},
		Ciphers: []string{
			ssh.InsecureCipherAES128CBC, ssh.InsecureCipherAES192CBC, ssh.InsecureCipherAES256CBC, ssh.InsecureCipherTripleDESCBC,
		},
		MACs: []string{
			ssh.InsecureHMACSHA196ETM, ssh.InsecureHMACMD5ETM, ssh.InsecureHMACMD596ETM,
			ssh.InsecureHMACSHA196, ssh.InsecureHMACMD5, ssh.InsecureHMACMD596,
		},
		HostKeys:       otherKeys,
		PublicKeyAuths: otherKeys,
	}
)

// algorithms works out the list of a keyword. pick takes the list out of a set of algorithms.
func (s *signIn) algorithms(keyword string, pick func(ssh.Algorithms) []string) ([]string, error) {
	names, err := assemble(s.conf.Value(keyword), pick(usualAlgorithms), slices.Concat(pick(usualAlgorithms), pick(otherAlgorithms)))
	return slices.Clone(names), err
}

// hostKeyNames are the kinds of key. The lists for hosts and for users are the same.
func hostKeyNames(a ssh.Algorithms) []string { return a.HostKeys }

// webAuthn starts the name of a signature that a web browser made. No key has such a name.
const webAuthn = "webauthn-"

// signature is the way a public key algorithm signs. A certificate signs as its plain key does.
func signature(algorithm string) (name string, certified bool) {
	name, vendor := strings.CutSuffix(algorithm, "-cert-v01@openssh.com")
	if vendor {
		if strings.HasPrefix(strings.TrimPrefix(name, webAuthn), "sk-") {
			name += "@openssh.com"
		}
		return name, true
	}
	return strings.CutSuffix(algorithm, "-cert")
}

// kindOf is the kind of plain key an algorithm signs with.
func kindOf(algorithm string) string {
	name, _ := signature(algorithm)
	if strings.HasPrefix(name, "rsa-sha2-") {
		return ssh.KeyAlgoRSA
	}
	return strings.TrimPrefix(name, webAuthn)
}

// fits reports whether a key signs by an algorithm. Nobody asks a key for the format of a web browser.
func fits(algorithm string, key ssh.PublicKey) bool {
	cert, signed := key.(*ssh.Certificate)
	if signed {
		key = cert.Key
	}
	_, certified := signature(algorithm)
	return certified == signed && kindOf(algorithm) == key.Type() && !strings.HasPrefix(algorithm, webAuthn)
}
