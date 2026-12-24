// forward.go forwards a ticket to the service.

package gss

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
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

// The encrypted part of a KRB-CRED, RFC 4120, is the one of gokrb5 but for the realm of the service. gokrb5 writes that
// realm as another kind of string than the RFC has.
var (
	credInfo = retyped[messages.KrbCredInfo]("SRealm", func(f *reflect.StructField) {
		f.Tag = `asn1:"generalstring,optional,explicit,tag:8"`
	})
	credPart = retyped[messages.EncKrbCredPart]("TicketInfo", func(f *reflect.StructField) {
		f.Type = reflect.SliceOf(credInfo)
	})
)

// retyped is a struct type with one field changed.
func retyped[T any](name string, change func(*reflect.StructField)) reflect.Type {
	fields := reflect.VisibleFields(reflect.TypeFor[T]())
	change(&fields[slices.IndexFunc(fields, func(f reflect.StructField) bool { return f.Name == name })])
	return reflect.StructOf(fields)
}

func marshalCredPart(part messages.EncKrbCredPart) ([]byte, error) {
	from, to := reflect.ValueOf(part), reflect.New(credPart).Elem()
	for i := range from.NumField() {
		if from.Type().Field(i).Name != "TicketInfo" {
			to.Field(i).Set(from.Field(i))
		}
	}
	infos := to.FieldByName("TicketInfo")
	for _, info := range part.TicketInfo {
		infos.Set(reflect.Append(infos, reflect.ValueOf(info).Convert(credInfo)))
	}
	return asn1.Marshal(to.Interface())
}

func marshalFields(fields ...any) ([]byte, error) {
	var body []byte
	for tag, field := range fields {
		value, err := asn1.Marshal(field)
		if err != nil {
			return nil, err
		}
		tagged, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: tag, IsCompound: true, Bytes: value})
		if err != nil {
			return nil, err
		}
		body = append(body, tagged...)
	}
	return asn1.Marshal(asn1.RawValue{Tag: asn1.TagSequence, IsCompound: true, Bytes: body})
}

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
	part, err := marshalCredPart(messages.EncKrbCredPart{
		TicketInfo: []messages.KrbCredInfo{{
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
		Nouce:     nonce,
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
	message, err := marshalFields(iana.PVNO, msgtype.KRB_CRED, asn1.RawValue{FullBytes: tickets.Bytes}, sealed)
	if err != nil {
		return nil, err
	}
	return asn1tools.AddASNAppTag(message, asnAppTag.KRBCred), nil
}
