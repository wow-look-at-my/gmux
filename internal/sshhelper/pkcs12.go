// pkcs12.go holds pkcs12Sizes.

package sshhelper

import (
	"bytes"
	"crypto/sha1"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"unicode/utf16"
)

// pkcs12Sizes are the key sizes of triple DES, by the name of the way that uses it.
var pkcs12Sizes = map[string]int{"1.2.840.113549.1.12.1.3": 24, "1.2.840.113549.1.12.1.4": 16}

const (
	pkcs12KeyID = 1
	pkcs12IVID  = 2
	// sumBlock is the block of SHA-1.
	sumBlock = 64
)

func pkcs12Key(how pkix.AlgorithmIdentifier, passphrase []byte, size int) (key, iv []byte, err error) {
	var p struct {
		Salt   []byte
		Rounds int
	}
	if _, err := asn1.Unmarshal(how.Parameters.FullBytes, &p); err != nil {
		return nil, nil, fmt.Errorf("the private key file: %w", err)
	}
	if p.Rounds < 1 || len(p.Salt) == 0 {
		return nil, nil, errors.New("the private key file has no salt or no rounds")
	}
	var word []byte
	for _, unit := range append(utf16.Encode([]rune(string(passphrase))), 0) {
		word = append(word, byte(unit>>8), byte(unit))
	}
	key = pkcs12Bytes(pkcs12KeyID, word, p.Salt, p.Rounds, size)
	if size == 16 {
		// With keys, the third one is the first again.
		key = append(key, key[:8]...)
	}
	return key, pkcs12Bytes(pkcs12IVID, word, p.Salt, p.Rounds, 8), nil
}

func pkcs12Bytes(id byte, word, salt []byte, rounds, size int) []byte {
	mix := append(whole(salt), whole(word)...)
	var out []byte
	for {
		sum := sha1.Sum(append(bytes.Repeat([]byte{id}, sumBlock), mix...))
		for range rounds - 1 {
			sum = sha1.Sum(sum[:])
		}
		if out = append(out, sum[:]...); len(out) >= size {
			return out[:size]
		}
		// Each block of the mix grows by the sum and one, as a number of its size.
		add := bytes.Repeat(sum[:], sumBlock/len(sum)+1)[:sumBlock]
		for at := 0; at < len(mix); at += sumBlock {
			carry := 1
			for i := sumBlock - 1; i >= 0; i-- {
				carry += int(mix[at+i]) + int(add[i])
				mix[at+i], carry = byte(carry), carry>>8
			}
		}
	}
}

// whole repeats a text until it fills whole blocks.
func whole(text []byte) []byte {
	size := (len(text) + sumBlock - 1) / sumBlock * sumBlock
	return bytes.Repeat(text, sumBlock)[:size]
}
