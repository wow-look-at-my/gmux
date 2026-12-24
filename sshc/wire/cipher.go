// cipher.go holds noneCipher.

package wire

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"github.com/wow-look-at-my/go-containers/set"
	"hash"
	"io"
)

const (
	packetSizeMultiple = 16

	// maxPacket is the limit of OpenSSH. It also keeps the sums of lengths from an overflow.
	maxPacket = 256 * 1024
)

// noneCipher leaves the bytes as they are. The first key exchange uses it.
type noneCipher struct{}

func (c noneCipher) XORKeyStream(dst, src []byte) {
	copy(dst, src)
}

type cipherMode struct {
	keySize   int
	ivSize    int
	blockSize int
	// strength is how many bytes of a key exchange the key is worth.
	strength int
	create   func(key, iv, macKey []byte, algs DirectionAlgorithms) (packetCipher, error)
}

// cipherModes has every cipher this package can use.
var cipherModes = map[string]*cipherMode{
	CipherChaCha20Poly1305:     {64, 0, 8, 64, newChaCha20Cipher},
	CipherAES128GCM:            {16, 12, aes.BlockSize, 16, newGCMCipher},
	CipherAES256GCM:            {32, 12, aes.BlockSize, 32, newGCMCipher},
	CipherAES128CTR:            {16, aes.BlockSize, aes.BlockSize, 16, newCTRCipher},
	CipherAES192CTR:            {24, aes.BlockSize, aes.BlockSize, 24, newCTRCipher},
	CipherAES256CTR:            {32, aes.BlockSize, aes.BlockSize, 32, newCTRCipher},
	InsecureCipherAES128CBC:    {16, aes.BlockSize, aes.BlockSize, 16, cbcMode(aes.NewCipher)},
	InsecureCipherAES192CBC:    {24, aes.BlockSize, aes.BlockSize, 24, cbcMode(aes.NewCipher)},
	InsecureCipherAES256CBC:    {32, aes.BlockSize, aes.BlockSize, 32, cbcMode(aes.NewCipher)},
	InsecureCipherTripleDESCBC: {24, des.BlockSize, des.BlockSize, 14, cbcMode(des.NewTripleDESCipher)},
}

// aeadCiphers authenticate on their own and take no MAC.
var aeadCiphers = set.Of[string](CipherAES128GCM,
	CipherAES256GCM,
	CipherChaCha20Poly1305)

func newCTRCipher(key, iv, macKey []byte, algs DirectionAlgorithms) (packetCipher, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	mac := macModes[algs.MAC].new(macKey)
	return &streamPacketCipher{
		mac:       mac,
		etm:       macModes[algs.MAC].etm,
		macResult: make([]byte, mac.Size()),
		cipher:    cipher.NewCTR(block, iv),
	}, nil
}

// prefixLen is the length of the packet length and the padding length.
const prefixLen = 5

// streamPacketCipher is a packetCipher on a stream cipher.
type streamPacketCipher struct {
	mac    hash.Hash
	cipher cipher.Stream
	etm    bool

	// These stay between packets to save allocations.
	prefix      [prefixLen]byte
	seqNumBytes [4]byte
	padding     [2 * packetSizeMultiple]byte
	packetData  []byte
	macResult   []byte
}

func (s *streamPacketCipher) readCipherPacket(seqNum uint32, r io.Reader) ([]byte, error) {
	if _, err := io.ReadFull(r, s.prefix[:]); err != nil {
		return nil, err
	}

	var encryptedPaddingLength [1]byte
	if s.mac != nil && s.etm {
		copy(encryptedPaddingLength[:], s.prefix[4:5])
		s.cipher.XORKeyStream(s.prefix[4:5], s.prefix[4:5])
	} else {
		s.cipher.XORKeyStream(s.prefix[:], s.prefix[:])
	}

	length := binary.BigEndian.Uint32(s.prefix[0:4])
	paddingLength := uint32(s.prefix[4])

	var macSize uint32
	if s.mac != nil {
		s.mac.Reset()
		binary.BigEndian.PutUint32(s.seqNumBytes[:], seqNum)
		s.mac.Write(s.seqNumBytes[:])
		if s.etm {
			s.mac.Write(s.prefix[:4])
			s.mac.Write(encryptedPaddingLength[:])
		} else {
			s.mac.Write(s.prefix[:])
		}
		macSize = uint32(s.mac.Size())
	}

	if length <= paddingLength+1 {
		return nil, errors.New("ssh: invalid packet length, packet too small")
	}

	if length > maxPacket {
		return nil, errors.New("ssh: invalid packet length, packet too large")
	}

	// The check above keeps length-1+macSize from an overflow.
	if uint32(cap(s.packetData)) < length-1+macSize {
		s.packetData = make([]byte, length-1+macSize)
	} else {
		s.packetData = s.packetData[:length-1+macSize]
	}

	if _, err := io.ReadFull(r, s.packetData); err != nil {
		return nil, err
	}
	mac := s.packetData[length-1:]
	data := s.packetData[:length-1]

	if s.mac != nil && s.etm {
		s.mac.Write(data)
	}

	s.cipher.XORKeyStream(data, data)

	if s.mac != nil {
		if !s.etm {
			s.mac.Write(data)
		}
		s.macResult = s.mac.Sum(s.macResult[:0])
		if subtle.ConstantTimeCompare(s.macResult, mac) != 1 {
			return nil, errors.New("ssh: MAC failure")
		}
	}

	return s.packetData[:length-paddingLength-1], nil
}

func (s *streamPacketCipher) writeCipherPacket(seqNum uint32, w io.Writer, rand io.Reader, packet []byte) error {
	if len(packet) > maxPacket {
		return errors.New("ssh: packet too large")
	}

	aadlen := 0
	if s.mac != nil && s.etm {
		// The packet length is not encrypted.
		aadlen = 4
	}

	paddingLength := packetSizeMultiple - (prefixLen+len(packet)-aadlen)%packetSizeMultiple
	if paddingLength < 4 {
		paddingLength += packetSizeMultiple
	}

	length := len(packet) + 1 + paddingLength
	binary.BigEndian.PutUint32(s.prefix[:], uint32(length))
	s.prefix[4] = byte(paddingLength)
	padding := s.padding[:paddingLength]
	if _, err := io.ReadFull(rand, padding); err != nil {
		return err
	}

	if s.mac != nil {
		s.mac.Reset()
		binary.BigEndian.PutUint32(s.seqNumBytes[:], seqNum)
		s.mac.Write(s.seqNumBytes[:])

		if s.etm {
			// The MAC covers the encrypted padding length.
			s.cipher.XORKeyStream(s.prefix[4:5], s.prefix[4:5])
		}

		s.mac.Write(s.prefix[:])

		if !s.etm {
			s.mac.Write(packet)
			s.mac.Write(padding)
		}
	}

	if !(s.mac != nil && s.etm) {
		s.cipher.XORKeyStream(s.prefix[:], s.prefix[:])
	}

	s.cipher.XORKeyStream(packet, packet)
	s.cipher.XORKeyStream(padding, padding)

	if s.mac != nil && s.etm {
		s.mac.Write(packet)
		s.mac.Write(padding)
	}

	if _, err := w.Write(s.prefix[:]); err != nil {
		return err
	}
	if _, err := w.Write(packet); err != nil {
		return err
	}
	if _, err := w.Write(padding); err != nil {
		return err
	}

	if s.mac != nil {
		s.macResult = s.mac.Sum(s.macResult[:0])
		if _, err := w.Write(s.macResult); err != nil {
			return err
		}
	}

	return nil
}
