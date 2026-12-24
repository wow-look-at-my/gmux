// algorithms.go holds CipherChaCha20Poly1305.

package wire

import (
	"slices"

	"golang.org/x/crypto/ssh"
)

// The ciphers of Config.Ciphers.
const (
	CipherChaCha20Poly1305     = ssh.CipherChaCha20Poly1305
	CipherAES128GCM            = ssh.CipherAES128GCM
	CipherAES256GCM            = ssh.CipherAES256GCM
	CipherAES128CTR            = ssh.CipherAES128CTR
	CipherAES192CTR            = ssh.CipherAES192CTR
	CipherAES256CTR            = ssh.CipherAES256CTR
	InsecureCipherAES128CBC    = ssh.InsecureCipherAES128CBC
	InsecureCipherAES192CBC    = "aes192-cbc"
	InsecureCipherAES256CBC    = "aes256-cbc"
	InsecureCipherTripleDESCBC = ssh.InsecureCipherTripleDESCBC
)

// The key exchanges of Config.KeyExchanges.
const (
	KeyExchangeMLKEM768X25519         = ssh.KeyExchangeMLKEM768X25519
	KeyExchangeMLKEM768P256           = "mlkem768nistp256-sha256"
	KeyExchangeSNTRUP761X25519        = "sntrup761x25519-sha512"
	KeyExchangeSNTRUP761X25519OpenSSH = "sntrup761x25519-sha512@openssh.com"
	KeyExchangeCurve25519             = ssh.KeyExchangeCurve25519
	KeyExchangeCurve25519LibSSH       = "curve25519-sha256@libssh.org"
	KeyExchangeECDHP256               = ssh.KeyExchangeECDHP256
	KeyExchangeECDHP384               = ssh.KeyExchangeECDHP384
	KeyExchangeECDHP521               = ssh.KeyExchangeECDHP521
	KeyExchangeDHGEXSHA256            = ssh.KeyExchangeDHGEXSHA256
	KeyExchangeDH14SHA256             = ssh.KeyExchangeDH14SHA256
	KeyExchangeDH16SHA512             = ssh.KeyExchangeDH16SHA512
	KeyExchangeDH18SHA512             = "diffie-hellman-group18-sha512"
	InsecureKeyExchangeDHGEXSHA1      = ssh.InsecureKeyExchangeDHGEXSHA1
	InsecureKeyExchangeDH14SHA1       = ssh.InsecureKeyExchangeDH14SHA1
	InsecureKeyExchangeDH1SHA1        = ssh.InsecureKeyExchangeDH1SHA1
)

// The message authentication codes of Config.MACs.
const (
	UMAC64ETM             = "umac-64-etm@openssh.com"
	UMAC128ETM            = "umac-128-etm@openssh.com"
	HMACSHA256ETM         = ssh.HMACSHA256ETM
	HMACSHA512ETM         = ssh.HMACSHA512ETM
	HMACSHA1ETM           = "hmac-sha1-etm@openssh.com"
	UMAC64                = "umac-64@openssh.com"
	UMAC128               = "umac-128@openssh.com"
	HMACSHA256            = ssh.HMACSHA256
	HMACSHA512            = ssh.HMACSHA512
	HMACSHA1              = ssh.HMACSHA1
	InsecureHMACSHA196    = ssh.InsecureHMACSHA196
	InsecureHMACSHA196ETM = "hmac-sha1-96-etm@openssh.com"
	InsecureHMACMD5       = "hmac-md5"
	InsecureHMACMD5ETM    = "hmac-md5-etm@openssh.com"
	InsecureHMACMD596     = "hmac-md5-96"
	InsecureHMACMD596ETM  = "hmac-md5-96-etm@openssh.com"
)

// The compressions of Config.Compressions.
const (
	CompressionNone = "none"
	// CompressionZlibOpenSSH starts once the user is signed in.
	CompressionZlibOpenSSH = "zlib@openssh.com"
	// InsecureCompressionZlib starts at once, before the host knows who asks.
	InsecureCompressionZlib = "zlib"
)

// Algorithms is a set of algorithms that a config can name.
type Algorithms struct {
	KeyExchanges   []string
	Ciphers        []string
	MACs           []string
	Compressions   []string
	HostKeys       []string
	PublicKeyAuths []string
}

var (
	supportedKeys = []string{
		ssh.CertAlgoED25519v01, ssh.CertAlgoECDSA256v01, ssh.CertAlgoECDSA384v01, ssh.CertAlgoECDSA521v01,
		ssh.CertAlgoSKED25519v01, ssh.CertAlgoSKECDSA256v01, ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01,
		ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
	}
	insecureKeys = []string{ssh.CertAlgoRSAv01, ssh.KeyAlgoRSA}

	supported = Algorithms{
		KeyExchanges: []string{
			KeyExchangeMLKEM768X25519, KeyExchangeMLKEM768P256,
			KeyExchangeSNTRUP761X25519, KeyExchangeSNTRUP761X25519OpenSSH,
			KeyExchangeCurve25519, KeyExchangeCurve25519LibSSH,
			KeyExchangeECDHP256, KeyExchangeECDHP384, KeyExchangeECDHP521,
			KeyExchangeDHGEXSHA256, KeyExchangeDH16SHA512, KeyExchangeDH18SHA512, KeyExchangeDH14SHA256,
		},
		Ciphers: []string{
			CipherChaCha20Poly1305, CipherAES128GCM, CipherAES256GCM,
			CipherAES128CTR, CipherAES192CTR, CipherAES256CTR,
		},
		MACs: []string{
			UMAC64ETM, UMAC128ETM, HMACSHA256ETM, HMACSHA512ETM, HMACSHA1ETM,
			UMAC64, UMAC128, HMACSHA256, HMACSHA512, HMACSHA1,
		},
		Compressions:   []string{CompressionNone, CompressionZlibOpenSSH},
		HostKeys:       supportedKeys,
		PublicKeyAuths: supportedKeys,
	}
	insecure = Algorithms{
		KeyExchanges: []string{InsecureKeyExchangeDHGEXSHA1, InsecureKeyExchangeDH14SHA1, InsecureKeyExchangeDH1SHA1},
		Ciphers: []string{
			InsecureCipherAES128CBC, InsecureCipherAES192CBC, InsecureCipherAES256CBC, InsecureCipherTripleDESCBC,
		},
		MACs: []string{
			InsecureHMACSHA196ETM, InsecureHMACMD5ETM, InsecureHMACMD596ETM,
			InsecureHMACSHA196, InsecureHMACMD5, InsecureHMACMD596,
		},
		Compressions:   []string{InsecureCompressionZlib},
		HostKeys:       insecureKeys,
		PublicKeyAuths: insecureKeys,
	}
)

func (a Algorithms) clone() Algorithms {
	for _, list := range []*[]string{&a.KeyExchanges, &a.Ciphers, &a.MACs, &a.Compressions, &a.HostKeys, &a.PublicKeyAuths} {
		*list = slices.Clone(*list)
	}
	return a
}

// SupportedAlgorithms returns what OpenSSH's client offers by default, in its order.
func SupportedAlgorithms() Algorithms { return supported.clone() }

// InsecureAlgorithms returns the algorithms this package has and OpenSSH's client does not offer by default.
func InsecureAlgorithms() Algorithms { return insecure.clone() }

// DirectionAlgorithms are the algorithms of one direction. MAC is empty for a cipher that has its own.
type DirectionAlgorithms struct {
	Cipher      string
	MAC         string
	Compression string
}

// NegotiatedAlgorithms are the algorithms both sides agreed on.
type NegotiatedAlgorithms struct {
	KeyExchange string
	HostKey     string
	Read        DirectionAlgorithms
	Write       DirectionAlgorithms
}

// rekeyBytes is how much one key encrypts at most: RFC 4344 for a large block, and else RFC 4253.
func (a *DirectionAlgorithms) rekeyBytes() int64 {
	if mode := cipherModes[a.Cipher]; mode != nil && mode.blockSize >= 16 {
		return 16 * (1 << 32)
	}
	return 1 << 30
}

// need is how many bytes of strength a group exchange has to give this direction.
func (a *DirectionAlgorithms) need() int {
	mode := cipherModes[a.Cipher]
	need := max(mode.strength, mode.blockSize, mode.ivSize)
	if mac := macModes[a.MAC]; mac != nil {
		need = max(need, mac.keySize)
	}
	return need
}

// groupBits is the size of the group to ask for, by the table of OpenSSH.
func (a *NegotiatedAlgorithms) groupBits() uint32 {
	switch bits := 8 * max(a.Read.need(), a.Write.need()); {
	case bits <= 112:
		return 2048
	case bits <= 128:
		return 3072
	case bits <= 192:
		return 7680
	default:
		return 8192
	}
}

// findCommon returns the first algorithm of ours that the host has too.
func findCommon(what string, ours, theirs []string) (string, error) {
	for _, name := range ours {
		if slices.Contains(theirs, name) {
			return name, nil
		}
	}
	return "", &AlgorithmNegotiationError{What: what, SupportedAlgorithms: ours, RequestedAlgorithms: theirs}
}

func findAgreedAlgorithms(ours, theirs *kexInitMsg) (*NegotiatedAlgorithms, error) {
	out := &NegotiatedAlgorithms{}
	for _, pick := range []struct {
		to           *string
		what         string
		ours, theirs []string
	}{
		{&out.KeyExchange, "key exchange", ours.KexAlgos, theirs.KexAlgos},
		{&out.HostKey, "host key", ours.ServerHostKeyAlgos, theirs.ServerHostKeyAlgos},
		{&out.Write.Cipher, "client to server cipher", ours.CiphersClientServer, theirs.CiphersClientServer},
		{&out.Read.Cipher, "server to client cipher", ours.CiphersServerClient, theirs.CiphersServerClient},
		{&out.Write.MAC, "client to server MAC", ours.MACsClientServer, theirs.MACsClientServer},
		{&out.Read.MAC, "server to client MAC", ours.MACsServerClient, theirs.MACsServerClient},
		{&out.Write.Compression, "client to server compression", ours.CompressionClientServer, theirs.CompressionClientServer},
		{&out.Read.Compression, "server to client compression", ours.CompressionServerClient, theirs.CompressionServerClient},
	} {
		if pick.to == &out.Write.MAC && aeadCiphers.Contains(out.Write.Cipher) || pick.to == &out.Read.MAC && aeadCiphers.Contains(out.Read.Cipher) {
			continue
		}
		name, err := findCommon(pick.what, pick.ours, pick.theirs)
		if err != nil {
			return nil, err
		}
		*pick.to = name
	}
	if out.HostKey == hostKeyNull && !isGSSKeyExchange(out.KeyExchange) {
		return nil, &AlgorithmNegotiationError{
			What: "host key", SupportedAlgorithms: ours.ServerHostKeyAlgos, RequestedAlgorithms: theirs.ServerHostKeyAlgos,
		}
	}
	return out, nil
}
