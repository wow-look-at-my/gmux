// token.go holds tokenID.

package gss

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"github.com/jcmturner/gokrb5/v8/asn1tools"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/iana/chksumtype"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
)

// tokenID says what a token holds.
type tokenID [2]byte

var (
	tokenAPReq = tokenID{1, 0}
	tokenAPRep = tokenID{2, 0}
	tokenError = tokenID{3, 0}
	tokenMIC   = tokenID{1, 1}
)

// mechanism is the object identifier of a later kerberos with its tag and its length.
var mechanism = []byte{0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x12, 0x01, 0x02, 0x02}

// frame puts the head of RFC 2743 before a token.
func frame(id tokenID, body []byte) []byte {
	inner := slices.Concat(mechanism, id[:], body)
	return slices.Concat([]byte{0x60}, asn1tools.MarshalLengthBytes(len(inner)), inner)
}

// unframe gives the body of a token that has the given identifier.
func unframe(token []byte, id tokenID) ([]byte, error) {
	bad := errors.New("the token is malformed")
	if len(token) < 2 || token[0] != 0x60 {
		return nil, bad
	}
	size, rest := int(token[1]), token[2:]
	if size >= 0x80 {
		digits := size & 0x7f
		if digits < 1 || digits > 3 || len(rest) < digits {
			return nil, bad
		}
		size = 0
		for _, digit := range rest[:digits] {
			size = size<<8 | int(digit)
		}
		rest = rest[digits:]
	}
	rest, ours := bytes.CutPrefix(rest, mechanism)
	if !ours || size != len(rest)+len(mechanism) || len(rest) < 2 {
		return nil, bad
	}
	if tokenID(rest[:2]) != id {
		return nil, fmt.Errorf("the token has the type %x", rest[:2])
	}
	return rest[2:], nil
}

// The flags of the context, from RFC 4121.
const (
	flagDelegate  = 1
	flagMutual    = 2
	flagIntegrity = 32
)

// contextChecksum is the body of the checksum that starts a context, with the message that forwards a ticket.
func contextChecksum(forward []byte) types.Checksum {
	flags := uint32(flagMutual | flagIntegrity)
	if forward != nil {
		flags |= flagDelegate
	}
	body := binary.LittleEndian.AppendUint32(nil, 16)
	// No channel bindings: ssh has none.
	body = append(body, make([]byte, 16)...)
	body = binary.LittleEndian.AppendUint32(body, flags)
	if forward != nil {
		body = binary.LittleEndian.AppendUint16(body, 1)
		body = binary.LittleEndian.AppendUint16(body, uint16(len(forward)))
		body = append(body, forward...)
	}
	return types.Checksum{CksumType: chksumtype.GSSAPI, Checksum: body}
}

// mutualRequired is the option of an AP-REQ that asks for an AP-REP.
const mutualRequired = 1 << 29

// firstToken is the AP-REQ that opens the context.
func firstToken(cred *credential, auth types.Authenticator) ([]byte, error) {
	request, err := messages.NewAPReq(cred.ticket, cred.key, auth)
	if err != nil {
		return nil, err
	}
	request.APOptions = bits(mutualRequired)
	encoded, err := request.Marshal()
	if err != nil {
		return nil, err
	}
	return frame(tokenAPReq, encoded), nil
}

// openAnswer checks that the AP-REP comes from the service that the ticket is for. Only that service can read the time that
// it repeats.
func openAnswer(token []byte, cred *credential, auth types.Authenticator) (messages.EncAPRepPart, error) {
	var part messages.EncAPRepPart
	if body, err := unframe(token, tokenError); err == nil {
		var refused messages.KRBError
		if err := refused.Unmarshal(body); err != nil {
			return part, err
		}
		return part, fmt.Errorf("the server refuses the ticket: %w", refused)
	}
	body, err := unframe(token, tokenAPRep)
	if err != nil {
		return part, err
	}
	var answer messages.APRep
	if err := answer.Unmarshal(body); err != nil {
		return part, err
	}
	plain, err := crypto.DecryptEncPart(answer.EncPart, cred.key, keyusage.AP_REP_ENCPART)
	if err != nil {
		return part, fmt.Errorf("the answer of the server: %w", err)
	}
	if err := part.Unmarshal(plain); err != nil {
		return part, err
	}
	if !part.CTime.Equal(auth.CTime) || part.Cusec != auth.Cusec {
		return part, errors.New("the answer of the server is for another request")
	}
	return part, nil
}
