// text.go holds minRSA.

package krl

import (
	"bytes"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// minRSA is SSH_RSA_MINIMUM_MODULUS_SIZE.
const minRSA = 1024

var errSmallKey = errors.New("krl: an RSA key that is too small")

// formats maps a name that OpenSSH also takes at the start of a line to its key format.
var formats = map[string]string{
	ssh.KeyAlgoRSASHA256:     ssh.KeyAlgoRSA,
	ssh.KeyAlgoRSASHA512:     ssh.KeyAlgoRSA,
	ssh.CertAlgoRSASHA256v01: ssh.CertAlgoRSAv01,
	ssh.CertAlgoRSASHA512v01: ssh.CertAlgoRSAv01,

	ssh.KeyAlgoWebAuthnSKECDSA256:     ssh.KeyAlgoSKECDSA256,
	ssh.KeyAlgoWebAuthnSKECDSA384:     ssh.KeyAlgoSKECDSA384,
	ssh.CertAlgoWebAuthnSKECDSA256v01: ssh.CertAlgoSKECDSA256v01,
	ssh.CertAlgoWebAuthnSKECDSA384v01: ssh.CertAlgoSKECDSA384v01,
}

// parseText reads one public key from each line.
func parseText(text []byte) (*List, error) {
	l := newList()
	number := 0
	for line := range bytes.Lines(text) {
		number++
		// OpenSSH reads a line up to its first zero byte.
		line, _, _ = bytes.Cut(line, []byte{0})
		entry := strings.TrimLeft(string(line), " \t")
		if entry == "" || entry[0] == '#' || entry[0] == '\n' {
			continue
		}
		key, err := parseLine(entry)
		if errors.Is(err, errSmallKey) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("krl: line %d: %w", number, err)
		}
		l.keys[string(plain(key).Marshal())] = true
	}
	return l, nil
}

// parseLine reads a key type, a key in base64 and a comment.
func parseLine(entry string) (ssh.PublicKey, error) {
	end := strings.IndexAny(entry, " \t")
	if end < 0 {
		return nil, errors.New("no key")
	}
	name, rest := entry[:end], strings.TrimLeft(entry[end:], " \t")
	if end := strings.IndexAny(rest, " \t"); end >= 0 {
		rest = rest[:end]
	}
	// The decoder skips the end of the line.
	blob, err := base64.StdEncoding.Strict().DecodeString(rest)
	if err != nil {
		return nil, err
	}
	key, err := parseKey(blob)
	if err != nil {
		return nil, err
	}
	if format, ok := formats[name]; ok {
		name = format
	}
	if name != key.Type() {
		return nil, fmt.Errorf("the line says %q and the key is %q", name, key.Type())
	}
	return key, nil
}

// parseKey reads the wire form of a key. It checks the signature of a certificate, as OpenSSH does.
func parseKey(blob []byte) (ssh.PublicKey, error) {
	key, err := ssh.ParsePublicKey(blob)
	if err != nil {
		return nil, err
	}
	if small(plain(key)) {
		return nil, errSmallKey
	}
	cert, ok := key.(*ssh.Certificate)
	if !ok {
		return key, nil
	}
	if small(cert.SignatureKey) {
		return nil, errors.New("krl: the CA key of a certificate is too small")
	}
	unsigned := *cert
	unsigned.Signature = nil
	// The signature covers all but its own field, which is a length of zero here.
	signed := unsigned.Marshal()
	signed = signed[:len(signed)-4]
	return key, ssh.WithoutUserPresence(cert.SignatureKey).Verify(signed, cert.Signature)
}

// plain returns the key of a certificate, and any other key as it is.
func plain(key ssh.PublicKey) ssh.PublicKey {
	if cert, ok := key.(*ssh.Certificate); ok {
		return cert.Key
	}
	return key
}

func small(key ssh.PublicKey) bool {
	holder, ok := key.(ssh.CryptoPublicKey)
	if !ok {
		return false
	}
	public, ok := holder.CryptoPublicKey().(*rsa.PublicKey)
	return ok && public.N.BitLen() < minRSA
}
