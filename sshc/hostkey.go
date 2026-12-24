// hostkey.go decides whether the key a host shows is the host's.

package sshc

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// hostKeys is what the known_hosts files say of one host.
type hostKeys struct {
	s *signIn
	// check is nil when no file names any host.
	check ssh.HostKeyCallback
	// authorities are the keys the files trust to sign the key of the host.
	authorities []ssh.PublicKey
	// own is the file a new key goes to.
	own string
}

func (s *signIn) hostKeys() (*hostKeys, error) {
	own, machine, err := s.conf.KnownHosts()
	if err != nil {
		return nil, failed(Program, "the known_hosts files: %w", err)
	}
	h := &hostKeys{s: s}
	if len(own) > 0 {
		h.own = own[0]
	}
	var files []string
	for _, file := range append(own, machine...) {
		text, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		// A file with no line that can be read says nothing.
		if _, err := knownhosts.New(file); err != nil {
			s.o.logf("%s: %v", s.conf.Name, err)
			continue
		}
		files = append(files, file)
		h.authorities = append(h.authorities, authorities(string(text), s.address, s.plain())...)
	}
	if len(files) > 0 {
		if h.check, err = knownhosts.New(files...); err != nil {
			return nil, failed(Program, "%w", err)
		}
	}
	return h, nil
}

// authorities are the keys a known_hosts text trusts to sign the keys of a host, by any of its addresses.
func authorities(text string, addresses ...string) []ssh.PublicKey {
	var keys []ssh.PublicKey
	for _, line := range strings.Split(text, "\n") {
		words := strings.Fields(line)
		if len(words) < 4 || words[0] != "@cert-authority" {
			continue
		}
		if !slices.ContainsFunc(addresses, func(address string) bool {
			return sshconf.MatchName(strings.ToLower(knownhosts.Normalize(address)), words[1])
		}) {
			continue
		}
		if key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(strings.Join(words[2:4], " "))); err == nil {
			keys = append(keys, key)
		}
	}
	return keys
}

// signed reports whether an authority of the files vouches for the certificate a host shows.
func (h *hostKeys) signed(address string, cert *ssh.Certificate) (bool, error) {
	if !slices.ContainsFunc(h.authorities, func(key ssh.PublicKey) bool { return same(key, cert.SignatureKey) }) {
		return false, nil
	}
	for _, key := range []ssh.PublicKey{cert.Key, cert.SignatureKey} {
		var revoked *knownhosts.RevokedError
		if err := h.check(address, nowhere, key); errors.As(err, &revoked) {
			return false, err
		}
	}
	checker := ssh.CertChecker{IsHostAuthority: func(ssh.PublicKey, string) bool { return true }}
	return true, checker.CheckHostKey(address, nowhere, cert)
}

// nowhere stands for the address of a host, which the check of a key leaves out: the name decides.
var nowhere = &net.TCPAddr{IP: net.IPv4zero}

// known are the keys the files have for an address.
func (h *hostKeys) known(address string) []knownhosts.KnownKey {
	if h.check == nil {
		return nil
	}
	// No host has this key, so the error lists each key that the files have.
	stranger, err := ssh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		return nil
	}
	var said *knownhosts.KeyError
	if errors.As(h.check(address, nowhere, stranger), &said) {
		return said.Want
	}
	return nil
}

// algorithms are the kinds of key to ask the host for. A kind that a file has comes first: a host shows one key.
func (h *hostKeys) algorithms() ([]string, error) {
	usual := slices.Clone(ssh.SupportedAlgorithms().HostKeys)
	if spec := h.s.conf.Value("hostkeyalgorithms"); spec != "" {
		all := append(slices.Clone(usual), ssh.InsecureAlgorithms().HostKeys...)
		picked, err := assemble(spec, usual, all)
		if err != nil {
			return nil, failed(Program, "HostKeyAlgorithms: %w", err)
		}
		usual = picked
	}
	if len(h.authorities) == 0 {
		// With no authority to trust, the plain key is the one a file can have.
		usual = slices.DeleteFunc(usual, func(name string) bool { return strings.Contains(name, "-cert-") })
	}
	if spec := h.s.conf.Value("hostkeyalgorithms"); spec != "" && !strings.HasPrefix(spec, "+") && !strings.HasPrefix(spec, "-") {
		return usual, nil
	}
	have := h.known(h.s.address)
	if len(have) == 0 {
		have = h.known(h.s.plain())
	}
	isKnown := func(name string) bool {
		return slices.ContainsFunc(have, func(k knownhosts.KnownKey) bool { return kindOf(name) == k.Key.Type() })
	}
	first := slices.DeleteFunc(slices.Clone(usual), func(name string) bool { return !strings.Contains(name, "-cert-") && !isKnown(name) })
	return append(first, slices.DeleteFunc(usual, func(name string) bool { return slices.Contains(first, name) })...), nil
}

// called is the short name ssh gives a kind of key.
func called(key ssh.PublicKey) string {
	kind := key.Type()
	switch {
	case strings.HasPrefix(kind, "ecdsa-"):
		return "ECDSA"
	case touched(key):
		return strings.ToUpper(strings.TrimSuffix(kind, "@openssh.com"))
	}
	return strings.ToUpper(strings.TrimPrefix(kind, "ssh-"))
}

// kindOf is the kind of key an algorithm signs with.
func kindOf(algorithm string) string {
	if strings.HasPrefix(algorithm, "rsa-sha2-") {
		return ssh.KeyAlgoRSA
	}
	return algorithm
}

// verify is the check of the key a host shows.
func (h *hostKeys) verify(address string, _ net.Addr, key ssh.PublicKey) error {
	conf := h.s.conf
	if err := strong(conf, key); err != nil {
		return h.s.refuse(Auth, "%w", err)
	}
	if ip := net.ParseIP(conf.HostName); conf.Yes("nohostauthenticationforlocalhost") && (conf.HostName == "localhost" || ip != nil && ip.IsLoopback()) {
		return nil
	}
	if cert, ok := key.(*ssh.Certificate); ok {
		trusted, err := h.signed(address, cert)
		if err != nil {
			return h.s.refuse(Auth, "the certificate of %s: %w", conf.Name, err)
		}
		if trusted {
			return nil
		}
		// A certificate nobody here trusts still carries the plain key.
		key = cert.Key
	}
	state, err := h.look(address, key)
	if err == nil && state == stranger && address != h.s.plain() {
		// A file can name the host with no port.
		if at, other := h.look(h.s.plain(), key); other == nil && at == familiar {
			state = familiar
		}
	}
	if err != nil {
		return h.s.refuse(Auth, "%w", err)
	}
	if state == familiar {
		return nil
	}
	how := strings.ToLower(conf.Value("stricthostkeychecking"))
	if state == changed {
		if how == "no" || how == "off" {
			return h.s.refuse(Program, "the key of %s changed and the ssh config takes it all the same", conf.Name)
		}
		where := h.lines(address, key)
		h.s.tell("WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!\nThe host key of %s is not the one %s has. Someone can be listening in, or the host has a new key.\nThe new key is %s %s.\n",
			conf.Name, where, key.Type(), ssh.FingerprintSHA256(key))
		return h.s.refuse(Auth, "Host key verification failed: the key of %s changed, and is not the one in %s", conf.Name, where)
	}
	switch how {
	case "no", "off", "accept-new":
	case "yes":
		return h.s.refuse(Auth, "Host key verification failed: the key of %s is not known, and StrictHostKeyChecking is on", conf.Name)
	default:
		if err := h.ask(key); err != nil {
			return err
		}
	}
	if err := h.add(address, key); err != nil {
		h.s.tell("Failed to add the host to the list of known hosts (%s): %v\n", h.own, err)
	}
	return nil
}

// strong refuses an RSA key that is shorter than the config allows.
func strong(conf *sshconf.Config, key ssh.PublicKey) error {
	least, err := strconv.Atoi(conf.Value("requiredrsasize"))
	if err != nil || key.Type() != ssh.KeyAlgoRSA {
		return err
	}
	if bits := rsaBits(key); bits < least {
		return fmt.Errorf("the RSA key of %s has %d bits, and the ssh config asks for %d", conf.Name, bits, least)
	}
	return nil
}

type standing int

const (
	stranger standing = iota
	familiar
	changed
)

// look says how a key stands to what the files have for an address.
func (h *hostKeys) look(address string, key ssh.PublicKey) (standing, error) {
	if h.check == nil {
		return stranger, nil
	}
	err := h.check(address, nowhere, key)
	if err == nil {
		return familiar, nil
	}
	var said *knownhosts.KeyError
	if !errors.As(err, &said) {
		return stranger, err
	}
	for _, want := range said.Want {
		if want.Key.Type() == key.Type() {
			return changed, nil
		}
	}
	return stranger, nil
}

// lines names the file and line of the key that stands against the shown.
func (h *hostKeys) lines(address string, key ssh.PublicKey) string {
	for _, want := range h.known(address) {
		if want.Key.Type() == key.Type() {
			return want.Filename + ":" + strconv.Itoa(want.Line)
		}
	}
	return "the known_hosts file"
}

func (h *hostKeys) ask(key ssh.PublicKey) error {
	name, print := h.s.conf.Name, ssh.FingerprintSHA256(key)
	if !h.s.asks() {
		return h.s.refuse(Auth, "Host key verification failed: the key of %s is not known yet", name)
	}
	prompt := fmt.Sprintf("The authenticity of host '%s' can't be established.\n%s key fingerprint is %s.\n"+
		"Are you sure you want to continue connecting (yes/no/[fingerprint])? ", name, called(key), print)
	for {
		answer, err := h.s.o.Console.Ask(h.s.ctx, prompt, false)
		if err != nil {
			return h.s.refuse(Auth, "%w", err)
		}
		switch answer = strings.TrimSpace(answer); {
		case strings.EqualFold(answer, "yes"), answer == print:
			return nil
		case strings.EqualFold(answer, "no"):
			return h.s.refuse(Auth, "Host key verification failed: the key of %s was not accepted", name)
		}
		prompt = "Please type 'yes', 'no' or the fingerprint: "
	}
}

// add writes a new key to the user's file.
func (h *hostKeys) add(address string, key ssh.PublicKey) error {
	if h.own == "" {
		return nil
	}
	name := knownhosts.Normalize(address)
	if h.s.conf.Yes("hashknownhosts") {
		name = knownhosts.HashHostname(name)
	}
	if err := os.MkdirAll(filepath.Dir(h.own), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(h.own, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	line := knownhosts.Line([]string{name}, key) + "\n"
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
			line = "\n" + line
		}
	}
	if _, err := f.WriteString(line); err != nil {
		return err
	}
	h.s.tell("Warning: Permanently added '%s' (%s) to the list of known hosts.\n", h.s.conf.Name, key.Type())
	return nil
}
