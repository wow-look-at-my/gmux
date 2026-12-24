// identity.go puts the keys of a sign-in in the order of OpenSSH: certificates, the agent, tokens and key files.

package sshc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/wow-look-at-my/go-tmux/internal/hostfile"
	"github.com/wow-look-at-my/go-tmux/internal/sshhelper"
	"golang.org/x/crypto/ssh"
)

// identity is one key a sign-in can try.
type identity struct {
	path string
	// public is nil for a file that says which key it has only once it is open.
	public ssh.PublicKey
	// signer is nil for a certificate, until the key it is for is found.
	signer ssh.Signer
	// token is set for a key of the PKCS11Provider.
	token bool
	// named is set for a key of a file that the config names. It keeps its place.
	named bool
}

func (id *identity) certificate() *ssh.Certificate {
	cert, _ := id.public.(*ssh.Certificate)
	return cert
}

// rank puts certificates before other keys. Of the certificates, those that need no touch are first, and those that need
// a PIN are last.
func (id *identity) rank() int {
	cert := id.certificate()
	if cert == nil {
		return 3
	}
	_, verify := cert.CriticalOptions["verify-required"]
	_, untouched := cert.Extensions["no-touch-required"]
	switch key := touched(cert); {
	case key && verify:
		return 2
	case key && untouched:
		return 0
	}
	return 1
}

// ranked puts the keys that no config names in the order of their ranks, in the places they have together.
func ranked(ids []*identity) []*identity {
	var places []int
	var loose []*identity
	for i, id := range ids {
		if !id.named {
			places, loose = append(places, i), append(loose, id)
		}
	}
	slices.SortStableFunc(loose, func(a, b *identity) int { return a.rank() - b.rank() })
	for i, id := range loose {
		ids[places[i]] = id
	}
	return ids
}

// touched reports whether each use of a key waits for a touch of a security key.
func touched(key ssh.PublicKey) bool {
	if cert, ok := key.(*ssh.Certificate); ok {
		key = cert.Key
	}
	return strings.HasPrefix(key.Type(), "sk-")
}

// public reads a file with the public half of a key.
func public(path string) ssh.PublicKey {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey(text)
	if err != nil {
		return nil
	}
	return key
}

// openToOthers is why a private key file is not used, or nil. As for ssh, that counts for a file of the user only.
func openToOthers(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if mode := info.Mode().Perm(); ok && int(owner.Uid) == os.Getuid() && mode&0o077 != 0 {
		return fmt.Errorf("Permissions %#04o for '%s' are too open", mode, path)
	}
	return nil
}

// readIdentity reads a key file and the public file beside it. It asks nothing, and is nil when no key is there.
func (s *signIn) readIdentity(path string, named bool) *identity {
	id := &identity{path: path}
	text, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.tell("Load key \"%s\": %v\n", path, err)
		} else if named {
			s.o.logf("%s: no such identity: %s", s.conf.Name, path)
		}
		if id.public = public(path + ".pub"); id.public == nil {
			return nil
		}
		return id
	}
	// A config can name the public file of a key that only the agent has.
	if key, _, _, _, err := ssh.ParseAuthorizedKey(text); err == nil {
		id.public = key
		return id
	}
	if err := openToOthers(path); err != nil {
		s.tell(bar+"@         WARNING: UNPROTECTED PRIVATE KEY FILE!          @\n"+bar+
			"%v.\nIt is required that your private key files are NOT accessible by others.\nThis private key will be ignored.\n", err)
		s.o.logf("%s: %v", s.conf.Name, err)
		if id.public = public(path + ".pub"); id.public == nil {
			return nil
		}
		return id
	}
	file := &fileKey{s: s, path: path}
	raw, err := sshhelper.OpenFile(s.ctx, text, nil)
	var locked *ssh.PassphraseMissingError
	switch {
	case err == nil:
		if err = file.hold(raw); err == nil {
			id.public = file.open.PublicKey()
		}
	case errors.As(err, &locked):
		id.public, err = locked.PublicKey, nil
	default:
		// A security key has a file that only its helper reads.
		file.open, err = s.securityKey(text, nil)
		if errors.As(err, &locked) {
			id.public, err = locked.PublicKey, nil
		} else if err == nil {
			id.public = file.open.PublicKey()
		}
	}
	if err != nil {
		s.tell("Load key \"%s\": %v\n", path, err)
	}
	if id.public == nil {
		id.public = public(path + ".pub")
	}
	if err != nil && id.public == nil {
		return nil
	}
	file.public = id.public
	id.signer = file
	return id
}

// tokens are the keys of the PKCS11Provider.
func (s *signIn) tokens() []*identity {
	library := s.conf.Value("pkcs11provider")
	if !s.conf.Set("pkcs11provider") {
		return nil
	}
	provider, err := sshhelper.OpenProvider(s.ctx, library, sshhelper.PKCS11Options{PIN: s.pin})
	if err != nil {
		s.tell("PKCS11Provider %s: %v\n", library, err)
		s.o.logf("%s: PKCS11Provider %s: %v", s.conf.Name, library, err)
		return nil
	}
	s.provider = provider
	for _, err := range provider.Skipped() {
		s.o.logf("%s: PKCS11Provider %s: %v", s.conf.Name, library, err)
	}
	var ids []*identity
	for _, signer := range provider.Signers() {
		ids = append(ids, &identity{path: library, public: signer.PublicKey(), signer: signer, token: true})
	}
	return ids
}

// identities are the keys to try, in the order of ssh.
func (s *signIn) identities() ([]*identity, error) {
	paths, named, err := s.conf.Identities()
	if err != nil {
		return nil, s.refuse(Program, "IdentityFile: %w", err)
	}
	certs, err := s.conf.Paths("certificatefile")
	if err != nil {
		return nil, s.refuse(Program, "CertificateFile: %w", err)
	}
	only := s.conf.Yes("identitiesonly")
	files := s.tokens()
	for _, path := range paths {
		if id := s.readIdentity(path, named); id != nil {
			id.named = named
			files = append(files, id)
		}
		if len(certs) > 0 {
			continue
		}
		for _, beside := range []string{path + "-cert.pub", path + "-cert"} {
			if cert, ok := public(beside).(*ssh.Certificate); ok {
				files = append(files, &identity{path: path, public: cert, named: named})
				break
			}
		}
	}
	var first, held, rest []*identity
	for _, path := range certs {
		if cert, ok := public(path).(*ssh.Certificate); ok {
			first = append(first, &identity{path: path, public: cert, named: true})
		}
	}
	for _, signer := range s.agentKeys() {
		// With IdentitiesOnly a file has to name a key of the agent. That a token has it too is not enough.
		at := slices.IndexFunc(files, func(id *identity) bool {
			return id.public != nil && !(only && id.token) && hostfile.Same(id.public, signer.PublicKey())
		})
		id := &identity{path: "the key agent", public: signer.PublicKey(), signer: signer}
		switch {
		case at >= 0:
			id.named = files[at].named
			held = append(held, id)
			files = slices.Delete(files, at, at+1)
		case !only:
			rest = append(rest, id)
		}
	}
	first = append(first, ranked(append(held, rest...))...)
	for _, id := range slices.Clone(files) {
		if !id.token {
			continue
		}
		listed := slices.ContainsFunc(files, func(other *identity) bool {
			return !other.token && other.public != nil && hostfile.Same(other.public, id.public)
		})
		if listed || only {
			files = slices.DeleteFunc(files, func(other *identity) bool { return other == id })
		}
		if listed {
			first = append(first, id)
		}
	}
	return append(first, ranked(files)...), nil
}

// signers are the keys to show to the host. The files that say nothing before they are open wait in s.closed.
func (s *signIn) signers() ([]ssh.Signer, error) {
	ids, err := s.identities()
	if err != nil {
		return nil, err
	}
	var out []ssh.Signer
	for _, id := range ids {
		if cert := id.certificate(); cert != nil && id.signer == nil {
			if cert.CertType != ssh.UserCert {
				continue
			}
			for _, other := range ids {
				if other.signer != nil && other.public != nil && hostfile.Same(other.public, cert.Key) {
					id.signer = certified{cert, other.signer}
					break
				}
			}
		}
		switch {
		case id.signer == nil:
			continue
		case id.public == nil:
			s.closed = append(s.closed, id)
			continue
		case s.o.NoTouch && touched(id.public), strong(s.conf, id.public) != nil:
			continue
		}
		if file, ok := id.signer.(*fileKey); ok && file.open == nil && !s.asks() && !s.conf.Yes("usekeychain") {
			continue
		}
		out = append(out, id.signer)
	}
	return s.accepted(out)
}

// openClosed opens the next key file that does not say which key it has. It asks for the passphrase, as ssh does.
func (s *signIn) openClosed() ssh.AuthMethod {
	for len(s.closed) > 0 {
		id := s.closed[0]
		s.closed = s.closed[1:]
		file, ok := id.signer.(*fileKey)
		if !ok || !s.asks() && !s.conf.Yes("usekeychain") {
			continue
		}
		if err := file.unlock(); err != nil {
			s.o.logf("%s: %v", s.conf.Name, err)
			continue
		}
		file.public = file.open.PublicKey()
		if strong(s.conf, file.public) != nil {
			continue
		}
		if keys, err := s.accepted([]ssh.Signer{file}); err == nil && len(keys) > 0 {
			return ssh.PublicKeys(keys...)
		}
	}
	return nil
}

// signature is the way a public key algorithm signs. A certificate signs as its plain key does.
func signature(algorithm string) string {
	plain, ok := strings.CutSuffix(algorithm, certSuffix)
	if ok && strings.HasPrefix(plain, "sk-") {
		return plain + "@openssh.com"
	}
	return plain
}

// accepted holds the keys to the algorithms of the config.
func (s *signIn) accepted(keys []ssh.Signer) ([]ssh.Signer, error) {
	names, err := s.algorithms("pubkeyacceptedalgorithms", hostKeyNames)
	if err != nil {
		return nil, s.refuse(Program, "PubkeyAcceptedAlgorithms: %w", err)
	}
	var out []ssh.Signer
	for _, key := range keys {
		plain := key.PublicKey()
		cert, signed := plain.(*ssh.Certificate)
		if signed {
			plain = cert.Key
		}
		var fit []string
		for _, name := range names {
			if strings.HasSuffix(name, certSuffix) == signed && kindOf(name) == plain.Type() {
				fit = append(fit, signature(name))
			}
		}
		if with, ok := key.(ssh.MultiAlgorithmSigner); ok {
			fit = slices.DeleteFunc(fit, func(name string) bool { return !slices.Contains(with.Algorithms(), name) })
		}
		if len(fit) == 0 {
			s.o.logf("%s: PubkeyAcceptedAlgorithms has no %s", s.conf.Name, key.PublicKey().Type())
			continue
		}
		if with, ok := key.(ssh.AlgorithmSigner); ok {
			key = limited{with, fit}
		}
		out = append(out, key)
	}
	return out, nil
}

// limited is a signer that uses some of its algorithms only.
type limited struct {
	ssh.AlgorithmSigner
	names []string
}

func (l limited) Algorithms() []string { return l.names }

func (s *signIn) pin(ctx context.Context, prompt string) (string, error) {
	if !s.asks() {
		return "", fmt.Errorf("it needs its PIN")
	}
	return s.ask(ctx, prompt, true)
}
