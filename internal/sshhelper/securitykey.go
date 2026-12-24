// securitykey.go signs with a security key through ssh-sk-helper.

package sshhelper

import (
	"context"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/ssh"
)

const (
	// skVersion is what every release with an ssh-sk-helper speaks.
	skVersion = 5
	// The types of a message.
	skError = 0
	skSign  = 1
	// skLogLevel asks the helper to say errors and nothing less.
	skLogLevel = 2

	// The flags of a key: it wants a touch, and it wants a PIN.
	skUserPresence     = 0x01
	skUserVerification = 0x04

	// internalProvider is the USB support the helper has built in.
	internalProvider = "internal"
)

// SecurityKeyOptions says how a security key is reached.
type SecurityKeyOptions struct {
	// Helper is the path of ssh-sk-helper. Empty is what Find returns.
	Helper string
	// Provider is the library that talks to the key. Empty is the support built into the helper.
	Provider string
	// PIN asks the user for the PIN of the key.
	PIN func(ctx context.Context) (string, error)
	// Notify tells the user to touch the key. done takes the text away.
	Notify func(text string) (done func())
}

// skFailure is the answer of a helper that did not sign: an error number of ssh, without its sign.
type skFailure uint32

const (
	skInvalidFormat      skFailure = 4
	skWrongPassphrase    skFailure = 43
	skUnsupportedFeature skFailure = 59
	skDeviceNotFound     skFailure = 60
)

func (f skFailure) Error() string {
	switch f {
	case skInvalidFormat:
		return "the security key or its provider failed"
	case skWrongPassphrase:
		return "the security key wants its PIN"
	case skUnsupportedFeature:
		return "the security key does not have a feature the key needs"
	case skDeviceNotFound:
		return "no security key that holds this key is connected"
	}
	return fmt.Sprintf("ssh error %d", uint32(f))
}

// securityKey is the signer of one key file.
type securityKey struct {
	*keyHandle
	ctx     context.Context
	path    string
	options SecurityKeyOptions
}

// NewSecurityKey reads a private key file that holds a security key handle. passphrase opens an encrypted file.
// Each signature starts the helper, which ends when ctx is done.
func NewSecurityKey(ctx context.Context, file, passphrase []byte, o SecurityKeyOptions) (ssh.AlgorithmSigner, error) {
	key, err := readKeyFile(ctx, file, passphrase)
	if err != nil {
		return nil, err
	}
	path, err := located(o.Helper, securityKeyHelper)
	if err != nil {
		return nil, err
	}
	if o.Provider == "" {
		o.Provider = internalProvider
	}
	return &securityKey{keyHandle: key, ctx: ctx, path: path, options: o}, nil
}

func (k *securityKey) PublicKey() ssh.PublicKey { return k.public }

func (k *securityKey) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return k.SignWithAlgorithm(rand, data, "")
}

// SignWithAlgorithm signs data. A security key has only the algorithm of its type.
func (k *securityKey) SignWithAlgorithm(_ io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	if algorithm != "" && algorithm != k.public.Type() {
		return nil, fmt.Errorf("a key of type %s does not sign with %s", k.public.Type(), algorithm)
	}
	sig, err := k.touch(data, "")
	if !k.wantsPIN(err) {
		return sig, err
	}
	pin, asked := k.options.PIN(k.ctx)
	if asked != nil {
		return nil, fmt.Errorf("the PIN of the security key: %w", asked)
	}
	return k.touch(data, pin)
}

// wantsPIN reports whether a request with no PIN is worth one more with it.
func (k *securityKey) wantsPIN(err error) bool {
	var failed skFailure
	if k.options.PIN == nil || !errors.As(err, &failed) {
		return false
	}
	// A provider can report a missing PIN as a plain failure.
	return failed == skWrongPassphrase || failed == skInvalidFormat && k.flags&skUserVerification != 0
}

// touch asks for one signature, with the user told to touch the key if the key wants that.
func (k *securityKey) touch(data []byte, pin string) (*ssh.Signature, error) {
	if k.options.Notify != nil && k.flags&skUserPresence != 0 {
		done := k.options.Notify(fmt.Sprintf("Confirm user presence for key %s %s", skNames[k.public.Type()],
			ssh.FingerprintSHA256(k.public)))
		if done != nil {
			defer done()
		}
	}
	return k.request(data, pin)
}

// skNames are the names ssh shows the types by.
var skNames = map[string]string{
	ssh.KeyAlgoSKED25519: "ED25519-SK", ssh.KeyAlgoSKECDSA256: "ECDSA-SK", ssh.KeyAlgoSKECDSA384: "ECDSA384-SK",
}

// request runs the helper for one signature.
func (k *securityKey) request(data []byte, pin string) (*ssh.Signature, error) {
	p, err := start(k.ctx, k.path, nil)
	if err != nil {
		return nil, err
	}
	answer, err := p.ask(ssh.Marshal(struct {
		Version     byte
		Type        uint32
		LogToStderr bool
		LogLevel    uint32
		Key         []byte
		Provider    string
		Data        []byte
		Algorithm   string
		Compat      uint32
		PIN         string
	}{skVersion, skSign, true, skLogLevel, k.private, k.options.Provider, data, "", 0, pin}))
	if err != nil {
		return nil, err
	}
	var a struct {
		Version byte
		Type    uint32
		Body    []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(answer, &a); err != nil {
		return nil, p.unreadable(err)
	}
	if a.Version != skVersion {
		return nil, p.fail(fmt.Errorf("the helper speaks version %d, not %d", a.Version, skVersion))
	}
	switch a.Type {
	case skSign:
		var body struct{ Signature []byte }
		if err := ssh.Unmarshal(a.Body, &body); err != nil {
			return nil, p.unreadable(err)
		}
		sig, err := readSignature(body.Signature, k.public.Type())
		if err != nil {
			return nil, p.fail(err)
		}
		if err := p.end(); err != nil {
			return nil, p.explain(err)
		}
		return sig, nil
	case skError:
		var body struct{ Code uint32 }
		if err := ssh.Unmarshal(a.Body, &body); err != nil {
			return nil, p.unreadable(err)
		}
		return nil, p.fail(skFailure(body.Code))
	}
	return nil, p.fail(fmt.Errorf("an answer of the unknown type %d", a.Type))
}

// readSignature reads a signature as ssh sends it, and checks that it is of the algorithm asked for.
func readSignature(wire []byte, algorithm string) (*ssh.Signature, error) {
	var sig ssh.Signature
	if err := ssh.Unmarshal(wire, &sig); err != nil {
		return nil, fmt.Errorf("the signature: %w", err)
	}
	if sig.Format != algorithm {
		return nil, fmt.Errorf("a signature of %q, not of %s", sig.Format, algorithm)
	}
	return &sig, nil
}
