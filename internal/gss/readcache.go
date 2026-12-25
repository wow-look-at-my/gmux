// readcache.go has gokrb5 read the tickets of a credential cache.

package gss

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jcmturner/gokrb5/v8/credentials"
)

// errShort means that the data of a cache ends inside a field.
var errShort = errors.New("the credential cache is cut short")

// readCache reads a cache. gokrb5 panics where the data ends inside a field. What came before that is in read.
func readCache(data []byte) (read credentials.CCache, err error) {
	defer func() {
		if recover() != nil {
			err = errShort
		}
	}()
	// With room behind the data, gokrb5 reads on into it.
	err = read.Unmarshal(slices.Clip(data))
	return read, err
}

// parseCache reads the format of a FILE cache.
func parseCache(name string, data []byte) (*cache, error) {
	read, err := readCache(data)
	owner := principal{read.DefaultPrincipal.PrincipalName, read.DefaultPrincipal.Realm}
	// Another program can add the last entry now. The entries before it count.
	if err != nil && (!errors.Is(err, errShort) || owner.realm == "") {
		return nil, fmt.Errorf("%s is no credential cache: %w", name, err)
	}
	c := &cache{name: name, owner: owner, offset: headerOffset(data)}
	for _, entry := range read.Credentials {
		cred, err := credentialOf(entry)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if cred != nil {
			c.creds = append(c.creds, cred)
		}
	}
	return c, nil
}

// credentialOf is the ticket of an entry. It is nil for an entry that holds something else.
func credentialOf(entry *credentials.Credential) (*credential, error) {
	c := &credential{
		client: principal{entry.Client.PrincipalName, entry.Client.Realm},
		server: principal{entry.Server.PrincipalName, entry.Server.Realm},
		key:    entry.Key,
		auth:   seconds(entry.AuthTime),
		start:  seconds(entry.StartTime),
		end:    seconds(entry.EndTime),
		renew:  seconds(entry.RenewTill),
		flags:  bitsValue(entry.TicketFlags),
	}
	if entry.IsSKey || strings.HasPrefix(c.server.realm, "X-CACHECONF:") {
		return nil, nil
	}
	if err := c.ticket.Unmarshal(entry.Ticket); err != nil {
		return nil, fmt.Errorf("the ticket for %s: %w", c.server, err)
	}
	return c, nil
}

// seconds is a time of a cache. A cache counts seconds with no sign, and zero is no time.
func seconds(t time.Time) time.Time {
	count := uint32(t.Unix())
	if count == 0 {
		return time.Time{}
	}
	return time.Unix(int64(count), 0).UTC()
}

// kdcOffset is the header field with the clock difference to the KDC.
const kdcOffset = 1

// headerOffset is the clock difference to the KDC in a version 4 cache. gokrb5 has no way to ask for it.
func headerOffset(data []byte) time.Duration {
	if len(data) < 8 || data[1] != 4 || binary.BigEndian.Uint16(data[4:]) != kdcOffset {
		return 0
	}
	offset, _ := clockOffset(data[8:])
	return offset
}

// clockOffset reads a count of seconds and one of microseconds.
func clockOffset(data []byte) (time.Duration, error) {
	if len(data) < 8 {
		return 0, errShort
	}
	count, micros := int32(binary.BigEndian.Uint32(data)), int32(binary.BigEndian.Uint32(data[4:]))
	return time.Duration(count)*time.Second + time.Duration(micros)*time.Microsecond, nil
}

// KCM and the kernel keep the owner and each entry apart.
var (
	cacheStart = []byte{5, 4, 0, 0}
	nobody     = make([]byte, 12)
)

// parsePrincipal reads a principal alone.
func parsePrincipal(data []byte) (principal, error) {
	read, err := readCache(slices.Concat(cacheStart, data))
	return principal{read.DefaultPrincipal.PrincipalName, read.DefaultPrincipal.Realm}, err
}

// parseCredential reads one entry alone.
func parseCredential(data []byte) (*credential, error) {
	read, err := readCache(slices.Concat(cacheStart, nobody, data))
	if err != nil {
		return nil, err
	}
	if len(read.Credentials) == 0 {
		return nil, errShort
	}
	return credentialOf(read.Credentials[0])
}
