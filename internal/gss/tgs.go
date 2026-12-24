// tgs.go holds forwardable.

package gss

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jcmturner/gofork/encoding/asn1"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/iana"
	"github.com/jcmturner/gokrb5/v8/iana/errorcode"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/iana/msgtype"
	"github.com/jcmturner/gokrb5/v8/iana/nametype"
	"github.com/jcmturner/gokrb5/v8/iana/patype"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
)

// The flags of tickets and the options of requests share these bits.
const (
	forwardable  = 1 << 30
	forwarded    = 1 << 29
	proxiable    = 1 << 28
	renewable    = 1 << 23
	canonicalize = 1 << 16
)

// maxReferrals ends a chain of realms that send this client to each other.
const maxReferrals = 10

// serviceTicket gets a ticket for host/NAME, for the first name that has one.
func (c *Client) serviceTicket(ctx context.Context, from *cache, host string) (*credential, error) {
	if cred := c.heldTicket(from, host); cred != nil {
		return cred, nil
	}
	refused := errors.New("the host has no name")
	for name := range c.hostNames(ctx, host) {
		if cred := c.heldTicket(from, name); cred != nil {
			return cred, nil
		}
		cred, err := c.requestService(ctx, from, name)
		if err == nil {
			// The ticket stays with this client, and the cache of the user stays as it is.
			from.creds = append(from.creds, cred)
			return cred, nil
		}
		refused = err
		if !unknownService(err) {
			break
		}
	}
	return nil, fmt.Errorf("no ticket for host/%s: %w", host, refused)
}

// heldTicket finds a ticket for host/NAME that the cache has, in the realm that krb5.conf gives to the host.
func (c *Client) heldTicket(from *cache, name string) *credential {
	realm := c.conf.hostRealm(name)
	return from.find(c.now(from), func(cred *credential) bool {
		return cred.server.name.Equal(hostService(name)) && (realm == "" || realm == cred.server.realm)
	})
}

func hostService(name string) types.PrincipalName {
	return types.PrincipalName{NameType: nametype.KRB_NT_SRV_HST, NameString: []string{"host", name}}
}

func grantingService(realm string) types.PrincipalName {
	return types.PrincipalName{NameType: nametype.KRB_NT_SRV_INST, NameString: []string{"krbtgt", realm}}
}

func unknownService(err error) bool {
	var refused messages.KRBError
	return errors.As(err, &refused) && refused.ErrorCode == errorcode.KDC_ERR_S_PRINCIPAL_UNKNOWN
}

// requestService asks the realm of the host. With no known realm it asks the realm of the user, which can refer to another.
func (c *Client) requestService(ctx context.Context, from *cache, host string) (*credential, error) {
	realm := c.realmOf(ctx, host)
	if realm != "" {
		return c.requestIn(ctx, from, host, realm)
	}
	cred, err := c.requestIn(ctx, from, host, from.owner.realm)
	if guess := domainRealm(host); unknownService(err) && guess != "" && guess != from.owner.realm {
		if guessed, wrong := c.requestIn(ctx, from, host, guess); wrong == nil {
			return guessed, nil
		}
	}
	return cred, err
}

// requestIn asks one realm for the ticket, and follows its referrals.
func (c *Client) requestIn(ctx context.Context, from *cache, host, realm string) (*credential, error) {
	granting, err := c.realmTicket(ctx, from, realm)
	if err != nil {
		return nil, err
	}
	want := hostService(host)
	for range maxReferrals {
		cred, err := c.ask(ctx, from, granting, want, canonicalize)
		if err != nil || cred.server.name.Equal(want) {
			return cred, err
		}
		granting = cred
	}
	return nil, fmt.Errorf("the realm %s refers to too many others", realm)
}

// realmTicket gets a ticket-granting ticket for a realm. Realms between the user's and that one can give it in steps.
func (c *Client) realmTicket(ctx context.Context, from *cache, realm string) (*credential, error) {
	granting := func(realm string) *credential {
		return from.find(c.now(from), func(cred *credential) bool { return cred.grantsFor() == realm })
	}
	if cred := granting(realm); cred != nil {
		return cred, nil
	}
	step := granting(from.owner.realm)
	if step == nil {
		return nil, fmt.Errorf("%w: %s has no ticket-granting ticket of %s", ErrNoTickets, from.name, from.owner)
	}
	for range maxReferrals {
		cred, err := c.ask(ctx, from, step, grantingService(realm), canonicalize)
		if err != nil {
			return nil, err
		}
		from.creds = append(from.creds, cred)
		if cred.grantsFor() == realm {
			return cred, nil
		}
		step = cred
	}
	return nil, fmt.Errorf("the way to the realm %s has too many realms", realm)
}

// ask makes one request to the ticket-granting service that the granting ticket is for. The types given come first.
func (c *Client) ask(ctx context.Context, from *cache, granting *credential, want types.PrincipalName, options uint32, first ...int32) (*credential, error) {
	realm := granting.grantsFor()
	nonce, err := randomNumber()
	if err != nil {
		return nil, err
	}
	options |= granting.flags & (forwardable | proxiable | renewable)
	body := messages.KDCReqBody{
		KDCOptions: bits(options),
		Realm:      realm,
		SName:      want,
		Till:       granting.end,
		Nonce:      nonce,
		EType:      preferring(first, c.conf.encryptionTypes()),
	}
	if options&renewable != 0 {
		body.RTime = granting.renew
	}
	proof, err := c.proof(from, granting, body)
	if err != nil {
		return nil, err
	}
	request := messages.TGSReq{KDCReqFields: messages.KDCReqFields{
		PVNO:    iana.PVNO,
		MsgType: msgtype.KRB_TGS_REQ,
		PAData:  types.PADataSequence{{PADataType: patype.PA_TGS_REQ, PADataValue: proof}},
		ReqBody: body,
	}}
	message, err := request.Marshal()
	if err != nil {
		return nil, err
	}
	reply, err := c.send(ctx, realm, message)
	if err != nil {
		return nil, fmt.Errorf("%s@%s: %w", want.PrincipalNameString(), realm, err)
	}
	return openReply(reply, from.owner, granting, body)
}

// proof is the AP-REQ that shows the granting ticket, with a checksum of the request.
func (c *Client) proof(from *cache, granting *credential, body messages.KDCReqBody) ([]byte, error) {
	encoded, err := body.Marshal()
	if err != nil {
		return nil, err
	}
	etype, err := crypto.GetEtype(granting.key.KeyType)
	if err != nil {
		return nil, err
	}
	sum, err := etype.GetChecksumHash(granting.key.KeyValue, encoded, keyusage.TGS_REQ_PA_TGS_REQ_AP_REQ_AUTHENTICATOR_CHKSUM)
	if err != nil {
		return nil, err
	}
	auth, err := c.authenticator(from)
	if err != nil {
		return nil, err
	}
	auth.Cksum = types.Checksum{CksumType: etype.GetHashID(), Checksum: sum}
	request, err := messages.NewAPReq(granting.ticket, granting.key, auth)
	if err != nil {
		return nil, err
	}
	return request.Marshal()
}

// authenticator names the user with the time of the KDC.
func (c *Client) authenticator(from *cache) (types.Authenticator, error) {
	auth, err := types.NewAuthenticator(from.owner.realm, from.owner.name)
	now := c.now(from).UTC()
	auth.CTime, auth.Cusec = now.Truncate(time.Second), now.Nanosecond()/1000
	return auth, err
}

// openReply decrypts the answer of a KDC and holds it against the request.
func openReply(reply []byte, owner principal, granting *credential, body messages.KDCReqBody) (*credential, error) {
	var answer messages.TGSRep
	if err := answer.Unmarshal(reply); err != nil {
		return nil, err
	}
	if err := answer.DecryptEncPart(granting.key); err != nil {
		return nil, err
	}
	part := answer.DecryptedEncPart
	cred := &credential{
		client: principal{answer.CName, answer.CRealm},
		server: principal{part.SName, part.SRealm},
		key:    part.Key,
		auth:   part.AuthTime,
		start:  part.StartTime,
		end:    part.EndTime,
		renew:  part.RenewTill,
		flags:  bitsValue(part.Flags),
		ticket: answer.Ticket,
	}
	inTicket := principal{answer.Ticket.SName, answer.Ticket.Realm}
	referral := cred.grantsFor() != "" && body.KDCOptions.At(15) == 1
	switch {
	case part.Nonce != body.Nonce:
		return nil, errors.New("the answer of the kdc is for another request")
	case !cred.client.equal(owner):
		return nil, fmt.Errorf("the kdc answered with a ticket of %s", cred.client)
	case !cred.server.equal(inTicket):
		return nil, fmt.Errorf("the kdc answered with a ticket for %s in the place of %s", inTicket, cred.server)
	case !cred.server.name.Equal(body.SName) && !referral:
		return nil, fmt.Errorf("the kdc answered with a ticket for %s", cred.server)
	case !slices.Contains(signingTypes, cred.key.KeyType):
		return nil, fmt.Errorf("the ticket for %s has a key of type %d, which is not supported", cred.server, cred.key.KeyType)
	}
	return cred, nil
}

// preferring puts some types before the others.
func preferring(first, all []int32) []int32 {
	rest := slices.DeleteFunc(slices.Clone(all), func(id int32) bool { return slices.Contains(first, id) })
	return append(slices.Clone(first), rest...)
}

// randomNumber fits the signed fields for a nonce.
func randomNumber() (int, error) {
	var b [4]byte
	_, err := rand.Read(b[:])
	return int(binary.BigEndian.Uint32(b[:]) >> 1), err
}

// newKey makes a random key of the type and the size of another. gokrb5 has the wrong size for the type with SHA-384.
func newKey(like types.EncryptionKey) (types.EncryptionKey, error) {
	key := types.EncryptionKey{KeyType: like.KeyType, KeyValue: make([]byte, len(like.KeyValue))}
	_, err := rand.Read(key.KeyValue)
	return key, err
}

func bits(value uint32) asn1.BitString {
	return asn1.BitString{Bytes: binary.BigEndian.AppendUint32(nil, value), BitLength: 32}
}

func bitsValue(b asn1.BitString) uint32 {
	var full [4]byte
	copy(full[:], b.Bytes)
	return binary.BigEndian.Uint32(full[:])
}
