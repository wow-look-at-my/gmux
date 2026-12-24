// filekey.go signs with a key file, and opens it when the host takes the key.

package sshc

import (
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/internal/hostfile"
	"github.com/wow-look-at-my/go-tmux/internal/sshhelper"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
)

// fileKey is a private key file. One with a passphrase asks for it once the host takes the key.
type fileKey struct {
	s      *signIn
	path   string
	public ssh.PublicKey
	open   ssh.AlgorithmSigner
	// raw is the key as an agent takes it, until the agent was asked to.
	raw any
}

func (k *fileKey) PublicKey() ssh.PublicKey { return k.public }

func (k *fileKey) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return k.SignWithAlgorithm(rand, data, "")
}

func (k *fileKey) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	if k.open == nil {
		if err := k.unlock(); err != nil {
			return nil, err
		}
	}
	if k.raw != nil {
		k.s.lend(k.raw, k.open.PublicKey(), k.path)
		k.raw = nil
	}
	return k.open.SignWithAlgorithm(rand, data, algorithm)
}

// hold takes the key out of an open file.
func (k *fileKey) hold(raw any) error {
	signer, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		return err
	}
	open, ok := signer.(ssh.AlgorithmSigner)
	if !ok {
		return errors.New("this key signs in no way ssh knows")
	}
	k.open, k.raw = open, raw
	return nil
}

// try opens the file with a passphrase.
func (k *fileKey) try(text []byte, word string) error {
	raw, err := sshhelper.OpenFile(k.s.ctx, text, []byte(word))
	if err == nil {
		return k.hold(raw)
	}
	if k.device(text, []byte(word)) != nil {
		return err
	}
	return nil
}

// device takes the key of a security key out of its file.
func (k *fileKey) device(text, passphrase []byte) error {
	open, err := k.s.securityKey(text, passphrase)
	if err != nil {
		return err
	}
	k.open = open
	if with, ok := open.(interface{ Handle() []byte }); ok {
		k.raw = with.Handle()
	}
	return nil
}

func (k *fileKey) unlock() error {
	s := k.s
	text, err := os.ReadFile(k.path)
	if err != nil {
		return err
	}
	if s.conf.Yes("usekeychain") {
		raw, err := s.fromKeychain(k.path)
		if err == nil {
			return k.hold(raw)
		}
		s.o.logf("%s: %v", s.conf.Name, err)
	}
	if !s.asks() {
		return fmt.Errorf("%s needs its passphrase", k.path)
	}
	tries, err := strconv.Atoi(s.conf.Value("numberofpasswordprompts"))
	if err != nil {
		return err
	}
	for range tries {
		word, err := s.ask(s.ctx, "Enter passphrase for key '"+k.path+"': ", true)
		if err != nil {
			return err
		}
		if word == "" {
			break
		}
		if err := k.try(text, word); err == nil {
			return nil
		} else if !errors.Is(err, x509.IncorrectPasswordError) {
			return err
		}
	}
	return fmt.Errorf("the passphrase of %s was not given", k.path)
}

// certified signs for a certificate with the key it is for.
type certified struct {
	cert *ssh.Certificate
	key  ssh.Signer
}

func (c certified) PublicKey() ssh.PublicKey { return c.cert }

func (c certified) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return c.key.Sign(rand, data)
}

func (c certified) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	if with, ok := c.key.(ssh.AlgorithmSigner); ok {
		return with.SignWithAlgorithm(rand, data, algorithm)
	}
	return c.key.Sign(rand, data)
}

// securityProvider is the library that reaches a security key.
func securityProvider(conf *sshconf.Config) string {
	provider := cmp.Or(conf.Value("securitykeyprovider"), os.Getenv("SSH_SK_PROVIDER"), "internal")
	if name, ok := strings.CutPrefix(provider, "$"); ok {
		provider = os.Getenv(strings.Trim(name, "{}"))
	}
	return provider
}

// securityKey reads the file of a security key.
func (s *signIn) securityKey(text, passphrase []byte) (ssh.AlgorithmSigner, error) {
	var key ssh.AlgorithmSigner
	key, err := sshhelper.NewSecurityKey(s.ctx, text, passphrase, sshhelper.SecurityKeyOptions{
		Provider: securityProvider(s.conf),
		PIN: func(ctx context.Context) (string, error) {
			if !s.asks() {
				return "", errors.New("the security key needs its PIN")
			}
			return s.ask(ctx, "Enter PIN for "+hostfile.Type(key.PublicKey())+" key "+
				hostfile.Fingerprint(key.PublicKey(), s.conf.Value("fingerprinthash"))+": ", true)
		},
		Notify: func(text string) func() {
			s.tell("%s\n", text)
			return func() {}
		},
	})
	return key, err
}
