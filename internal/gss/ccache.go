// ccache.go holds principal.

package gss

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
)

// principal is a name in a realm.
type principal struct {
	name  types.PrincipalName
	realm string
}

func (p principal) String() string { return p.name.PrincipalNameString() + "@" + p.realm }

func (p principal) equal(q principal) bool { return p.realm == q.realm && p.name.Equal(q.name) }

// credential is a ticket with its session key.
type credential struct {
	client, server          principal
	key                     types.EncryptionKey
	auth, start, end, renew time.Time
	flags                   uint32
	ticket                  messages.Ticket
}

// valid tells whether the ticket can be used now, with a key this package signs with.
func (c *credential) valid(now time.Time) bool {
	return c.end.After(now) && slices.Contains(signingTypes, c.key.KeyType)
}

// grantsFor is the realm that a ticket-granting ticket is for, and empty for another ticket.
func (c *credential) grantsFor() string {
	if name := c.server.name.NameString; len(name) == 2 && name[0] == "krbtgt" {
		return name[1]
	}
	return ""
}

// cache is the content of one credential cache.
type cache struct {
	name   string
	owner  principal
	offset time.Duration
	creds  []*credential
}

// find gives the first valid ticket that the test takes.
func (c *cache) find(now time.Time, test func(*credential) bool) *credential {
	for _, cred := range c.creds {
		if cred.valid(now) && test(cred) {
			return cred
		}
	}
	return nil
}

// expiry is the end of the ticket that lasts longest.
func (c *cache) expiry() time.Time {
	var last time.Time
	for _, cred := range c.creds {
		if cred.end.After(last) {
			last = cred.end
		}
	}
	return last
}

// errShort means that the data of a cache ends inside a field.
var errShort = errors.New("the credential cache is cut short")

// reader takes the fields of a cache. After an error it gives zero values.
type reader struct {
	data    []byte
	version byte
	err     error
}

func (r *reader) bytes(n uint32) []byte {
	if r.err != nil || uint64(n) > uint64(len(r.data)) {
		r.err = errShort
		return nil
	}
	taken := r.data[:n:n]
	r.data = r.data[n:]
	return taken
}

func (r *reader) uint8() uint8 {
	if b := r.bytes(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *reader) uint16() uint16 {
	if b := r.bytes(2); b != nil {
		return binary.BigEndian.Uint16(b)
	}
	return 0
}

func (r *reader) uint32() uint32 {
	if b := r.bytes(4); b != nil {
		return binary.BigEndian.Uint32(b)
	}
	return 0
}

func (r *reader) time() time.Time {
	seconds := r.uint32()
	if seconds == 0 {
		return time.Time{}
	}
	return time.Unix(int64(seconds), 0).UTC()
}

func (r *reader) data32() []byte { return r.bytes(r.uint32()) }

func (r *reader) principal() principal {
	var p principal
	p.name.NameType = int32(r.uint32())
	parts := r.uint32()
	p.realm = string(r.data32())
	for ; parts > 0 && r.err == nil; parts-- {
		p.name.NameString = append(p.name.NameString, string(r.data32()))
	}
	return p
}

// skipList passes over the addresses or the authorization data.
func (r *reader) skipList() {
	for count := r.uint32(); count > 0 && r.err == nil; count-- {
		r.uint16()
		r.data32()
	}
}

// credential reads one entry. It is nil for an entry that holds no ticket.
func (r *reader) credential() (*credential, error) {
	c := &credential{client: r.principal(), server: r.principal()}
	c.key.KeyType = int32(int16(r.uint16()))
	if r.version == 3 {
		r.uint16()
	}
	c.key.KeyValue = r.data32()
	c.auth, c.start, c.end, c.renew = r.time(), r.time(), r.time(), r.time()
	userToUser := r.uint8() != 0
	c.flags = r.uint32()
	r.skipList()
	r.skipList()
	ticket := r.data32()
	r.data32()
	if r.err != nil {
		return nil, r.err
	}
	if userToUser || strings.HasPrefix(c.server.realm, "X-CACHECONF:") {
		return nil, nil
	}
	if err := c.ticket.Unmarshal(ticket); err != nil {
		return nil, fmt.Errorf("the ticket for %s: %w", c.server, err)
	}
	return c, nil
}

// kdcOffset is the header field with the clock difference to the KDC.
const kdcOffset = 1

// header reads the tagged fields at the start of version 4.
func (r *reader) header() time.Duration {
	fields := reader{data: r.bytes(uint32(r.uint16()))}
	var offset time.Duration
	for len(fields.data) > 0 && fields.err == nil {
		tag := fields.uint16()
		field := reader{data: fields.bytes(uint32(fields.uint16()))}
		if tag == kdcOffset {
			offset = field.offset()
		}
	}
	return offset
}

// offset reads a count of seconds and one of microseconds.
func (r *reader) offset() time.Duration {
	seconds, micros := int32(r.uint32()), int32(r.uint32())
	return time.Duration(seconds)*time.Second + time.Duration(micros)*time.Microsecond
}

// parseCache reads the format of a FILE cache.
func parseCache(name string, data []byte) (*cache, error) {
	r := reader{data: data}
	c := &cache{name: name}
	if magic := r.uint8(); magic != 5 {
		return nil, fmt.Errorf("%s is no credential cache", name)
	}
	switch r.version = r.uint8(); r.version {
	case 3:
	case 4:
		c.offset = r.header()
	default:
		return nil, fmt.Errorf("%s is a credential cache of version %d, and only 3 and 4 are read", name, r.version)
	}
	c.owner = r.principal()
	if r.err != nil {
		return nil, fmt.Errorf("%s: %w", name, r.err)
	}
	for len(r.data) > 0 {
		cred, err := r.credential()
		if errors.Is(err, errShort) {
			// Another program is adding this entry now.
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if cred != nil {
			c.creds = append(c.creds, cred)
		}
	}
	return c, nil
}

// parsePrincipal reads a principal alone, as KCM and the kernel keep it.
func parsePrincipal(data []byte) (principal, error) {
	r := reader{data: data, version: 4}
	p := r.principal()
	return p, r.err
}

// parseCredential reads one entry alone, as KCM and the kernel keep it.
func parseCredential(data []byte) (*credential, error) {
	r := reader{data: data, version: 4}
	return r.credential()
}
