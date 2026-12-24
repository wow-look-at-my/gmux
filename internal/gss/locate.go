// locate.go holds caches.

package gss

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// caches reads the credential caches that a name stands for, the primary one first.
func (m machine) caches(conf config, name string) ([]*cache, error) {
	kind, rest, ok := strings.Cut(name, ":")
	if !ok || strings.HasPrefix(name, "/") {
		kind, rest = "FILE", name
	}
	switch kind {
	case "FILE", "WRFILE":
		return fileCache(rest)
	case "DIR":
		return dirCaches(rest)
	case "KCM":
		return kcmCaches(conf, rest)
	case "KEYRING":
		return keyringCaches(m.keys, m.uid, rest)
	case "API":
		return nil, fmt.Errorf("%w: %s is in the credential store of macOS, which only Apple's Kerberos can open. "+
			"Get a ticket in a file with: kinit -c FILE:/tmp/krb5cc_%d", ErrUnsupportedCache, name, m.uid)
	}
	return nil, fmt.Errorf("%w: %s", ErrUnsupportedCache, name)
}

func fileCache(path string) ([]*cache, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s does not exist", ErrNoTickets, path)
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: %s is empty", ErrNoTickets, path)
	}
	c, err := parseCache("FILE:"+path, data)
	if err != nil {
		return nil, err
	}
	return []*cache{c}, nil
}

// dirCaches reads a DIR collection. A second colon names one file of it.
func dirCaches(rest string) ([]*cache, error) {
	if path, one := strings.CutPrefix(rest, ":"); one {
		return fileCache(path)
	}
	primary := "tkt"
	if line, err := os.ReadFile(filepath.Join(rest, "primary")); err == nil {
		primary = strings.TrimSpace(string(line))
	}
	if !strings.HasPrefix(primary, "tkt") || strings.ContainsAny(primary, `/\`) {
		return nil, fmt.Errorf("%s names no cache file", filepath.Join(rest, "primary"))
	}
	entries, err := os.ReadDir(rest)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s does not exist", ErrNoTickets, rest)
	}
	if err != nil {
		return nil, err
	}
	names := []string{primary}
	for _, entry := range entries {
		if name := entry.Name(); strings.HasPrefix(name, "tkt") && name != primary {
			names = append(names, name)
		}
	}
	var found []*cache
	for _, name := range names {
		one, err := fileCache(filepath.Join(rest, name))
		if errors.Is(err, ErrNoTickets) {
			continue
		}
		if err != nil {
			return nil, err
		}
		found = append(found, one...)
	}
	return found, nil
}

// usable keeps the caches with a ticket that is still good, and those of one principal when a name is given.
func usable(all []*cache, name, realm string, now time.Time) ([]*cache, error) {
	var kept []*cache
	reason := errors.New("the credential cache is empty")
	for _, c := range all {
		switch {
		case !c.owner.is(name, realm):
			reason = fmt.Errorf("no tickets of %s", name)
		case c.find(now.Add(c.offset), func(*credential) bool { return true }) != nil:
			kept = append(kept, c)
		case len(c.creds) > 0 && !c.expiry().After(now.Add(c.offset)):
			reason = fmt.Errorf("the tickets of %s ended at %s", c.owner, c.expiry().Local().Format(time.DateTime))
		case len(c.creds) > 0:
			reason = fmt.Errorf("the tickets of %s have an encryption type that is not supported", c.owner)
		}
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("%w: %w", ErrNoTickets, reason)
	}
	return kept, nil
}

// is compares with a name as a user writes it. A name with no realm has the given one, and any realm without that.
func (p principal) is(name, realm string) bool {
	if name == "" {
		return true
	}
	plain := p.name.PrincipalNameString()
	if strings.Contains(name, "@") {
		return name == plain+"@"+p.realm
	}
	return name == plain && (realm == "" || realm == p.realm)
}
