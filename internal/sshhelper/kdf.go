// kdf.go holds bcrypt_pbkdf, which makes the key of an encrypted key file from its passphrase. The one in
// golang.org/x/crypto is internal to it.

package sshhelper

import (
	"context"
	"crypto/sha512"
	"encoding/binary"
	"errors"

	"golang.org/x/crypto/blowfish"
)

const kdfBlock = 32

// deriveKey returns size bytes of key. Its time grows with rounds, and it stops when ctx is done.
func deriveKey(ctx context.Context, passphrase, salt []byte, rounds uint32, size int) ([]byte, error) {
	if rounds == 0 || len(salt) == 0 || len(passphrase) == 0 {
		return nil, errors.New("a key derivation with no rounds, salt or passphrase")
	}
	secret := sha512.Sum512(passphrase)
	blocks := (size + kdfBlock - 1) / kdfBlock
	key := make([]byte, blocks*kdfBlock)
	for block := range blocks {
		first := sha512.Sum512(binary.BigEndian.AppendUint32(append([]byte(nil), salt...), uint32(block+1)))
		last, err := bcryptHash(secret[:], first[:])
		if err != nil {
			return nil, err
		}
		sum := last
		for round := uint32(1); round < rounds; round++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			next := sha512.Sum512(last[:])
			if last, err = bcryptHash(secret[:], next[:]); err != nil {
				return nil, err
			}
			for i := range sum {
				sum[i] ^= last[i]
			}
		}
		// The bytes of the blocks take turns in the key.
		for i, b := range sum {
			key[i*blocks+block] = b
		}
	}
	return key[:size], nil
}

// bcryptHash is the hash of one round.
func bcryptHash(secret, salt []byte) (out [kdfBlock]byte, err error) {
	c, err := blowfish.NewSaltedCipher(secret, salt)
	if err != nil {
		return out, err
	}
	for range 64 {
		blowfish.ExpandKey(salt, c)
		blowfish.ExpandKey(secret, c)
	}
	copy(out[:], "OxychromaticBlowfishSwatDynamite")
	for i := 0; i < kdfBlock; i += blowfish.BlockSize {
		for range 64 {
			c.Encrypt(out[i:], out[i:])
		}
	}
	for i := 0; i < kdfBlock; i += 4 {
		binary.LittleEndian.PutUint32(out[i:], binary.BigEndian.Uint32(out[i:]))
	}
	return out, nil
}
