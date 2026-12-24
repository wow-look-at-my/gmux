// buffer.go holds maxBitmap.

package krl

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// maxBitmap is the longest bitmap in bytes, as SSHBUF_MAX_BIGNUM.
const maxBitmap = 16384 / 8

var errShort = errors.New("krl: the data ends early")

// buffer reads the wire types of SSH from the front of its bytes.
type buffer []byte

// take returns the next n bytes.
func (b *buffer) take(n uint64) ([]byte, error) {
	if n > uint64(len(*b)) {
		return nil, errShort
	}
	head := (*b)[:n]
	*b = (*b)[n:]
	return head, nil
}

func (b *buffer) uint8() (uint8, error) {
	raw, err := b.take(1)
	if err != nil {
		return 0, err
	}
	return raw[0], nil
}

func (b *buffer) uint32() (uint32, error) {
	raw, err := b.take(4)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(raw), nil
}

func (b *buffer) uint64() (uint64, error) {
	raw, err := b.take(8)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(raw), nil
}

// str reads a string: its length, then its bytes.
func (b *buffer) str() (buffer, error) {
	size, err := b.uint32()
	if err != nil {
		return nil, err
	}
	return b.take(uint64(size))
}

// cstring reads a string that holds a zero byte at its end only. It drops that byte.
func (b *buffer) cstring() (string, error) {
	raw, err := b.str()
	if err != nil {
		return "", err
	}
	raw = bytes.TrimSuffix(raw, []byte{0})
	if bytes.IndexByte(raw, 0) >= 0 {
		return "", errors.New("krl: a zero byte inside a string")
	}
	return string(raw), nil
}

// bitmap reads an mpint that is not negative, without its leading zero bytes.
func (b *buffer) bitmap() ([]byte, error) {
	raw, err := b.str()
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 && raw[0]&0x80 != 0 {
		return nil, errors.New("krl: a negative bitmap")
	}
	if len(raw) > maxBitmap+1 || len(raw) == maxBitmap+1 && raw[0] != 0 {
		return nil, errors.New("krl: a bitmap that is too long")
	}
	return bytes.TrimLeft(raw, "\x00"), nil
}
