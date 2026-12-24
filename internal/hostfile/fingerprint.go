// fingerprint.go writes a key for a person to compare: its fingerprint and its picture.

package hostfile

import (
	"crypto/dsa"
	"crypto/ecdsa"
	"crypto/md5"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Type is the short name ssh gives a kind of key.
func Type(key ssh.PublicKey) string {
	name := key.Type()
	suffix := ""
	if cert, ok := key.(*ssh.Certificate); ok {
		name, suffix = cert.Key.Type(), "-CERT"
	}
	switch {
	case name == ssh.KeyAlgoSKECDSA384:
		return "ECDSA384-SK" + suffix
	case strings.HasPrefix(name, "sk-ecdsa-"):
		return "ECDSA-SK" + suffix
	case strings.HasPrefix(name, "sk-ssh-"):
		return "ED25519-SK" + suffix
	case strings.HasPrefix(name, "ecdsa-"):
		return "ECDSA" + suffix
	case name == ssh.InsecureKeyAlgoDSA:
		return "DSA" + suffix
	}
	return strings.ToUpper(strings.TrimPrefix(name, "ssh-")) + suffix
}

// Bits is the size of a key.
func Bits(key ssh.PublicKey) int {
	if cert, ok := key.(*ssh.Certificate); ok {
		key = cert.Key
	}
	switch key.Type() {
	case ssh.KeyAlgoMLDSA44Ed25519:
		return 512
	case ssh.KeyAlgoMLDSA87P384:
		return 640
	}
	if with, ok := key.(ssh.CryptoPublicKey); ok {
		switch plain := with.CryptoPublicKey().(type) {
		case *rsa.PublicKey:
			return plain.N.BitLen()
		case *ecdsa.PublicKey:
			return plain.Curve.Params().BitSize
		case *dsa.PublicKey:
			return plain.P.BitLen()
		}
	}
	return 256
}

func plain(key ssh.PublicKey) []byte {
	if cert, ok := key.(*ssh.Certificate); ok {
		key = cert.Key
	}
	return key.Marshal()
}

func Fingerprint(key ssh.PublicKey, kind string) string {
	if strings.EqualFold(kind, "md5") {
		sum := md5.Sum(plain(key))
		return "MD5:" + strings.ReplaceAll(fmt.Sprintf("% x", sum[:]), " ", ":")
	}
	sum := sha256.Sum256(plain(key))
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// The size of the picture of a key.
const (
	pictureWide = 17
	pictureHigh = 9
)

func Picture(key ssh.PublicKey, kind string) string {
	const marks = " .o+=*BOX@%&#/^SE"
	last := len(marks) - 1
	digest, name := []byte(nil), "SHA256"
	if strings.EqualFold(kind, "md5") {
		sum := md5.Sum(plain(key))
		digest, name = sum[:], "MD5"
	} else {
		sum := sha256.Sum256(plain(key))
		digest = sum[:]
	}
	var field [pictureWide][pictureHigh]int
	x, y := pictureWide/2, pictureHigh/2
	for _, step := range digest {
		for range 4 {
			x = min(max(x+int(step&1)*2-1, 0), pictureWide-1)
			y = min(max(y+int(step>>1&1)*2-1, 0), pictureHigh-1)
			if field[x][y] < last-2 {
				field[x][y]++
			}
			step >>= 2
		}
	}
	field[pictureWide/2][pictureHigh/2], field[x][y] = last-1, last
	title := fmt.Sprintf("[%s %d]", Type(key), Bits(key))
	if len(title) > pictureWide {
		title = "[" + Type(key) + "]"
	}
	// ssh cuts off the last mark of a title that is as wide as the picture.
	title = title[:min(len(title), pictureWide-1)]
	var out strings.Builder
	out.WriteString(border(title) + "\n")
	for row := range pictureHigh {
		out.WriteByte('|')
		for column := range pictureWide {
			out.WriteByte(marks[field[column][row]])
		}
		out.WriteString("|\n")
	}
	return out.String() + border("["+name+"]")
}

func border(title string) string {
	left := (pictureWide - len(title)) / 2
	return "+" + strings.Repeat("-", left) + title + strings.Repeat("-", pictureWide-left-len(title)) + "+"
}
