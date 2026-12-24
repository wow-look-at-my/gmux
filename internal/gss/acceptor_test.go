package gss

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/jcmturner/gofork/encoding/asn1"
	"github.com/jcmturner/gokrb5/v8/asn1tools"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/iana/asnAppTag"
	"github.com/jcmturner/gokrb5/v8/iana/chksumtype"
	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/iana/msgtype"
	"github.com/jcmturner/gokrb5/v8/keytab"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
	"github.com/stretchr/testify/require"
)

// service is the server side of the exchange, on the service half of gokrb5. It is an ssh.GSSAPIServer.
type service struct {
	t    *testing.T
	keys *keytab.Keytab
	// ownKey makes the server choose the key of the context.
	ownKey bool
	// change alters the answer before it is encrypted.
	change func(*messages.EncAPRepPart)

	flags     uint32
	sequence  uint64
	signer    signer
	forwarded *messages.KRBCred
	deleted   bool
}

func (s *service) AcceptSecContext(token []byte) ([]byte, string, bool, error) {
	body, err := unframe(token, tokenAPReq)
	if err != nil {
		return nil, "", false, err
	}
	var request messages.APReq
	if err := request.Unmarshal(body); err != nil {
		return nil, "", false, err
	}
	if ok, err := request.Verify(s.keys, time.Minute, types.HostAddress{}, nil); !ok {
		return nil, "", false, err
	}
	if bitsValue(request.APOptions)&mutualRequired == 0 {
		return nil, "", false, errors.New("the client does not ask for mutual authentication")
	}
	auth, ticket := request.Authenticator, request.Ticket.DecryptedEncPart
	if err := s.readChecksum(auth.Cksum, ticket.Key); err != nil {
		return nil, "", false, err
	}
	part := messages.EncAPRepPart{CTime: auth.CTime, Cusec: auth.Cusec, SequenceNumber: 77}
	s.signer = signer{key: auth.SubKey}
	if len(auth.SubKey.KeyValue) != keySizes[auth.SubKey.KeyType] {
		return nil, "", false, errors.New("the key of the client has the wrong size")
	}
	if s.ownKey {
		part.Subkey, err = newKey(auth.SubKey)
		require.NoError(s.t, err)
		s.signer = signer{key: part.Subkey, acceptorKey: true}
	}
	if s.change != nil {
		s.change(&part)
	}
	s.sequence = uint64(auth.SeqNumber)
	plain, err := asn1.Marshal(part)
	require.NoError(s.t, err)
	sealed, err := crypto.GetEncryptedData(asn1tools.AddASNAppTag(plain, asnAppTag.EncAPRepPart), ticket.Key, keyusage.AP_REP_ENCPART, 0)
	require.NoError(s.t, err)
	answer, err := asn1.Marshal(messages.APRep{PVNO: 5, MsgType: msgtype.KRB_AP_REP, EncPart: sealed})
	require.NoError(s.t, err)
	return frame(tokenAPRep, asn1tools.AddASNAppTag(answer, asnAppTag.APREP)), ticket.CName.PrincipalNameString() + "@" + ticket.CRealm, false, nil
}

// readChecksum reads the flags and the forwarded ticket, as RFC 4121 lays them out.
func (s *service) readChecksum(sum types.Checksum, key types.EncryptionKey) error {
	b := sum.Checksum
	if sum.CksumType != chksumtype.GSSAPI || len(b) < 24 || binary.LittleEndian.Uint32(b) != 16 {
		return errors.New("the checksum is not the one of GSSAPI")
	}
	s.flags = binary.LittleEndian.Uint32(b[20:])
	if s.flags&flagDelegate == 0 {
		return nil
	}
	if binary.LittleEndian.Uint16(b[24:]) != 1 || int(binary.LittleEndian.Uint16(b[26:])) != len(b)-28 {
		return errors.New("the part with the forwarded ticket is malformed")
	}
	s.forwarded = &messages.KRBCred{}
	if err := s.forwarded.Unmarshal(b[28:]); err != nil {
		return err
	}
	// Heimdal can leave it in the clear, since the message around it is encrypted.
	if s.forwarded.EncPart.EType == 0 {
		return s.forwarded.DecryptedEncPart.Unmarshal(s.forwarded.EncPart.Cipher)
	}
	return s.forwarded.DecryptEncPart(key)
}

// VerifyMIC reads the signature with gokrb5, whose code did not make it for the types with a gokrb5 token.
func (s *service) VerifyMIC(message, mic []byte) error {
	if s.signer.key.KeyType == etypeID.RC4_HMAC {
		return s.signer.verify(message, mic, initiator)
	}
	var token gssapi.MICToken
	if err := token.Unmarshal(mic, false); err != nil {
		return err
	}
	if token.SndSeqNum != s.sequence {
		return errors.New("the sequence number is wrong")
	}
	s.sequence++
	token.Payload = message
	_, err := token.Verify(s.signer.key, keyusage.GSSAPI_INITIATOR_SIGN)
	return err
}

func (s *service) sign(message string) []byte {
	mic, err := s.signer.sign([]byte(message), 77, acceptor)
	require.NoError(s.t, err)
	return mic
}

func (s *service) DeleteSecContext() error {
	s.deleted = true
	return nil
}

// refusalToken is what a server sends in the place of an answer.
func refusalToken(t *testing.T, code int32) []byte {
	refused := messages.NewKRBError(hostService("server.example.test"), home, code, "")
	b, err := refused.Marshal()
	require.NoError(t, err)
	return frame(tokenError, b)
}
