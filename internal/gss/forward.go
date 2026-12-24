// forward.go holds credMessage.

package gss

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jcmturner/gofork/encoding/asn1"
	"github.com/jcmturner/gokrb5/v8/asn1tools"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/iana"
	"github.com/jcmturner/gokrb5/v8/iana/asnAppTag"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/iana/msgtype"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
)

// The KRB-CRED of RFC 4120. gokrb5 reads this message and cannot write it.
type (
	credMessage struct {
		PVNO    int                 `asn1:"explicit,tag:0"`
		MsgType int                 `asn1:"explicit,tag:1"`
		Tickets asn1.RawValue       `asn1:"explicit,tag:2"`
		EncPart types.EncryptedData `asn1:"explicit,tag:3"`
	}
	credPart struct {
		TicketInfo []credInfo `asn1:"explicit,tag:0"`
		Nonce      int        `asn1:"optional,explicit,tag:1"`
		Timestamp  time.Time  `asn1:"generalized,optional,explicit,tag:2"`
		Usec       int        `asn1:"optional,explicit,tag:3"`
	}
	credInfo struct {
		Key       types.EncryptionKey `asn1:"explicit,tag:0"`
		PRealm    string              `asn1:"generalstring,optional,explicit,tag:1"`
		PName     types.PrincipalName `asn1:"optional,explicit,tag:2"`
		Flags     asn1.BitString      `asn1:"optional,explicit,tag:3"`
		AuthTime  time.Time           `asn1:"generalized,optional,explicit,tag:4"`
		StartTime time.Time           `asn1:"generalized,optional,explicit,tag:5"`
		EndTime   time.Time           `asn1:"generalized,optional,explicit,tag:6"`
		RenewTill time.Time           `asn1:"generalized,optional,explicit,tag:7"`
		SRealm    string              `asn1:"generalstring,optional,explicit,tag:8"`
		SName     types.PrincipalName `asn1:"optional,explicit,tag:9"`
	}
)

// forwardMessage gets a forwarded ticket-granting ticket and seals it for the service that the other ticket is for.
func (c *Client) forwardMessage(ctx context.Context, from *cache, service *credential) ([]byte, error) {
	home := from.owner.realm
	granting := from.find(c.now(from), func(cred *credential) bool { return cred.grantsFor() == home })
	if granting == nil {
		return nil, fmt.Errorf("%s has no ticket-granting ticket of %s", from.name, from.owner)
	}
	if granting.flags&forwardable == 0 {
		return nil, errors.New("the ticket-granting ticket is not forwardable: get one with kinit -f")
	}
	// The service has the type of its session key, so the forwarded ticket gets a key of that type.
	ticket, err := c.ask(ctx, from, granting, grantingService(home), forwarded|forwardable, service.key.KeyType)
	if err != nil {
		return nil, err
	}
	message, err := sealTicket(ticket, service.key, c.now(from))
	if err == nil && len(message) > math.MaxUint16 {
		return nil, fmt.Errorf("the forwarded ticket has %d bytes, and a context holds fewer", len(message))
	}
	return message, err
}

// sealTicket writes the KRB-CRED with one ticket and its key.
func sealTicket(ticket *credential, key types.EncryptionKey, now time.Time) ([]byte, error) {
	nonce, err := randomNumber()
	if err != nil {
		return nil, err
	}
	part, err := asn1.Marshal(credPart{
		TicketInfo: []credInfo{{
			Key:       ticket.key,
			PRealm:    ticket.client.realm,
			PName:     ticket.client.name,
			Flags:     bits(ticket.flags),
			AuthTime:  ticket.auth,
			StartTime: ticket.start,
			EndTime:   ticket.end,
			RenewTill: ticket.renew,
			SRealm:    ticket.server.realm,
			SName:     ticket.server.name,
		}},
		Nonce:     nonce,
		Timestamp: now.UTC().Truncate(time.Second),
		Usec:      now.Nanosecond() / 1000,
	})
	if err != nil {
		return nil, err
	}
	part = asn1tools.AddASNAppTag(part, asnAppTag.EncKrbCredPart)
	sealed, err := crypto.GetEncryptedData(part, key, keyusage.KRB_CRED_ENCPART, 0)
	if err != nil {
		return nil, err
	}
	tickets, err := messages.MarshalTicketSequence([]messages.Ticket{ticket.ticket})
	if err != nil {
		return nil, err
	}
	tickets.Tag = 2
	message, err := asn1.Marshal(credMessage{
		PVNO:    iana.PVNO,
		MsgType: msgtype.KRB_CRED,
		Tickets: tickets,
		EncPart: sealed,
	})
	if err != nil {
		return nil, err
	}
	return asn1tools.AddASNAppTag(message, asnAppTag.KRBCred), nil
}
