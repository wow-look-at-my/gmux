// hostkey.go decides whether the key a host shows is the host's, as check_host_key of OpenSSH does.

package sshc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/hostfile"
	"github.com/wow-look-at-my/go-tmux/internal/krl"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
)

// hostKeys is the check of the key of one host.
type hostKeys struct {
	s            *signIn
	own, machine []string
	// name is how the files write the host with its port. alias is the name the config gives it there.
	name, alias string
	// accepted are the kinds of key the config takes.
	accepted []string
	// passed is the key that was found good. A later key exchange shows it again.
	passed ssh.PublicKey
	// address is the address the files keep beside the name.
	address string
	// dns is set when the DNS was asked, and dnsHas when it has the key.
	dns, dnsHas bool
	// learns is set when the host may tell its other keys.
	learns bool
}

func (s *signIn) hostKeys() (*hostKeys, error) {
	conf := s.conf
	own, machine, err := conf.KnownHosts()
	if err != nil {
		return nil, failed(Program, "the known_hosts files: %w", err)
	}
	h := &hostKeys{s: s, own: own, machine: machine, alias: strings.ToLower(conf.Value("hostkeyalias"))}
	h.name = h.alias
	if h.name == "" {
		h.name = hostfile.Name(conf.HostName, conf.Port)
	}
	return h, nil
}

// verify is the check of the key a host shows.
func (h *hostKeys) verify(_ string, remote net.Addr, key ssh.PublicKey) error {
	if h.passed != nil && hostfile.Same(h.passed, key) {
		return nil
	}
	h.learns = false
	if err := strong(h.s.conf, key); err != nil {
		return h.s.refuse(Auth, "%w", err)
	}
	if err := h.revoked(key); err != nil {
		return h.s.refuse(Auth, "Host key verification failed: %w", err)
	}
	if err := h.check(remote, key, h.inDNS(key)); err != nil {
		return err
	}
	h.passed = key
	return nil
}

// revoked refuses a key that the file of RevokedHostKeys has. A file that cannot be read refuses each key.
func (h *hostKeys) revoked(key ssh.PublicKey) error {
	files, err := h.s.conf.Paths("revokedhostkeys")
	if err != nil {
		return err
	}
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		list, err := krl.Parse(text)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if list.Revoked(key) {
			return fmt.Errorf("%s revokes the key of %s", file, h.s.conf.Name)
		}
	}
	return nil
}

// sources are the entries for a host: by its name.
type sources struct{ byName, byIP, bare []hostfile.Entry }

func (h *hostKeys) sources(ip string, key ssh.PublicKey) (from sources, err error) {
	if from.byName, err = h.entries(h.name, "HOSTNAME", key); err != nil {
		return from, err
	}
	if h.address != "" {
		if from.byIP, err = h.entries(h.address, "ADDRESS", key); err != nil {
			return from, err
		}
	}
	if h.s.conf.Port == 22 {
		return from, nil
	}
	if h.alias == "" {
		if from.bare, err = h.entries(h.s.conf.HostName, "HOSTNAME", key); err != nil {
			return from, err
		}
	}
	if h.address != "" {
		more, err := h.entries(ip, "ADDRESS", key)
		if err != nil {
			return from, err
		}
		from.bare = append(from.bare, more...)
	}
	return from, nil
}

// revoke reports whether any of the entries marks a key as revoked.
func (from sources) revoke(key ssh.PublicKey) bool {
	return slices.ContainsFunc([][]hostfile.Entry{from.byName, from.byIP, from.bare}, func(entries []hostfile.Entry) bool {
		status, _ := hostfile.Check(entries, key)
		return status == hostfile.Dead
	})
}

// check holds a key against the entries. The DNS can vouch for a key they do not know, and never for one they revoke.
func (h *hostKeys) check(remote net.Addr, key ssh.PublicKey, vouched bool) error {
	conf := h.s.conf
	loop := hostfile.Loopback(remote)
	if loop && h.alias == "" && conf.Yes("nohostauthenticationforlocalhost") {
		return nil
	}
	ip := ipOf(remote)
	if conf.Yes("checkhostip") && !loop && ip != "" && ip != conf.HostName {
		h.address = hostfile.Name(ip, conf.Port)
	}
	from, err := h.sources(ip, key)
	switch {
	case err != nil:
		return h.s.refuse(Auth, "Host key verification failed: %w", err)
	case from.revoke(key):
		return h.dead(key)
	case vouched:
		return nil
	}
	if cert, ok := key.(*ssh.Certificate); ok {
		switch status, _ := hostfile.Check(from.byName, cert); status {
		case hostfile.Known:
			err := h.vouches(cert)
			if err == nil {
				return nil
			}
			h.s.tell("%v\n", err)
		case hostfile.New:
			if h.anyPort(cert) {
				return nil
			}
		}
		// A certificate nobody here trusts still carries the plain key.
		key = cert.Key
	}
	if !h.takes(key) {
		return h.s.refuse(Auth, "Host key verification failed: HostKeyAlgorithms has no %s", key.Type())
	}
	return h.plain(key, from, remote)
}

// ipOf is the address of the host, or empty behind a proxy command.
func ipOf(remote net.Addr) string {
	if to, ok := remote.(*net.TCPAddr); ok {
		return to.IP.String()
	}
	return ""
}

// port reports whether the files write the host with a port.
func (h *hostKeys) port() bool { return h.alias == "" && h.s.conf.Port != 22 }

// anyPort reports whether the files know the key by the name with no port. KnownHostsCommand has no say in it, as in ssh.
func (h *hostKeys) anyPort(key ssh.PublicKey) bool {
	if !h.port() {
		return false
	}
	entries := hostfile.Load(slices.Concat(h.own, h.machine), h.s.conf.HostName)
	if cert, ok := key.(*ssh.Certificate); ok {
		if status, _ := hostfile.Check(entries, cert); status == hostfile.Known && h.vouches(cert) == nil {
			return true
		}
		key = cert.Key
	}
	status, _ := hostfile.Check(entries, key)
	return status == hostfile.Known && h.takes(key)
}

// vouches checks the certificate of a host. An authority of the files signed it.
func (h *hostKeys) vouches(cert *ssh.Certificate) error {
	name := h.alias
	if name == "" {
		name = h.s.conf.HostName
	}
	now := uint64(time.Now().Unix())
	switch {
	case cert.CertType != ssh.HostCert:
		return errors.New("Certificate invalid: not a host certificate")
	case now < cert.ValidAfter:
		return errors.New("Certificate invalid: not yet valid")
	case now >= cert.ValidBefore:
		return errors.New("Certificate invalid: expired")
	case len(cert.ValidPrincipals) > 0 && !slices.Contains(cert.ValidPrincipals, name):
		return errors.New("Certificate invalid: name is not a listed principal")
	case len(cert.CriticalOptions) > 0:
		return errors.New("Certificate contains unsupported critical options")
	}
	usual := []string{
		ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoSKED25519,
		ssh.KeyAlgoSKECDSA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
	}
	names, err := assemble(h.s.conf.Value("casignaturealgorithms"), usual, append(slices.Clone(usual), ssh.KeyAlgoRSA))
	if err != nil || !slices.Contains(names, cert.Signature.Format) {
		return errors.New("Certificate signed with disallowed algorithm")
	}
	return nil
}

// strong refuses an RSA key that is shorter than the config allows.
func strong(conf *sshconf.Config, key ssh.PublicKey) error {
	if cert, ok := key.(*ssh.Certificate); ok {
		key = cert.Key
	}
	least, err := strconv.Atoi(conf.Value("requiredrsasize"))
	if err != nil || key.Type() != ssh.KeyAlgoRSA {
		return err
	}
	if bits := hostfile.Bits(key); bits < least {
		return fmt.Errorf("the RSA key of %s has %d bits, and the ssh config asks for %d", conf.Name, bits, least)
	}
	return nil
}

// How StrictHostKeyChecking stands.
const (
	strictYes = "yes"
	strictNew = "accept-new"
	strictAsk = "ask"
	strictOff = "off"
)

func (h *hostKeys) strict() string {
	switch how := strings.ToLower(h.s.conf.Value("stricthostkeychecking")); how {
	case "yes", "true":
		return strictYes
	case "no", "false", "off":
		return strictOff
	case strictNew:
		return strictNew
	}
	return strictAsk
}

// plain checks a key that is no certificate.
func (h *hostKeys) plain(key ssh.PublicKey, from sources, remote net.Addr) error {
	status, found := hostfile.Check(from.byName, key)
	byIP, ipFound := status, found
	if h.address != "" {
		byIP, ipFound = hostfile.Check(from.byIP, key)
	}
	readonly := len(h.own) == 0 || found != nil && fromCommand(*found) || strings.ContainsAny(h.s.conf.HostName, "@?*#[]|'\"\\")
	switch status {
	case hostfile.Changed:
		return h.changed(key, *found, byIP, ipFound)
	case hostfile.New:
		if h.anyPort(key) {
			return nil
		}
		if err := h.stranger(key, remote, readonly, byIP == hostfile.New); err != nil {
			return err
		}
	case hostfile.Known:
		h.learns = !fromCommand(*found) && !slices.Contains(h.machine, found.File) &&
			(ipFound == nil || !slices.Contains(h.machine, ipFound.File))
		if h.address != "" && byIP == hostfile.New {
			if !readonly {
				h.keep(h.address, "", key)
			}
		} else if h.s.conf.Yes("visualhostkey") {
			h.s.tell("Host key fingerprint is: %s\n%s\n", h.print(key), h.picture(key))
		}
	}
	if h.address != "" && byIP == hostfile.Changed {
		return h.otherAddress(key, *ipFound)
	}
	return nil
}

// stranger is a key no file has. The user or the config says whether it is taken, and the user's file keeps it.
func (h *hostKeys) stranger(key ssh.PublicKey, remote net.Addr, readonly, newAddress bool) error {
	name := h.s.conf.Name
	how := h.strict()
	switch {
	case readonly:
		return h.s.refuse(Auth, "Host key verification failed: the key of %s is not known, and no file can keep it", name)
	case how == strictYes:
		return h.s.refuse(Auth, "Host key verification failed: the key of %s is not known, and StrictHostKeyChecking is on", name)
	case how == strictAsk:
		if err := h.confirm(h.question(key, remote), h.print(key)); err != nil {
			return err
		}
		h.learns = true
	}
	address := ""
	if newAddress {
		address = h.address
	}
	h.keep(h.name, address, key)
	return nil
}

// warnChanged says that the key of the host is not the one that is expected.
func (h *hostKeys) warnChanged(key ssh.PublicKey) {
	h.s.tell(swap+"Someone could be listening in on you right now, or the host has a new key.\n"+
		"The fingerprint for the %s key sent by the remote host is\n%s.\n", hostfile.Type(key), h.print(key))
}

// changed is a host that shows another key than the one a file has.
func (h *hostKeys) changed(key ssh.PublicKey, found hostfile.Entry, byIP hostfile.Status, ipFound *hostfile.Entry) error {
	if h.address != "" && (byIP != hostfile.Changed || ipFound != nil && !hostfile.Same(ipFound.Key, found.Key)) {
		h.s.tell(fake+"The key for the host %s has changed, and the key for its address %s has not changed with it.\n", h.name, h.address)
	}
	h.warnChanged(key)
	where := found.File + ":" + strconv.Itoa(found.Line)
	h.s.tell("Offending %s key in %s\n", hostfile.Type(found.Key), where)
	if h.strict() != strictOff {
		return h.s.refuse(Auth, "Host key verification failed: the key of %s changed, and is not the one in %s", h.s.conf.Name, where)
	}
	return h.unsafe()
}

// dead is a key a file marks as revoked.
func (h *hostKeys) dead(key ssh.PublicKey) error {
	h.s.tell(gone+"The %s host key for %s is marked as revoked.\n", hostfile.Type(key), h.name)
	if h.strict() != strictOff {
		return h.s.refuse(Auth, "Host key verification failed: the key of %s is marked as revoked", h.s.conf.Name)
	}
	return h.unsafe()
}

// unsafe lets a connection go on with a host that can be another. It gets no
// password and no way back here.
func (h *hostKeys) unsafe() error {
	conf := h.s.conf
	h.s.unsafe = true
	h.s.tell("Passwords, the agent, X11 and forwards are off for %s, because its key is not the one that is known.\n", conf.Name)
	// A jump host is there only to forward, so ssh -W has that setting on by default.
	if conf.Yes("exitonforwardfailure") || h.s.o.hops > 0 && !conf.Set("exitonforwardfailure") {
		return h.s.refuse(Auth, "forwarding disabled due to host key check failure")
	}
	return nil
}

// otherAddress is a key that is right for the name of a host, and not the one a file has for its address.
func (h *hostKeys) otherAddress(key ssh.PublicKey, found hostfile.Entry) error {
	text := fmt.Sprintf("Warning: the %s host key for '%s' differs from the key for the IP address '%s'\nOffending key for IP in %s:%d\n",
		hostfile.Type(key), h.name, h.address, found.File, found.Line)
	if h.strict() == strictAsk {
		return h.confirm(text+"Are you sure you want to continue connecting (yes/no)? ", "")
	}
	h.s.tell("%s", text)
	if h.strict() == strictOff {
		return nil
	}
	return h.s.refuse(Auth, "Host key verification failed: the address of %s has another key", h.s.conf.Name)
}

// keep writes a key to the user's file.
func (h *hostKeys) keep(name, address string, key ssh.PublicKey) {
	file := h.own[0]
	err := os.MkdirAll(filepath.Dir(file), 0o700)
	if err == nil {
		err = hostfile.Add(file, name, address, key, h.s.conf.Yes("hashknownhosts"))
	}
	if err != nil {
		h.s.tell("Failed to add the host to the list of known hosts (%s): %v\n", file, err)
		return
	}
	h.s.tell("Warning: Permanently added '%s' (%s) to the list of known hosts.\n", name, hostfile.Type(key))
}
