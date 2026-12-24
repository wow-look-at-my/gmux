// filecipher.go decrypts the private part of a key file.

package sshhelper

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/x509"
	"errors"
	"fmt"

	"golang.org/x/crypto/chacha20"
	"golang.org/x/crypto/poly1305"
	"golang.org/x/crypto/ssh"
)

// fileCipher is a cipher of a key file, with its sizes in bytes.
type fileCipher struct {
	block, key, iv, tag int
	open                func(key, iv, sealed, tag []byte) ([]byte, error)
}

// fileCiphers are the ciphers ssh-keygen writes a key file with.
var fileCiphers = map[string]fileCipher{
	"3des-cbc":                      {8, 24, 8, 0, with(des.NewTripleDESCipher, openCBC)},
	"aes128-cbc":                    {16, 16, 16, 0, with(aes.NewCipher, openCBC)},
	"aes192-cbc":                    {16, 24, 16, 0, with(aes.NewCipher, openCBC)},
	"aes256-cbc":                    {16, 32, 16, 0, with(aes.NewCipher, openCBC)},
	"aes128-ctr":                    {16, 16, 16, 0, with(aes.NewCipher, openCTR)},
	"aes192-ctr":                    {16, 24, 16, 0, with(aes.NewCipher, openCTR)},
	"aes256-ctr":                    {16, 32, 16, 0, with(aes.NewCipher, openCTR)},
	"aes128-gcm@openssh.com":        {16, 16, 12, 16, with(aes.NewCipher, openGCM)},
	"aes256-gcm@openssh.com":        {16, 32, 12, 16, with(aes.NewCipher, openGCM)},
	"chacha20-poly1305@openssh.com": {8, 64, 0, poly1305.TagSize, openChaCha},
}

// openKeyFile decrypts sealed with the key that kdf makes from the passphrase.
func openKeyFile(ctx context.Context, name, kdf string, options, sealed, tag, passphrase []byte) ([]byte, error) {
	kind, ok := fileCiphers[name]
	if !ok {
		return nil, fmt.Errorf("a private key file with the unknown cipher %q", name)
	}
	if kdf != "bcrypt" {
		return nil, fmt.Errorf("a private key file with the unknown key derivation %q", kdf)
	}
	var o struct {
		Salt   []byte
		Rounds uint32
	}
	if err := ssh.Unmarshal(options, &o); err != nil {
		return nil, fmt.Errorf("the key derivation of the private key file: %w", err)
	}
	if len(sealed) == 0 || len(sealed)%kind.block != 0 || len(tag) != kind.tag {
		return nil, errors.New("the private part of the key file has the wrong length")
	}
	secret, err := deriveKey(ctx, passphrase, o.Salt, o.Rounds, kind.key+kind.iv)
	if err != nil {
		return nil, fmt.Errorf("the private key file: %w", err)
	}
	return kind.open(secret[:kind.key], secret[kind.key:], sealed, tag)
}

// with opens with a mode of a block cipher.
func with(
	make func(key []byte) (cipher.Block, error),
	open func(c cipher.Block, iv, sealed, tag []byte) ([]byte, error),
) func(key, iv, sealed, tag []byte) ([]byte, error) {
	return func(key, iv, sealed, tag []byte) ([]byte, error) {
		c, err := make(key)
		if err != nil {
			return nil, err
		}
		return open(c, iv, sealed, tag)
	}
}

func openCBC(c cipher.Block, iv, sealed, _ []byte) ([]byte, error) {
	out := bytes.Clone(sealed)
	cipher.NewCBCDecrypter(c, iv).CryptBlocks(out, out)
	return out, nil
}

func openCTR(c cipher.Block, iv, sealed, _ []byte) ([]byte, error) {
	out := bytes.Clone(sealed)
	cipher.NewCTR(c, iv).XORKeyStream(out, out)
	return out, nil
}

func openGCM(c cipher.Block, iv, sealed, tag []byte) ([]byte, error) {
	gcm, err := cipher.NewGCM(c)
	if err != nil {
		return nil, err
	}
	out, err := gcm.Open(nil, iv, append(bytes.Clone(sealed), tag...), nil)
	if err != nil {
		return nil, x509.IncorrectPasswordError
	}
	return out, nil
}

// openChaCha opens a packet of ssh with the number zero. Only its content has a key here: the first half of key.
func openChaCha(key, _, sealed, tag []byte) ([]byte, error) {
	c, err := chacha20.NewUnauthenticatedCipher(key[:chacha20.KeySize], make([]byte, chacha20.NonceSize))
	if err != nil {
		return nil, err
	}
	var once [32]byte
	c.XORKeyStream(once[:], once[:])
	if !poly1305.Verify((*[poly1305.TagSize]byte)(tag), sealed, &once) {
		return nil, x509.IncorrectPasswordError
	}
	c.SetCounter(1)
	out := bytes.Clone(sealed)
	c.XORKeyStream(out, out)
	return out, nil
}
