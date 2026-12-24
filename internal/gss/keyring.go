// keyring.go holds keyctl.

package gss

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
)

// keyctl is the part of the kernel's key service that reads a cache. An error means that the key is not there.
type keyctl interface {
	// anchor gives the keyring that a name of a KEYRING cache starts from.
	anchor(name string, uid int) (int, error)
	// search finds a key by its type and its description.
	search(ring int, kind, name string) (int, error)
	// read gives the content of a key. A keyring holds the numbers of its keys.
	read(key int) ([]byte, error)
	// describe gives the type and the description of a key.
	describe(key int) (kind, name string, err error)
}

// The names that MIT Kerberos gives to its keys.
const (
	ringPrincipal = "__krb5_princ__"
	ringOffsets   = "__krb5_time_offsets__"
	ringPrimary   = "krb_ccache:primary"
)

// keyringCaches reads the caches in the keyrings of the kernel.
func keyringCaches(keys keyctl, uid int, name string) ([]*cache, error) {
	type answer struct {
		found []*cache
		err   error
	}
	done := make(chan answer)
	go func() {
		// The links to the keys belong to the thread. It ends with this goroutine, because nothing unlocks it.
		runtime.LockOSThread()
		found, err := readKeyrings(keys, uid, name)
		done <- answer{found, err}
	}()
	a := <-done
	return a.found, a.err
}

func readKeyrings(keys keyctl, uid int, name string) ([]*cache, error) {
	anchor, rest, ok := strings.Cut(name, ":")
	if !ok {
		anchor, rest = "legacy", name
	}
	collection, one, single := strings.Cut(rest, ":")
	ring, err := collectionRing(keys, uid, anchor, collection)
	if err != nil {
		return nil, fmt.Errorf("%w: KEYRING:%s: %w", ErrNoTickets, name, err)
	}
	if !single {
		one = primaryName(keys, ring, collection)
	}
	var found []*cache
	seen := 0
	if id, err := keys.search(ring, "keyring", one); err == nil {
		c, err := keyringCache(keys, id, "KEYRING:"+anchor+":"+collection+":"+one)
		if err != nil {
			return nil, err
		}
		found, seen = append(found, c), id
	}
	if single {
		return found, nil
	}
	content, err := keys.read(ring)
	if err != nil {
		return nil, fmt.Errorf("KEYRING:%s: %w", name, err)
	}
	for _, id := range keyNumbers(content) {
		kind, title, err := keys.describe(id)
		if err != nil || kind != "keyring" || id == seen {
			continue
		}
		c, err := keyringCache(keys, id, "KEYRING:"+anchor+":"+collection+":"+title)
		if err != nil {
			return nil, err
		}
		found = append(found, c)
	}
	return found, nil
}

// collectionRing finds the keyring that holds the caches of a collection.
func collectionRing(keys keyctl, uid int, anchor, collection string) (int, error) {
	title := "_krb_" + collection
	if anchor == "persistent" {
		title = "_krb"
		if collection != "" {
			named, err := strconv.Atoi(collection)
			if err != nil {
				return 0, fmt.Errorf("%q is no user id", collection)
			}
			uid = named
		}
	}
	from, err := keys.anchor(anchor, uid)
	if err != nil {
		return 0, err
	}
	return keys.search(from, "keyring", title)
}

// primaryName is the name of the primary cache of a collection.
func primaryName(keys keyctl, ring int, collection string) string {
	if id, err := keys.search(ring, "user", ringPrimary); err == nil {
		content, err := keys.read(id)
		if err == nil && len(content) >= 8 && binary.BigEndian.Uint32(content) == 1 {
			r := reader{data: content[4:]}
			if name := r.data32(); r.err == nil {
				return string(name)
			}
		}
	}
	if collection == "" {
		return "tkt"
	}
	return collection
}

// keyringCache reads one cache, which is a keyring with a key for each ticket.
func keyringCache(keys keyctl, ring int, name string) (*cache, error) {
	c := &cache{name: name}
	content, err := keys.read(ring)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	for _, id := range keyNumbers(content) {
		kind, title, err := keys.describe(id)
		if err != nil || kind == "keyring" {
			continue
		}
		data, err := keys.read(id)
		if err != nil {
			// The key left the keyring after the list was read.
			continue
		}
		var cred *credential
		switch title {
		case ringPrincipal:
			c.owner, err = parsePrincipal(data)
		case ringOffsets:
			r := reader{data: data}
			c.offset, err = r.offset(), r.err
		default:
			cred, err = parseCredential(data)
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

// keyNumbers splits the content of a keyring into the numbers of its keys.
func keyNumbers(content []byte) []int {
	var ids []int
	for ; len(content) >= 4; content = content[4:] {
		ids = append(ids, int(int32(binary.NativeEndian.Uint32(content))))
	}
	return ids
}

// errAnchor means that a KEYRING name starts with a word that names no keyring.
var errAnchor = errors.New("the name starts from no known keyring")
