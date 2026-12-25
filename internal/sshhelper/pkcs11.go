// pkcs11.go lists the keys of a smart card library and signs with them through ssh-pkcs11-helper.

package sshhelper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"golang.org/x/crypto/ssh"
)

// The messages of ssh-pkcs11-helper have the numbers of the agent protocol.
const (
	agentFailure     = 5
	agentIdentities  = 12
	agentSign        = 13
	agentSigned      = 14
	agentAddProvider = 20
	agentNotSigned   = 30
)

// The codes of a provider that was not added. The helper says noKeys when a token wants its PIN too.
const (
	pkcs11NoKeys      = 0
	pkcs11Generic     = 1
	pkcs11LoginFailed = 2
	pkcs11NoSlots     = 3
	pkcs11WantsPIN    = 4
	pkcs11Locked      = 5
)

// PKCS11Options says how the library of a smart card is reached.
type PKCS11Options struct {
	// Helper is the path of ssh-pkcs11-helper. Empty is what Find returns.
	Helper string
	// PIN asks the user for the PIN of the token.
	PIN func(ctx context.Context, prompt string) (string, error)
}

// Provider is a library that a helper has loaded, with the keys of its tokens.
type Provider struct {
	library string
	// digests is true for the older helper, which signs a digest and not the data.
	digests bool
	signers []ssh.Signer
	skipped []error

	// mu is held for one request and its answer.
	mu     sync.Mutex
	helper *process
	closed error
}

// OpenProvider starts ssh-pkcs11-helper for a library and lists its keys. The helper runs until Close, or until ctx
// is done.
func OpenProvider(ctx context.Context, library string, o PKCS11Options) (*Provider, error) {
	path, err := located(o.Helper, pkcs11Helper)
	if err != nil {
		return nil, err
	}
	p := &Provider{library: library}
	if p.helper, p.digests, err = startPKCS11(ctx, path); err != nil {
		return nil, err
	}
	err = p.load("")
	var refused addFailure
	if errors.As(err, &refused) && (refused == pkcs11NoKeys || refused == pkcs11WantsPIN) && o.PIN != nil {
		pin, asked := o.PIN(ctx, fmt.Sprintf("Enter PIN for '%s': ", library))
		if asked != nil {
			return nil, fmt.Errorf("the PIN for %s: %w", library, asked)
		}
		// A helper takes one provider in its life.
		if p.helper, err = start(ctx, path, pkcs11Args); err != nil {
			return nil, err
		}
		err = p.load(pin)
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// pkcs11Args sends the errors of the helper to its standard error, and not to the system log.
var pkcs11Args = []string{"-v"}

// startPKCS11 starts a helper and finds out which messages it takes. A helper that knows no provider yet gets a
// request to sign in the older form. The older helper refuses it, and the newer one ends.
func startPKCS11(ctx context.Context, path string) (p *process, digests bool, err error) {
	if p, err = start(ctx, path, pkcs11Args); err != nil {
		return nil, false, err
	}
	nobody := ssh.Marshal(struct {
		Type string
		Key  []byte
	}{ssh.KeyAlgoED25519, make([]byte, 32)})
	answer, err := p.ask(oldSignRequest(nobody, nil))
	if err == nil && slices.Equal(answer, []byte{agentNotSigned}) {
		return p, true, nil
	}
	if err == nil {
		return nil, false, p.fail(fmt.Errorf("an answer of the unknown type %d", answer[0]))
	}
	if err := ctx.Err(); err != nil {
		return nil, false, fmt.Errorf("%s: %w", p.name, err)
	}
	p, err = start(ctx, path, pkcs11Args)
	return p, false, err
}

// addFailure is the code of a provider the helper did not add.
type addFailure uint32

func (f addFailure) Error() string {
	switch f {
	case pkcs11NoKeys:
		return "it has no key to show, or wants another PIN"
	case pkcs11Generic:
		return "the library does not load"
	case pkcs11LoginFailed:
		return "the token refuses the PIN"
	case pkcs11NoSlots:
		return "it has no slot with a token"
	case pkcs11WantsPIN:
		return "the token wants its PIN"
	case pkcs11Locked:
		return "the PIN of the token is locked"
	}
	return fmt.Sprintf("error %d", uint32(f))
}

// load has the helper load the library, and reads the keys it lists. A helper that fails here is over.
func (p *Provider) load(pin string) error {
	answer, err := p.helper.ask(ssh.Marshal(struct {
		Type         byte
		Library, PIN string
	}{agentAddProvider, p.library, pin}))
	if err != nil {
		return err
	}
	body := answer[1:]
	switch answer[0] {
	case agentIdentities:
		if err := p.list(body); err != nil {
			return p.helper.fail(fmt.Errorf("the keys of %s: %w", p.library, err))
		}
		return nil
	case agentFailure:
		var failed struct{ Code uint32 }
		if err := ssh.Unmarshal(body, &failed); err != nil {
			return p.helper.unreadable(err)
		}
		return p.helper.fail(fmt.Errorf("the PKCS#11 library %s: %w", p.library, addFailure(failed.Code)))
	}
	return p.helper.fail(fmt.Errorf("an answer of the unknown type %d", answer[0]))
}

// list reads the keys of an answer.
func (p *Provider) list(body []byte) error {
	var head struct {
		Count uint32
		Rest  []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(body, &head); err != nil {
		return err
	}
	for range head.Count {
		var one struct {
			Key   []byte
			Label string
			Rest  []byte `ssh:"rest"`
		}
		if err := ssh.Unmarshal(head.Rest, &one); err != nil {
			return err
		}
		head.Rest = one.Rest
		signer, err := p.signer(one.Key)
		if err != nil {
			p.skipped = append(p.skipped, fmt.Errorf("the key %q of %s: %w", one.Label, p.library, err))
			continue
		}
		p.signers = append(p.signers, signer)
	}
	if len(p.signers) == 0 {
		return errors.Join(append(p.skipped, errors.New("there is none to sign with"))...)
	}
	return nil
}

// signer makes the signer of one key or certificate.
func (p *Provider) signer(blob []byte) (ssh.Signer, error) {
	key, err := ssh.ParsePublicKey(blob)
	if err != nil {
		return nil, err
	}
	cert, certified := key.(*ssh.Certificate)
	if certified {
		key = cert.Key
	}
	algorithms := tokenAlgorithms(key.Type())
	if algorithms == nil {
		return nil, fmt.Errorf("a key of type %s", key.Type())
	}
	signer := &tokenKey{provider: p, public: key, algorithms: algorithms}
	if certified {
		return ssh.NewCertSigner(cert, signer)
	}
	return signer, nil
}

// tokenAlgorithms are the algorithms a key signs with, the preferred one first.
func tokenAlgorithms(kind string) []string {
	switch kind {
	case ssh.KeyAlgoRSA:
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	case ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoED25519:
		return []string{kind}
	}
	return nil
}

// Signers returns the signers of the keys, in the order of the helper.
func (p *Provider) Signers() []ssh.Signer { return slices.Clone(p.signers) }

// Skipped returns why each key of the library that has no signer has none.
func (p *Provider) Skipped() []error { return slices.Clone(p.skipped) }

// Close ends the helper. Its signers fail after that.
func (p *Provider) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed != nil {
		return nil
	}
	p.closed = fmt.Errorf("the PKCS#11 library %s is closed", p.library)
	err := p.helper.end()
	if err != nil && p.helper.ctx.Err() == nil {
		return p.helper.explain(err)
	}
	return nil
}

// request asks the helper for one signature. An error of the helper itself closes the provider.
func (p *Provider) request(message []byte) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed != nil {
		return nil, p.closed
	}
	answer, err := p.helper.ask(message)
	if err != nil {
		p.closed = err
		return nil, err
	}
	if answer[0] == agentNotSigned || answer[0] == agentFailure {
		return nil, p.helper.explain(errors.New("the token did not sign"))
	}
	var body struct{ Signature []byte }
	err = ssh.Unmarshal(answer[1:], &body)
	if answer[0] != agentSigned {
		err = fmt.Errorf("an answer of the unknown type %d", answer[0])
	}
	if err != nil {
		p.closed = p.helper.fail(err)
		return nil, p.closed
	}
	return body.Signature, nil
}

// tokenKey is a key that a token holds.
type tokenKey struct {
	provider   *Provider
	public     ssh.PublicKey
	algorithms []string
}

func (k *tokenKey) PublicKey() ssh.PublicKey { return k.public }

func (k *tokenKey) Algorithms() []string { return slices.Clone(k.algorithms) }

func (k *tokenKey) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return k.SignWithAlgorithm(rand, data, "")
}

// SignWithAlgorithm signs data. An RSA key makes the signature of SHA-1 too, for a caller that names it.
func (k *tokenKey) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	if algorithm == "" {
		algorithm = k.algorithms[0]
	}
	if !slices.Contains(k.algorithms, algorithm) && algorithm != k.public.Type() {
		return nil, fmt.Errorf("a key of type %s does not sign with %s", k.public.Type(), algorithm)
	}
	if k.provider.digests {
		return k.signDigest(rand, data, algorithm)
	}
	wire, err := k.provider.request(ssh.Marshal(struct {
		Type      byte
		Key, Data []byte
		Algorithm string
		Compat    uint32
	}{agentSign, k.public.Marshal(), data, algorithm, 0}))
	if err != nil {
		return nil, err
	}
	return readSignature(wire, algorithm)
}
