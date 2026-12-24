// mic.go holds side.

package gss

import (
	"bytes"
	"crypto/hmac"
	"crypto/rc4"
	"encoding/binary"
	"errors"
	"slices"

	"github.com/jcmturner/gokrb5/v8/crypto/rfc4757"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/types"
)

var errBadMIC = errors.New("the signature of the message is wrong")

// side is the end of a context that a message comes from.
type side bool

const (
	initiator side = false
	acceptor  side = true
)

// signer signs with the key that both sides agreed on.
type signer struct {
	key types.EncryptionKey
	// acceptorKey is true when the server chose the key.
	acceptorKey bool
}

// sign makes the token of RFC 4121, or that of RFC 4757 for an RC4 key.
func (s signer) sign(message []byte, sequence uint64, by side) ([]byte, error) {
	if s.key.KeyType == etypeID.RC4_HMAC {
		return s.signRC4(message, uint32(sequence), by)
	}
	// gokrb5 refuses a nil payload, and an empty message can be nil.
	token := gssapi.MICToken{SndSeqNum: sequence, Payload: append([]byte{}, message...)}
	usage := uint32(keyusage.GSSAPI_INITIATOR_SIGN)
	if by == acceptor {
		token.Flags |= gssapi.MICTokenFlagSentByAcceptor
		usage = keyusage.GSSAPI_ACCEPTOR_SIGN
	}
	if s.acceptorKey {
		token.Flags |= gssapi.MICTokenFlagAcceptorSubkey
	}
	if err := token.SetChecksum(s.key, usage); err != nil {
		return nil, err
	}
	return token.Marshal()
}

// verify makes the token again with the sequence number that the given one has.
func (s signer) verify(message, mic []byte, by side) error {
	sequence, ok := s.sequence(mic)
	if !ok {
		return errBadMIC
	}
	want, err := s.sign(message, sequence, by)
	if err != nil {
		return err
	}
	if !hmac.Equal(want, mic) {
		return errBadMIC
	}
	return nil
}

func (s signer) sequence(mic []byte) (uint64, bool) {
	if s.key.KeyType != etypeID.RC4_HMAC {
		if len(mic) < 16 {
			return 0, false
		}
		return binary.BigEndian.Uint64(mic[8:16]), true
	}
	body, err := unframe(mic, tokenMIC)
	if err != nil || len(body) != 22 {
		return 0, false
	}
	return uint64(binary.BigEndian.Uint32(s.sealRC4(body[14:22], body[6:14]))), true
}

// micUsageRC4 is the salt that RFC 4757 gives to a signature.
const micUsageRC4 = 15

func (s signer) signRC4(message []byte, sequence uint32, by side) ([]byte, error) {
	// The head names HMAC-MD5 as the signature and no encryption.
	head := []byte{0x11, 0x00, 0xff, 0xff, 0xff, 0xff}
	sum, err := rfc4757.Checksum(s.key.KeyValue, micUsageRC4, slices.Concat(tokenMIC[:], head, message))
	if err != nil {
		return nil, err
	}
	direction := byte(0)
	if by == acceptor {
		direction = 0xff
	}
	number := binary.BigEndian.AppendUint32(nil, sequence)
	number = append(number, bytes.Repeat([]byte{direction}, 4)...)
	return frame(tokenMIC, slices.Concat(head, s.sealRC4(sum[:8], number), sum[:8])), nil
}

// sealRC4 encrypts or decrypts the sequence number with a key from the checksum.
func (s signer) sealRC4(sum, number []byte) []byte {
	key := rfc4757.HMAC(rfc4757.HMAC(s.key.KeyValue, make([]byte, 4)), sum)
	sealed := make([]byte, len(number))
	// The key is an MD5 sum, whose size RC4 always takes.
	if stream, err := rc4.NewCipher(key); err == nil {
		stream.XORKeyStream(sealed, number)
	}
	return sealed
}
