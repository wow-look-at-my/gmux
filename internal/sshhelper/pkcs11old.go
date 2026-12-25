// pkcs11old.go signs through the older ssh-pkcs11-helper. It takes a digest, and gives what the token makes of it.

package sshhelper

import (
	"crypto"
	"fmt"
	"io"

	"golang.org/x/crypto/ssh"
)

// oldSignRequest is a request to sign a digest.
func oldSignRequest(key, digest []byte) []byte {
	return ssh.Marshal(struct {
		Type        byte
		Key, Digest []byte
		Flags       uint32
	}{agentSign, key, digest, 0})
}

// signDigest signs data with a hash made here.
func (k *tokenKey) signDigest(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	signer, err := ssh.NewSignerFromSigner(digestKey{k})
	if err != nil {
		return nil, err
	}
	able, ok := signer.(ssh.AlgorithmSigner)
	if !ok {
		return nil, fmt.Errorf("a key of type %s has no choice of algorithm", k.public.Type())
	}
	return able.SignWithAlgorithm(rand, data, algorithm)
}

// digestKey is a key of a token as a crypto.Signer.
type digestKey struct{ *tokenKey }

func (k digestKey) Public() crypto.PublicKey {
	key, ok := k.public.(ssh.CryptoPublicKey)
	if !ok {
		return nil
	}
	return key.CryptoPublicKey()
}

// digestInfo has what an RSA signature says of its hash, before the digest.
var digestInfo = map[crypto.Hash]string{
	crypto.SHA1:   "\x30\x21\x30\x09\x06\x05\x2b\x0e\x03\x02\x1a\x05\x00\x04\x14",
	crypto.SHA256: "\x30\x31\x30\x0d\x06\x09\x60\x86\x48\x01\x65\x03\x04\x02\x01\x05\x00\x04\x20",
	crypto.SHA512: "\x30\x51\x30\x0d\x06\x09\x60\x86\x48\x01\x65\x03\x04\x02\x03\x05\x00\x04\x40",
}

// Sign has the token sign a digest.
func (k digestKey) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	switch k.public.Type() {
	case ssh.KeyAlgoRSA:
		prefix, ok := digestInfo[opts.HashFunc()]
		if !ok {
			return nil, fmt.Errorf("no RSA signature with %s", opts.HashFunc())
		}
		digest = append([]byte(prefix), digest...)
	case ssh.KeyAlgoED25519:
		return nil, fmt.Errorf("the %s of OpenSSH before 10.1 does not sign with %s", pkcs11Helper, ssh.KeyAlgoED25519)
	}
	return k.provider.request(oldSignRequest(k.public.Marshal(), digest))
}
