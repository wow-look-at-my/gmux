// keys.go holds the keys a sign-in tries: the key files of the config, the keys of the agent, and certificates.

package sshc

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// identity is a key file of the user.
type identity struct {
	path string
	// public is nil for a file that is not there.
	public ssh.PublicKey
	// signer is nil for a key that needs a passphrase, or that a security key holds.
	signer ssh.Signer
	locked bool
}

// readIdentity reads a key file and the public file beside it. It asks nothing.
func readIdentity(path string) (identity, error) {
	id := identity{path: path}
	if text, err := os.ReadFile(path + ".pub"); err == nil {
		if key, _, _, _, err := ssh.ParseAuthorizedKey(text); err == nil {
			id.public = key
		}
	}
	text, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return id, nil
		}
		return id, err
	}
	// A config can name the public file of a key that only the agent has.
	if key, _, _, _, err := ssh.ParseAuthorizedKey(text); err == nil {
		id.public = key
		return id, nil
	}
	signer, err := ssh.ParsePrivateKey(text)
	var locked *ssh.PassphraseMissingError
	switch {
	case err == nil:
		id.signer, id.public = signer, signer.PublicKey()
	case errors.As(err, &locked):
		id.locked = true
		if locked.PublicKey != nil {
			id.public = locked.PublicKey
		}
	case id.public == nil:
		return id, fmt.Errorf("%s: %w", path, err)
	}
	return id, nil
}

// touched reports whether each use of a key waits for a touch of a security key.
func touched(key ssh.PublicKey) bool { return strings.HasPrefix(key.Type(), "sk-") }

func same(a, b ssh.PublicKey) bool { return string(a.Marshal()) == string(b.Marshal()) }

// signers are the keys to try, in the order of ssh. Certificates, the agent's keys the config names, the agent's
// other keys, and then the key files.
func (s *signIn) signers() ([]ssh.Signer, error) {
	files, named, err := s.conf.Identities()
	if err != nil {
		return nil, s.refuse(Program, "IdentityFile: %w", err)
	}
	certs, err := s.conf.Paths("certificatefile")
	if err != nil {
		return nil, s.refuse(Program, "CertificateFile: %w", err)
	}
	var ids []identity
	for _, file := range files {
		id, err := readIdentity(file)
		if err != nil {
			s.tell("Load key: %v\n", err)
			continue
		}
		if id.public != nil || id.locked {
			ids = append(ids, id)
		}
	}
	held := s.agentKeys()
	var listed, own, files2 []ssh.Signer
	for _, id := range ids {
		at := slices.IndexFunc(held, func(have ssh.Signer) bool { return id.public != nil && same(have.PublicKey(), id.public) })
		if at >= 0 {
			listed = append(listed, held[at])
			held = slices.Delete(held, at, at+1)
			continue
		}
		if signer := s.fileSigner(id, named); signer != nil {
			files2 = append(files2, signer)
		}
	}
	if !s.conf.Yes("identitiesonly") {
		own = held
	}
	keys := slices.Concat(listed, own, files2)
	if len(certs) == 0 {
		for _, file := range files {
			certs = append(certs, file+"-cert.pub")
		}
	}
	keys = append(certificates(certs, slices.Concat(listed, held, files2)), keys...)
	keys = slices.DeleteFunc(keys, func(key ssh.Signer) bool {
		return s.o.NoTouch && touched(key.PublicKey()) || strong(s.conf, key.PublicKey()) != nil
	})
	return s.accepted(keys)
}

// accepted holds the keys to the algorithms of the config.
func (s *signIn) accepted(keys []ssh.Signer) ([]ssh.Signer, error) {
	spec := s.conf.Value("pubkeyacceptedalgorithms")
	if spec == "" {
		return keys, nil
	}
	usual := ssh.SupportedAlgorithms().PublicKeyAuths
	names, err := assemble(spec, usual, append(slices.Clone(usual), ssh.InsecureAlgorithms().PublicKeyAuths...))
	if err != nil {
		return nil, s.refuse(Program, "PubkeyAcceptedAlgorithms: %w", err)
	}
	var out []ssh.Signer
	for _, key := range keys {
		var fit []string
		for _, name := range names {
			if kindOf(name) == key.PublicKey().Type() {
				fit = append(fit, name)
			}
		}
		if len(fit) == 0 {
			continue
		}
		if with, ok := key.(ssh.AlgorithmSigner); ok {
			if limited, err := ssh.NewSignerWithAlgorithms(with, fit); err == nil {
				key = limited
			}
		}
		out = append(out, key)
	}
	return out, nil
}

// certificates pairs each certificate file with the key it is for.
func certificates(files []string, keys []ssh.Signer) []ssh.Signer {
	var out []ssh.Signer
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		key, _, _, _, err := ssh.ParseAuthorizedKey(text)
		if err != nil {
			continue
		}
		cert, ok := key.(*ssh.Certificate)
		if !ok {
			continue
		}
		for _, signer := range keys {
			if same(signer.PublicKey(), cert.Key) {
				if with, err := ssh.NewCertSigner(cert, signer); err == nil {
					out = append(out, with)
				}
				break
			}
		}
	}
	return out
}

// agentKeys are the keys of the user's agent.
func (s *signIn) agentKeys() []ssh.Signer {
	socket, err := agentSocket(s.conf)
	if err != nil || socket == "" {
		return nil
	}
	if s.socket == nil {
		var dialer net.Dialer
		if s.socket, err = dialer.DialContext(s.ctx, "unix", socket); err != nil {
			s.socket = nil
			s.o.logf("%s: the key agent gives no answer: %v", s.conf.Name, err)
			return nil
		}
		// A key that waits for a touch holds the question open. The end of the try ends it.
		context.AfterFunc(s.ctx, s.close)
		s.keyring = agent.NewClient(s.socket)
	}
	keys, err := s.keyring.Signers()
	if err != nil {
		s.o.logf("%s: the key agent lists no keys: %v", s.conf.Name, err)
		return nil
	}
	return keys
}

// fileSigner is the signer of a key file, or nil for a key this client cannot use.
func (s *signIn) fileSigner(id identity, named bool) ssh.Signer {
	switch {
	case id.signer != nil:
		return id.signer
	case id.public != nil && touched(id.public):
		if !s.o.NoTouch && exists(id.path) {
			s.program = "the security key of " + id.path + " is in no agent, and gmux's own ssh does not reach it"
		}
	case id.locked:
		if s.conf.Yes("usekeychain") {
			s.program = "the passphrase of " + id.path + " is in the keychain"
			return nil
		}
		if s.asks() && id.public != nil {
			return &lockedKey{s: s, id: id}
		}
		if s.asks() && named {
			s.program = "the key file " + id.path + " needs its passphrase before it says which key it is"
		}
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// lockedKey is a key file with a passphrase. It asks for the passphrase once the host takes the key.
type lockedKey struct {
	s    *signIn
	id   identity
	open ssh.AlgorithmSigner
}

func (k *lockedKey) PublicKey() ssh.PublicKey { return k.id.public }

func (k *lockedKey) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return k.SignWithAlgorithm(rand, data, "")
}

func (k *lockedKey) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	if k.open == nil {
		if err := k.unlock(); err != nil {
			return nil, err
		}
	}
	return k.open.SignWithAlgorithm(rand, data, algorithm)
}

func (k *lockedKey) unlock() error {
	text, err := os.ReadFile(k.id.path)
	if err != nil {
		return err
	}
	tries, err := strconv.Atoi(k.s.conf.Value("numberofpasswordprompts"))
	if err != nil {
		return err
	}
	for range tries {
		word, err := k.s.o.Console.Ask(k.s.ctx, "Enter passphrase for key '"+k.id.path+"': ", true)
		if err != nil {
			return err
		}
		if word == "" {
			break
		}
		raw, err := ssh.ParseRawPrivateKeyWithPassphrase(text, []byte(word))
		if err != nil {
			continue
		}
		signer, err := ssh.NewSignerFromKey(raw)
		if err != nil {
			return err
		}
		with, ok := signer.(ssh.AlgorithmSigner)
		if !ok {
			return fmt.Errorf("%s: this key signs in no way ssh knows", k.id.path)
		}
		k.open = with
		k.s.lend(raw, k.id.path)
		return nil
	}
	return fmt.Errorf("the passphrase of %s was not given", k.id.path)
}

// lend gives an opened key to the agent, when the config says to.
func (s *signIn) lend(raw any, path string) {
	how := s.conf.List("addkeystoagent")
	if s.keyring == nil || len(how) != 1 || !strings.EqualFold(how[0], "yes") {
		return
	}
	if err := s.keyring.Add(agent.AddedKey{PrivateKey: raw, Comment: path}); err != nil {
		s.o.logf("%s: the key agent did not take %s: %v", s.conf.Name, path, err)
	}
}

func rsaBits(key ssh.PublicKey) int {
	if with, ok := key.(ssh.CryptoPublicKey); ok {
		if plain, ok := with.CryptoPublicKey().(*rsa.PublicKey); ok {
			return plain.N.BitLen()
		}
	}
	return 0
}
