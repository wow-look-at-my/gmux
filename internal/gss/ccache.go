// ccache.go holds principal.

package gss

import (
	"slices"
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
