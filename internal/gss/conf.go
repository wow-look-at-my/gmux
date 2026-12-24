// conf.go holds resolver.

package gss

import (
	"context"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
)

// resolver is the part of net.Resolver that Kerberos needs.
type resolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupAddr(ctx context.Context, addr string) ([]string, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error)
}

// machine is what this package reads of the machine around it.
type machine struct {
	getenv   func(string) string
	resolver resolver
	darwin   bool
	uid      int
	userName string
	home     string
	temp     string
	keys     keyctl
	// library opens the Kerberos library of the machine, and is nil where there is none to look for.
	library func() library
}

func thisMachine() machine {
	m := machine{
		getenv:   os.Getenv,
		resolver: net.DefaultResolver,
		darwin:   onDarwin(),
		uid:      os.Getuid(),
		temp:     "/tmp",
		keys:     kernelKeys{},
		library:  openLibrary,
	}
	m.home, _ = os.UserHomeDir()
	if who, err := user.Current(); err == nil {
		m.userName = who.Username
	}
	return m
}

// configPaths lists the krb5.conf files, the one that wins first.
func (m machine) configPaths() []string {
	if set := m.getenv("KRB5_CONFIG"); set != "" {
		return filepath.SplitList(set)
	}
	if m.darwin {
		return []string{
			filepath.Join(m.home, "Library/Preferences/edu.mit.Kerberos"),
			"/Library/Preferences/edu.mit.Kerberos",
			"/etc/krb5.conf",
		}
	}
	return []string{"/etc/krb5.conf"}
}

// cacheName is the name of the credential cache of the user. The bool is false when nothing sets one.
func (m machine) cacheName(conf config) (string, bool) {
	if set := m.getenv("KRB5CCNAME"); set != "" {
		return set, true
	}
	if set, ok := conf.root.first("libdefaults", "default_ccache_name"); ok {
		return m.expand(set), true
	}
	return "FILE:/tmp/krb5cc_" + strconv.Itoa(m.uid), false
}

// expand fills the %{} words of default_ccache_name.
func (m machine) expand(name string) string {
	uid := strconv.Itoa(m.uid)
	temp := m.temp
	if set := m.getenv("TMPDIR"); set != "" {
		temp = set
	}
	return strings.NewReplacer("%{uid}", uid, "%{euid}", uid, "%{USERID}", uid,
		"%{username}", m.userName, "%{TEMP}", temp, "%{null}", "").Replace(name)
}

// config answers from the krb5.conf files.
type config struct {
	root *node
}

// flag reads a boolean of libdefaults.
func (c config) flag(name string, unset bool) bool {
	switch value, _ := c.root.first("libdefaults", name); strings.ToLower(value) {
	case "y", "yes", "true", "t", "1", "on":
		return true
	case "n", "no", "false", "nil", "0", "off":
		return false
	}
	return unset
}

// udpLimit is the size from which a request goes over tcp first.
func (c config) udpLimit() int {
	value, _ := c.root.first("libdefaults", "udp_preference_limit")
	if limit, err := strconv.Atoi(value); err == nil && limit >= 0 {
		return min(limit, 32700)
	}
	return 1465
}

func (c config) defaultRealm() string {
	realm, _ := c.root.first("libdefaults", "default_realm")
	return realm
}

// hostRealm is the realm that domain_realm gives to a host or to a domain around it.
func (c config) hostRealm(host string) string {
	for name := host; name != ""; {
		if realm, ok := c.root.first("domain_realm", name); ok {
			return realm
		}
		if name[0] == '.' {
			name = name[1:]
			continue
		}
		dot := strings.IndexByte(name, '.')
		if dot < 0 {
			break
		}
		name = name[dot:]
	}
	return ""
}

// signingTypes are the encryption types whose session keys this package can sign with, the preferred one first.
var signingTypes = []int32{
	etypeID.AES256_CTS_HMAC_SHA1_96,
	etypeID.AES128_CTS_HMAC_SHA1_96,
	etypeID.AES256_CTS_HMAC_SHA384_192,
	etypeID.AES128_CTS_HMAC_SHA256_128,
	etypeID.RC4_HMAC,
}

// encryptionTypes are the types that a request asks for, as krb5.conf limits and orders them.
func (c config) encryptionTypes() []int32 {
	allowed := signingTypes
	for _, name := range []string{"permitted_enctypes", "default_tgs_enctypes"} {
		list, ok := c.root.first("libdefaults", name)
		if !ok {
			continue
		}
		wanted := typeList(list)
		wanted = slices.DeleteFunc(wanted, func(id int32) bool { return !slices.Contains(allowed, id) })
		if len(wanted) > 0 {
			allowed = wanted
		}
	}
	return allowed
}

// typeList reads a list of encryption types. DEFAULT is all of them, and a minus sign takes a type away.
func typeList(list string) []int32 {
	var ids []int32
	for _, word := range strings.FieldsFunc(strings.ToLower(list), func(r rune) bool { return r == ' ' || r == ',' || r == '\t' }) {
		name := strings.TrimLeft(word, "+-")
		family := typeFamily(name)
		ids = slices.DeleteFunc(ids, func(id int32) bool { return slices.Contains(family, id) })
		if word[0] != '-' {
			ids = append(ids, family...)
		}
	}
	return ids
}

func typeFamily(name string) []int32 {
	switch name {
	case "default":
		return slices.Clone(signingTypes)
	case "aes":
		return slices.Clone(signingTypes[:4])
	case "rc4":
		return []int32{etypeID.RC4_HMAC}
	}
	if id := etypeID.EtypeSupported(name); id != 0 {
		return []int32{id}
	}
	return nil
}
