// parse.go holds sectionCertificates.

package krl

import (
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"math/bits"
)

const (
	magic         = "SSHKRL\n\x00"
	formatVersion = 1
)

// The types of the sections of a KRL.
const (
	sectionCertificates = 1
	sectionExplicitKey  = 2
	sectionSHA1         = 3
	sectionSignature    = 4
	sectionSHA256       = 5
	sectionExtension    = 255
)

// The types of the sections inside a certificate section.
const (
	certSerialList   = 0x20
	certSerialRange  = 0x21
	certSerialBitmap = 0x22
	certKeyID        = 0x23
	certExtension    = 0x39
)

// parseKRL reads what follows the magic of a KRL.
func parseKRL(b buffer) (*List, error) {
	if err := parseHeader(&b); err != nil {
		return nil, err
	}
	l := newList()
	for len(b) > 0 {
		kind, body, err := section(&b)
		if err != nil {
			return nil, err
		}
		if kind == sectionSignature {
			// The body is the key. The signature is one more string, and OpenSSH checks neither.
			if _, err := b.str(); err != nil {
				return nil, err
			}
			continue
		}
		if err := l.parseSection(kind, body); err != nil {
			return nil, err
		}
	}
	for _, i := range l.issuers {
		i.settle()
	}
	return l, nil
}

func parseHeader(b *buffer) error {
	version, err := b.uint32()
	if err != nil {
		return err
	}
	if version != formatVersion {
		return fmt.Errorf("krl: unknown format version %d", version)
	}
	// The KRL's version, its date and its flags.
	if _, err := b.take(3 * 8); err != nil {
		return err
	}
	if _, err := b.str(); err != nil {
		return err
	}
	_, err = b.cstring()
	return err
}

// section reads the type and the body of a section.
func section(b *buffer) (uint8, buffer, error) {
	kind, err := b.uint8()
	if err != nil {
		return 0, nil, err
	}
	body, err := b.str()
	return kind, body, err
}

func (l *List) parseSection(kind uint8, b buffer) error {
	switch kind {
	case sectionCertificates:
		return l.parseCertificates(b)
	case sectionExplicitKey:
		return eachString(b, func(blob []byte) error {
			l.keys[string(blob)] = true
			return nil
		})
	case sectionSHA1:
		return eachString(b, func(hash []byte) error {
			if len(hash) != sha1.Size {
				return errors.New("krl: a SHA1 hash of the wrong length")
			}
			l.sha1s[[sha1.Size]byte(hash)] = true
			return nil
		})
	case sectionSHA256:
		return eachString(b, func(hash []byte) error {
			if len(hash) != sha256.Size {
				return errors.New("krl: a SHA256 hash of the wrong length")
			}
			l.sha256s[[sha256.Size]byte(hash)] = true
			return nil
		})
	case sectionExtension:
		return parseExtension(b)
	}
	return fmt.Errorf("krl: unknown section %d", kind)
}

func eachString(b buffer, add func([]byte) error) error {
	for len(b) > 0 {
		s, err := b.str()
		if err != nil {
			return err
		}
		if err := add(s); err != nil {
			return err
		}
	}
	return nil
}

// parseExtension refuses a critical extension. OpenSSH defines no extension.
func parseExtension(b buffer) error {
	name, err := b.cstring()
	if err != nil {
		return err
	}
	critical, err := b.uint8()
	if err != nil {
		return err
	}
	if _, err := b.str(); err != nil {
		return err
	}
	if len(b) > 0 {
		return errTrailing
	}
	if critical != 0 {
		return fmt.Errorf("krl: unknown critical extension %q", name)
	}
	return nil
}

var errTrailing = errors.New("krl: data after the end of a section")

func (l *List) parseCertificates(b buffer) error {
	blob, err := b.str()
	if err != nil {
		return err
	}
	// The reserved field.
	if _, err := b.str(); err != nil {
		return err
	}
	ca := ""
	if len(blob) > 0 {
		key, err := parseKey(blob)
		if err != nil {
			return fmt.Errorf("krl: the CA key: %w", err)
		}
		ca = string(key.Marshal())
	}
	i := l.issuer(ca)
	for len(b) > 0 {
		kind, body, err := section(&b)
		if err != nil {
			return err
		}
		if err := i.parseSection(kind, body); err != nil {
			return err
		}
	}
	return nil
}

func (i *issuer) parseSection(kind uint8, b buffer) error {
	switch kind {
	case certSerialList:
		for len(b) > 0 {
			serial, err := b.uint64()
			if err != nil {
				return err
			}
			if err := i.revoke(serial, serial); err != nil {
				return err
			}
		}
		return nil
	case certSerialRange:
		return i.parseRange(b)
	case certSerialBitmap:
		return i.parseBitmap(b)
	case certKeyID:
		for len(b) > 0 {
			id, err := b.cstring()
			if err != nil {
				return err
			}
			i.ids[id] = true
		}
		return nil
	case certExtension:
		return parseExtension(b)
	}
	return fmt.Errorf("krl: unknown certificate section %d", kind)
}

func (i *issuer) parseRange(b buffer) error {
	lo, err := b.uint64()
	if err != nil {
		return err
	}
	hi, err := b.uint64()
	if err != nil {
		return err
	}
	if len(b) > 0 {
		return errTrailing
	}
	return i.revoke(lo, hi)
}

// parseBitmap reads a first serial and a big-endian bitmap. Bit n is the serial first+n.
func (i *issuer) parseBitmap(b buffer) error {
	first, err := b.uint64()
	if err != nil {
		return err
	}
	bitmap, err := b.bitmap()
	if err != nil {
		return err
	}
	if len(b) > 0 {
		return errTrailing
	}
	if len(bitmap) == 0 {
		return nil
	}
	top := uint64(len(bitmap)*8 - 1 - bits.LeadingZeros8(bitmap[0]))
	if top > math.MaxUint64-first {
		return errors.New("krl: a bitmap past the last serial")
	}
	for n := range top + 1 {
		if bitmap[len(bitmap)-1-int(n/8)]>>(n%8)&1 == 0 {
			continue
		}
		if err := i.revoke(first+n, first+n); err != nil {
			return err
		}
	}
	return nil
}
