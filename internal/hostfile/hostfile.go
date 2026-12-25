// Package hostfile reads and changes known_hosts files as OpenSSH does (hostfile.c).
package hostfile

import (
	"net"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Marker is the word with an at sign ahead of a line.
type Marker int

const (
	Plain Marker = iota
	// Authority is a key that signs the certificates of hosts.
	Authority
	// Revoked is a key no host may show.
	Revoked
)

// Entry is a line that names the host that was asked for.
type Entry struct {
	Marker Marker
	Key    ssh.PublicKey
	File   string
	Line   int
}

// line is one line of a file.
type line struct {
	text   string
	marker Marker
	hosts  string
	key    ssh.PublicKey
	number int
	// ok is false for a comment and for a line ssh cannot read.
	ok bool
}

func parse(text string, number int) line {
	l := line{text: text, number: number}
	marker, hosts, key, _, _, err := ssh.ParseKnownHosts([]byte(text))
	if err != nil {
		return l
	}
	switch marker {
	case "":
	case "cert-authority":
		l.marker = Authority
	case "revoked":
		l.marker = Revoked
	default:
		return l
	}
	l.hosts, l.key, l.ok = strings.Join(hosts, ","), key, true
	return l
}

func lines(text string) []line {
	var out []line
	for i, one := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		out = append(out, parse(strings.TrimSuffix(one, "\r"), i+1))
	}
	return out
}

// names reports whether the line names a host. The name can be hashed.
func (l line) names(host string) bool {
	if host == "" {
		return false
	}
	if !strings.HasPrefix(l.hosts, "|") {
		return sshconf.MatchName(strings.ToLower(host), l.hosts)
	}
	return knownhosts.IsHashOf(l.hosts, host)
}

// Read gives the entries of a text that name a host. file is what the text came from.
func Read(text, file, host string) []Entry {
	var out []Entry
	for _, l := range lines(text) {
		if l.ok && l.names(host) {
			out = append(out, Entry{Marker: l.marker, Key: l.key, File: file, Line: l.number})
		}
	}
	return out
}

// Load gives the entries of files that name a host. A file that is not there names none.
func Load(files []string, host string) []Entry {
	var out []Entry
	for _, file := range files {
		if text, err := os.ReadFile(file); err == nil {
			out = append(out, Read(string(text), file, host)...)
		}
	}
	return out
}

// Name is how a file writes a host with its port. Zero is the usual port.
func Name(host string, port int) string {
	if port == 0 {
		return host
	}
	return knownhosts.Normalize(net.JoinHostPort(host, strconv.Itoa(port)))
}

// Status is how a key stands to the entries of a host.
type Status int

const (
	New Status = iota
	Known
	Changed
	Dead
)

// Same reports whether keys are one.
func Same(a, b ssh.PublicKey) bool { return string(a.Marshal()) == string(b.Marshal()) }

// Check says how a key stands to the entries, and which entry says so. The key of a certificate stands for its
// authority.
func Check(entries []Entry, key ssh.PublicKey) (Status, *Entry) {
	want, shown := Plain, key
	cert, signed := key.(*ssh.Certificate)
	if signed {
		want, shown = Authority, cert.SignatureKey
	}
	status, found := New, (*Entry)(nil)
	for i, entry := range entries {
		if entry.Marker == Revoked && (Same(entry.Key, shown) || signed && Same(entry.Key, cert.Key)) {
			return Dead, &entries[i]
		}
		if entry.Marker != want || status == Known {
			continue
		}
		if Same(entry.Key, shown) {
			status, found = Known, &entries[i]
		} else if !signed {
			status, found = Changed, &entries[i]
		}
	}
	return status, found
}

// format is a line for a host and, when it is known, its address. A hash has a line of its own.
func format(host, address string, key ssh.PublicKey, hashed bool) string {
	names := []string{strings.ToLower(host)}
	if address != "" {
		names = append(names, strings.ToLower(address))
	}
	if !hashed {
		return knownhosts.Line(names, key) + "\n"
	}
	out := ""
	for _, name := range names {
		out += knownhosts.Line([]string{knownhosts.HashHostname(name)}, key) + "\n"
	}
	return out
}

// changing is held for each change of a file, so that one put in place whole loses no line another connection added.
var changing sync.Mutex

// Add writes a key of a host at the end of a file, and makes the file where there is none.
func Add(file, host, address string, key ssh.PublicKey, hashed bool) error {
	changing.Lock()
	defer changing.Unlock()
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	text := format(host, address, key, hashed)
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
			text = "\n" + text
		}
	}
	_, err = f.WriteString(text)
	return err
}

// Others are the names a key has in the files, other than the host's own.
func Others(files []string, host, address string, key ssh.PublicKey) []string {
	var out []string
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		for _, l := range lines(string(text)) {
			if !l.ok || l.marker != Plain || !Same(l.key, key) || l.names(host) || l.names(address) {
				continue
			}
			name := l.hosts
			if strings.HasPrefix(name, "|") {
				name = "[hashed name]"
			}
			out = append(out, file+":"+strconv.Itoa(l.number)+": "+name)
		}
	}
	return out
}

// Loopback reports whether an address is one of this machine's own.
func Loopback(address net.Addr) bool {
	host, _, err := net.SplitHostPort(address.String())
	ip := net.ParseIP(host)
	return err == nil && ip != nil && ip.IsLoopback()
}
