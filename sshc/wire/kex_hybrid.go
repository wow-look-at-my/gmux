// kex_hybrid.go holds startMLKEM.

package wire

import (
	"crypto"
	"crypto/ecdh"
	"crypto/mlkem"
	"io"

	"github.com/wow-look-at-my/go-tmux/internal/sntrup761"
)

// startMLKEM is ML-KEM with curve25519, by draft-ietf-sshm-mlkem-hybrid-kex.
func startMLKEM(rand io.Reader) (*share, error) {
	return startMLKEMOn(rand, ecdh.X25519())
}

// startMLKEMP256 is ML-KEM with NIST P-256, by
// draft-ietf-sshm-mlkem-hybrid-kex. A host that takes no curve25519 names
// this instead.
func startMLKEMP256(rand io.Reader) (*share, error) {
	return startMLKEMOn(rand, ecdh.P256())
}

// startMLKEMOn is ML-KEM-768 with one curve: the encapsulation key, then the half of the curve.
func startMLKEMOn(rand io.Reader, curve ecdh.Curve) (*share, error) {
	seed := make([]byte, mlkem.SeedSize)
	if _, err := io.ReadFull(rand, seed); err != nil {
		return nil, err
	}
	key, err := mlkem.NewDecapsulationKey768(seed)
	if err != nil {
		return nil, err
	}
	return startHybrid(rand, crypto.SHA256, curve, key.EncapsulationKey().Bytes(), mlkem.CiphertextSize768, key.Decapsulate)
}

// startSNTRUP is Streamlined NTRU Prime with curve25519, by draft-ietf-sshm-ntruprime-ssh.
func startSNTRUP(rand io.Reader) (*share, error) {
	public, private, err := sntrup761.GenerateKey(rand)
	if err != nil {
		return nil, err
	}
	return startHybrid(rand, crypto.SHA512, ecdh.X25519(), public, sntrup761.CiphertextSize, func(ciphertext []byte) ([]byte, error) {
		return sntrup761.Decapsulate(private, ciphertext)
	})
}
