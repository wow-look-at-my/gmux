// openfile.go opens a private key file with its passphrase, in each format that ssh reads.

package sshhelper

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"

	"golang.org/x/crypto/scrypt"
	"golang.org/x/crypto/ssh"
)

// OpenFile reads a private key from the text of its file. The key is a type that ssh.NewSignerFromKey takes. Without a
// passphrase it needs, it fails with ssh.PassphraseMissingError, and with a wrong one with x509.IncorrectPasswordError.
func OpenFile(ctx context.Context, file, passphrase []byte) (any, error) {
	block, _ := pem.Decode(file)
	if block == nil {
		return nil, errors.New("not a private key file")
	}
	switch {
	case block.Type == "ENCRYPTED PRIVATE KEY":
		if err := knownSeal(block.Bytes); err != nil {
			return nil, err
		}
		if len(passphrase) == 0 {
			return nil, &ssh.PassphraseMissingError{}
		}
		return openPKCS8(block.Bytes, passphrase)
	case block.Type == "OPENSSH PRIVATE KEY" && len(passphrase) > 0:
		plain, err := unsealed(ctx, block.Bytes, passphrase)
		if err != nil {
			return nil, err
		}
		return ssh.ParseRawPrivateKey(plain)
	case len(passphrase) > 0:
		return ssh.ParseRawPrivateKeyWithPassphrase(file, passphrase)
	}
	return ssh.ParseRawPrivateKey(file)
}

// unsealed is a key file of OpenSSH that needs no passphrase any more.
func unsealed(ctx context.Context, sealed, passphrase []byte) ([]byte, error) {
	body, ok := bytes.CutPrefix(sealed, []byte(keyFileMagic))
	if !ok {
		return nil, errors.New("a private key file of an unknown format")
	}
	type file struct {
		Cipher, KDF string
		KDFOptions  []byte
		Keys        uint32
		Public      []byte
		Private     []byte
		Tag         []byte `ssh:"rest"`
	}
	var w file
	if err := ssh.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("the private key file: %w", err)
	}
	if w.Cipher != "none" {
		private, err := openKeyFile(ctx, w.Cipher, w.KDF, w.KDFOptions, w.Private, w.Tag, passphrase)
		if err != nil {
			return nil, err
		}
		if len(private) < 8 || !bytes.Equal(private[:4], private[4:8]) {
			return nil, x509.IncorrectPasswordError
		}
		w = file{Cipher: "none", KDF: "none", Keys: w.Keys, Public: w.Public, Private: private}
	}
	return pem.EncodeToMemory(&pem.Block{
		Type: "OPENSSH PRIVATE KEY", Bytes: append([]byte(keyFileMagic), ssh.Marshal(w)...),
	}), nil
}

var (
	oidPBES2     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}
	oidScrypt    = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 11591, 4, 11}
	oidTripleDES = asn1.ObjectIdentifier{1, 2, 840, 113549, 3, 7}
)

// pbkdfHashes are the hashes of PBKDF2, by the name of their HMAC.
var pbkdfHashes = map[string]func() hash.Hash{
	"1.2.840.113549.2.7": sha1.New, "1.2.840.113549.2.8": sha256.New224, "1.2.840.113549.2.9": sha256.New,
	"1.2.840.113549.2.10": sha512.New384, "1.2.840.113549.2.11": sha512.New,
}

// aesSizes are the key sizes of AES in CBC mode, by the name of the cipher.
var aesSizes = map[string]int{
	"2.16.840.1.101.3.4.1.2": 16, "2.16.840.1.101.3.4.1.22": 24, "2.16.840.1.101.3.4.1.42": 32,
}

type sealedKey struct {
	Algorithm pkix.AlgorithmIdentifier
	Data      []byte
}

// knownSeal is an error for a file that no passphrase opens here.
func knownSeal(sealed []byte) error {
	var info sealedKey
	if _, err := asn1.Unmarshal(sealed, &info); err != nil {
		return fmt.Errorf("the private key file: %w", err)
	}
	if how := info.Algorithm.Algorithm; !how.Equal(oidPBES2) && pkcs12Sizes[how.String()] == 0 {
		return fmt.Errorf("a private key file sealed with %s, which is not known here", how)
	}
	return nil
}

func openPKCS8(sealed, passphrase []byte) (any, error) {
	var info sealedKey
	if _, err := asn1.Unmarshal(sealed, &info); err != nil {
		return nil, fmt.Errorf("the private key file: %w", err)
	}
	if size := pkcs12Sizes[info.Algorithm.Algorithm.String()]; size > 0 {
		key, iv, err := pkcs12Key(info.Algorithm, passphrase, size)
		if err != nil {
			return nil, err
		}
		return openPadded(des.NewTripleDESCipher, key, iv, info.Data)
	}
	var scheme struct{ KDF, Cipher pkix.AlgorithmIdentifier }
	if _, err := asn1.Unmarshal(info.Algorithm.Parameters.FullBytes, &scheme); err != nil {
		return nil, fmt.Errorf("the private key file: %w", err)
	}
	size, block := aesSizes[scheme.Cipher.Algorithm.String()], aes.NewCipher
	if scheme.Cipher.Algorithm.Equal(oidTripleDES) {
		size, block = 24, des.NewTripleDESCipher
	}
	if size == 0 {
		return nil, fmt.Errorf("a private key file sealed with the cipher %s, which is not known here", scheme.Cipher.Algorithm)
	}
	key, err := pkcs8Key(scheme.KDF, passphrase, size)
	if err != nil {
		return nil, err
	}
	var iv []byte
	if _, err := asn1.Unmarshal(scheme.Cipher.Parameters.FullBytes, &iv); err != nil {
		return nil, fmt.Errorf("the private key file: %w", err)
	}
	return openPadded(block, key, iv, info.Data)
}

func openPadded(block func([]byte) (cipher.Block, error), key, iv, data []byte) (any, error) {
	c, err := block(key)
	if err != nil {
		return nil, err
	}
	if len(iv) != c.BlockSize() || len(data) == 0 || len(data)%c.BlockSize() != 0 {
		return nil, errors.New("the private key file is cut")
	}
	plain := make([]byte, len(data))
	cipher.NewCBCDecrypter(c, iv).CryptBlocks(plain, data)
	pad := int(plain[len(plain)-1])
	if pad == 0 || pad > c.BlockSize() || !bytes.Equal(plain[len(plain)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, x509.IncorrectPasswordError
	}
	opened, err := x509.ParsePKCS8PrivateKey(plain[:len(plain)-pad])
	if err != nil {
		// A wrong passphrase can leave padding that looks right.
		return nil, x509.IncorrectPasswordError
	}
	return opened, nil
}

func pkcs8Key(kdf pkix.AlgorithmIdentifier, passphrase []byte, size int) ([]byte, error) {
	switch {
	case kdf.Algorithm.Equal(oidPBKDF2):
		var p struct {
			Salt   []byte
			Rounds int
			Size   int                      `asn1:"optional"`
			PRF    pkix.AlgorithmIdentifier `asn1:"optional"`
		}
		if _, err := asn1.Unmarshal(kdf.Parameters.FullBytes, &p); err != nil {
			return nil, fmt.Errorf("the private key file: %w", err)
		}
		sum := sha1.New
		if len(p.PRF.Algorithm) > 0 {
			if sum = pbkdfHashes[p.PRF.Algorithm.String()]; sum == nil {
				return nil, fmt.Errorf("a private key file with the hash %s, which is not known here", p.PRF.Algorithm)
			}
		}
		return pbkdf2.Key(sum, string(passphrase), p.Salt, p.Rounds, size)
	case kdf.Algorithm.Equal(oidScrypt):
		var p struct {
			Salt    []byte
			N, R, P int
			Size    int `asn1:"optional"`
		}
		if _, err := asn1.Unmarshal(kdf.Parameters.FullBytes, &p); err != nil {
			return nil, fmt.Errorf("the private key file: %w", err)
		}
		return scrypt.Key(passphrase, p.Salt, p.N, p.R, p.P, size)
	}
	return nil, fmt.Errorf("a private key file with the key function %s, which is not known here", kdf.Algorithm)
}

// Handle is the private key as an agent takes it. Only the security key can use it.
func (k *securityKey) Handle() []byte { return bytes.Clone(k.private) }
