// Package krl reads the file of the OpenSSH setting RevokedHostKeys.
package krl

import (
	"bytes"
	"cmp"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"math"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
)

// List is the set of keys and certificates that a file revokes.
type List struct {
	// keys has the wire form of each plain key.
	keys    map[string]bool
	sha1s   map[[sha1.Size]byte]bool
	sha256s map[[sha256.Size]byte]bool
	// issuers is keyed by the wire form of the CA key. "" stands for every CA.
	issuers map[string]*issuer
}

// issuer has the certificates of one CA that are revoked.
type issuer struct {
	ids     map[string]bool
	serials []span
}

// span is the serials from lo to hi, both included.
type span struct{ lo, hi uint64 }

func newList() *List {
	return &List{
		keys:    map[string]bool{},
		sha1s:   map[[sha1.Size]byte]bool{},
		sha256s: map[[sha256.Size]byte]bool{},
		issuers: map[string]*issuer{},
	}
}

// Parse reads a KRL or a text list of keys.
func Parse(text []byte) (*List, error) {
	if body, ok := bytes.CutPrefix(text, []byte(magic)); ok {
		return parseKRL(body)
	}
	return parseText(text)
}

// Revoked reports whether the list revokes a key or a certificate.
// A certificate is revoked too when its own key or its CA key is.
func (l *List) Revoked(key ssh.PublicKey) bool {
	cert, ok := key.(*ssh.Certificate)
	if !ok {
		return l.hasKey(key.Marshal())
	}
	ca := cert.SignatureKey.Marshal()
	return l.hasKey(cert.Key.Marshal()) ||
		l.issuers[string(ca)].has(cert) ||
		l.issuers[""].has(cert) ||
		l.hasKey(ca)
}

func (l *List) hasKey(blob []byte) bool {
	return l.sha1s[sha1.Sum(blob)] || l.sha256s[sha256.Sum256(blob)] || l.keys[string(blob)]
}

// issuer returns the entry of a CA, and makes it when it is missing.
func (l *List) issuer(ca string) *issuer {
	if l.issuers[ca] == nil {
		l.issuers[ca] = &issuer{ids: map[string]bool{}}
	}
	return l.issuers[ca]
}

// has ignores the serial zero: it says that the CA gave none.
func (i *issuer) has(cert *ssh.Certificate) bool {
	if i == nil {
		return false
	}
	if i.ids[strings.TrimSuffix(cert.KeyId, "\x00")] {
		return true
	}
	if cert.Serial == 0 {
		return false
	}
	_, found := slices.BinarySearchFunc(i.serials, cert.Serial, func(s span, serial uint64) int {
		if s.lo <= serial && serial <= s.hi {
			return 0
		}
		return cmp.Compare(s.lo, serial)
	})
	return found
}

// revoke adds the serials from lo to hi. The serials are in order only after settle.
func (i *issuer) revoke(lo, hi uint64) error {
	if lo == 0 || lo > hi {
		return errors.New("krl: a bad range of serials")
	}
	i.serials = appendSpan(i.serials, span{lo, hi})
	return nil
}

// settle sorts the serials and joins the spans that touch.
func (i *issuer) settle() {
	slices.SortFunc(i.serials, func(a, b span) int { return cmp.Compare(a.lo, b.lo) })
	joined := i.serials[:0]
	for _, s := range i.serials {
		joined = appendSpan(joined, s)
	}
	i.serials = joined
}

// appendSpan joins a span to the last one when it starts in it or right after it.
func appendSpan(spans []span, s span) []span {
	if n := len(spans); n > 0 {
		last := &spans[n-1]
		if s.lo >= last.lo && (last.hi == math.MaxUint64 || s.lo <= last.hi+1) {
			last.hi = max(last.hi, s.hi)
			return spans
		}
	}
	return append(spans, s)
}
