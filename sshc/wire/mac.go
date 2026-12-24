// mac.go holds truncatingMAC.

package wire

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"hash"

	"github.com/wow-look-at-my/go-tmux/internal/umac"
)

type macMode struct {
	keySize int
	// etm says that the MAC covers the encrypted packet.
	etm bool
	new func(key []byte) hash.Hash
}

// truncatingMAC is a MAC cut to a length.
type truncatingMAC struct {
	hash.Hash
	length int
}

func (t truncatingMAC) Sum(in []byte) []byte {
	return t.Hash.Sum(in)[:len(in)+t.length]
}

func (t truncatingMAC) Size() int { return t.length }

// umacHash gives UMAC the form of an HMAC, whose input starts with the sequence number. UMAC takes that as its nonce.
type umacHash struct {
	mac    *umac.MAC
	size   int
	packet []byte
}

func (u *umacHash) Write(data []byte) (int, error) {
	u.packet = append(u.packet, data...)
	return len(data), nil
}

func (u *umacHash) Sum(in []byte) []byte {
	var nonce [8]byte
	copy(nonce[4:], u.packet[:4])
	return append(in, u.mac.Sum(nonce, u.packet[4:])...)
}

func (u *umacHash) Reset()         { u.packet = u.packet[:0] }
func (u *umacHash) Size() int      { return u.size }
func (u *umacHash) BlockSize() int { return 1 }

// macModes has every MAC this package can use.
var macModes = map[string]*macMode{}

func init() {
	for _, one := range []struct {
		name, etm string
		keySize   int
		new       func(key []byte) hash.Hash
	}{
		{UMAC64, UMAC64ETM, 16, newUMAC(8)},
		{UMAC128, UMAC128ETM, 16, newUMAC(16)},
		{HMACSHA256, HMACSHA256ETM, sha256.Size, newHMAC(sha256.New, sha256.Size)},
		{HMACSHA512, HMACSHA512ETM, sha512.Size, newHMAC(sha512.New, sha512.Size)},
		{HMACSHA1, HMACSHA1ETM, sha1.Size, newHMAC(sha1.New, sha1.Size)},
		{InsecureHMACSHA196, InsecureHMACSHA196ETM, sha1.Size, newHMAC(sha1.New, 12)},
		{InsecureHMACMD5, InsecureHMACMD5ETM, md5.Size, newHMAC(md5.New, md5.Size)},
		{InsecureHMACMD596, InsecureHMACMD596ETM, md5.Size, newHMAC(md5.New, 12)},
	} {
		macModes[one.name] = &macMode{one.keySize, false, one.new}
		macModes[one.etm] = &macMode{one.keySize, true, one.new}
	}
}

func newHMAC(digest func() hash.Hash, length int) func(key []byte) hash.Hash {
	return func(key []byte) hash.Hash {
		return truncatingMAC{hmac.New(digest, key), length}
	}
}

func newUMAC(size int) func(key []byte) hash.Hash {
	return func(key []byte) hash.Hash {
		mac, err := umac.New(key, size)
		if err != nil {
			// The key and the size are of this file, so they fit.
			panic(err)
		}
		return &umacHash{mac: mac, size: size}
	}
}
