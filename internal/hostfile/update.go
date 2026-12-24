// update.go takes the keys a host says it has into the user's files (clientloop.c, UpdateHostKeys).

package hostfile

import (
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

// match says which names of a host a line has.
type match int

const (
	byName match = 1 << iota
	byAddress
)

func (l line) match(host, address string) match {
	var m match
	if l.names(host) {
		m |= byName
	}
	if l.names(address) {
		m |= byAddress
	}
	return m
}

// Update is a change of the keys the files have for a host.
type Update struct {
	// New are the keys the files do not have. The host proves that they are its own before Apply.
	New []ssh.PublicKey
	// Old are the keys of the files that the host no longer has.
	Old []ssh.PublicKey

	files         []string
	host, address string
	keys          []ssh.PublicKey
}

// complex reports whether somebody wrote the hosts of a line by hand. ssh leaves such a line alone. It writes one name,
// or the name of the host and its address.
func (l line) complex(host string) bool {
	if strings.HasPrefix(l.hosts, "|") {
		return false
	}
	name, address, two := strings.Cut(l.hosts, ",")
	return strings.ContainsAny(l.hosts, "*?") || two && (!strings.EqualFold(name, host) || isAddress(name) || !isAddress(address))
}

// isAddress reports whether a name of a file is an address, with or without a port.
func isAddress(name string) bool {
	if inner, ok := strings.CutPrefix(name, "["); ok {
		name, _, ok = strings.Cut(inner, "]")
		if !ok {
			return false
		}
	}
	_, err := netip.ParseAddr(name)
	return err == nil
}

// Plan compares the keys a host says it has with the user's files. It is nil when there is nothing to change. It is nil
// too when ssh leaves the files alone: for a line written by hand. Otherwise, it is for an old key that another host
// still has. address is empty where addresses are not kept.
func Plan(files []string, host, address string, keys []ssh.PublicKey) *Update {
	u := &Update{files: files, host: host, address: address, keys: keys}
	matched := make([]match, len(keys))
	var strangers []line
	find := func(key ssh.PublicKey) int {
		for i, one := range keys {
			if Same(one, key) {
				return i
			}
		}
		return -1
	}
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		for _, l := range lines(string(text)) {
			if !l.ok {
				continue
			}
			at, m := find(l.key), l.match(host, address)
			switch {
			case m == 0:
				strangers = append(strangers, l)
				continue
			case l.marker != Plain || l.complex(host):
				return nil
			case address != "" && strings.Contains(l.hosts, ",") && m != byName|byAddress:
				return nil
			case at >= 0:
				matched[at] |= m
			default:
				u.Old = append(u.Old, l.key)
			}
		}
	}
	for i, key := range keys {
		if matched[i] == 0 {
			u.New = append(u.New, key)
		}
	}
	for _, l := range strangers {
		for _, old := range u.Old {
			if Same(l.key, old) {
				return nil
			}
		}
	}
	if len(u.New) == 0 && len(u.Old) == 0 {
		return nil
	}
	return u
}

// Drop takes a key out of the change. The host did not prove that it has the key.
func (u *Update) Drop(key ssh.PublicKey) {
	keep := u.keys[:0:0]
	for _, one := range u.keys {
		if !Same(one, key) {
			keep = append(keep, one)
		}
	}
	u.keys = keep
}

// Apply writes the change. The new keys go to the first file, and the ones go
// from all of them. A file that is a link stays as it is, as in ssh. The other files keep their keys unless the first one
// has the new ones: a host must not lose its keys in all of them.
func (u *Update) Apply(hashed bool) error {
	changing.Lock()
	defer changing.Unlock()
	var failures []error
	for i, file := range u.files {
		keys := u.keys
		if i > 0 {
			keys = nil
		}
		written, err := u.apply(file, keys, hashed)
		if err != nil {
			failures = append(failures, err)
		}
		if i == 0 && !written {
			break
		}
	}
	return errors.Join(failures...)
}

// apply changes one file. written is false for a file that this leaves out.
func (u *Update) apply(file string, keys []ssh.PublicKey, hashed bool) (written bool, err error) {
	info, err := os.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	if changed, out := u.rewrite(string(text), keys, hashed); changed {
		err = replace(file, out)
	}
	return err == nil, err
}

func (u *Update) rewrite(text string, keys []ssh.PublicKey, hashed bool) (changed bool, out string) {
	have := make([]match, len(keys))
	var b strings.Builder
next:
	for _, l := range lines(text) {
		if m := l.match(u.host, u.address); l.ok && l.marker == Plain && m != 0 {
			for i, key := range keys {
				if Same(key, l.key) {
					have[i] |= m
					b.WriteString(l.text + "\n")
					continue next
				}
			}
			changed = true
			continue
		}
		b.WriteString(l.text + "\n")
	}
	for i, key := range keys {
		switch {
		case have[i] == 0:
			b.WriteString(format(u.host, u.address, key, hashed))
		case have[i] == byAddress:
			b.WriteString(format(u.host, "", key, hashed))
		case have[i] == byName && u.address != "":
			b.WriteString(format(u.address, "", key, hashed))
		default:
			continue
		}
		changed = true
	}
	return changed, b.String()
}

// replace puts a text in place of a file whole, and keeps the last one beside it.
func replace(file, text string) error {
	next, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+".")
	if err != nil {
		return err
	}
	_, err = next.WriteString(text)
	if err = errors.Join(err, next.Close()); err != nil {
		os.Remove(next.Name())
		return err
	}
	_ = os.Remove(file + ".old")
	if err = errors.Join(os.Link(file, file+".old"), os.Rename(next.Name(), file)); err != nil {
		os.Remove(next.Name())
	}
	return err
}
