package sshhelper

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

const library = "/lib/token.so"

const oldKind = pkcs11Helper + "-old"

// token has a key of each type. The older helper has no Ed25519.
func token(t *testing.T, kind string) (keys [][]byte) {
	t.Helper()
	big, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keys = append(keys, pkcs8(t, big))
	for _, curve := range []elliptic.Curve{elliptic.P256(), elliptic.P384(), elliptic.P521()} {
		key, err := ecdsa.GenerateKey(curve, rand.Reader)
		require.NoError(t, err)
		keys = append(keys, pkcs8(t, key))
	}
	if kind == pkcs11Helper {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		keys = append(keys, pkcs8(t, key))
	}
	return keys
}

// probe is the request that tells both helpers apart, and add the one for a library.
func probe() string {
	return sent([]byte{13}, str(joined(str("ssh-ed25519"), str(make([]byte, 32)))), str(""), num(0))
}

func add(pin string) string { return sent([]byte{20}, str(library), str(pin)) }

// opening is what the helper reads until it has listed its keys.
func opening(kind string) []string {
	lines := []string{started("-v"), probe()}
	if kind == pkcs11Helper {
		lines = append(lines, started("-v"))
	}
	return append(lines, add(""))
}

func open(t *testing.T, helper string) *Provider {
	t.Helper()
	p, err := OpenProvider(t.Context(), library, PKCS11Options{Helper: helper})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestTheKeysOfATokenSignThroughBothHelpers(t *testing.T) {
	for _, kind := range []string{pkcs11Helper, oldKind} {
		t.Run(kind, func(t *testing.T) {
			keys := token(t, kind)
			helper, log := use(t, plan{Kind: kind, Keys: keys})
			p := open(t, helper)
			require.Len(t, p.Signers(), len(keys))
			assert.Empty(t, p.Skipped())
			assert.Equal(t, opening(kind), log.lines())

			data := []byte("the data")
			for i, signer := range p.Signers() {
				able, ok := signer.(ssh.MultiAlgorithmSigner)
				require.True(t, ok)
				type_ := signer.PublicKey().Type()
				want := []string{type_}
				if i == 0 {
					want = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
				}
				assert.Equal(t, want, able.Algorithms())
				sig, err := signer.Sign(rand.Reader, data)
				require.NoError(t, err, type_)
				assert.Equal(t, want[0], sig.Format, "the algorithm of a caller that names none")
				for _, algorithm := range append(want, type_) {
					sig, err := able.SignWithAlgorithm(rand.Reader, data, algorithm)
					require.NoError(t, err, algorithm)
					assert.Equal(t, algorithm, sig.Format)
					require.NoError(t, signer.PublicKey().Verify(data, sig), algorithm)
				}
				_, err = able.SignWithAlgorithm(rand.Reader, data, ssh.KeyAlgoSKED25519)
				require.ErrorContains(t, err, "does not sign with")
			}
			require.NoError(t, p.Close())
			require.NoError(t, p.Close())
			_, err := p.Signers()[0].Sign(rand.Reader, data)
			require.ErrorContains(t, err, "is closed")
		})
	}
}

func TestTheRequestToSignHasTheDataOrItsDigest(t *testing.T) {
	data := []byte("the data")
	digest := sha256.Sum256(data)
	for _, kind := range []string{pkcs11Helper, oldKind} {
		helper, log := use(t, plan{Kind: kind, Keys: token(t, kind)})
		p := open(t, helper)
		want := opening(kind)
		for _, signer := range p.Signers()[:2] {
			algorithm := signer.PublicKey().Type()
			info := ""
			if algorithm == ssh.KeyAlgoRSA {
				algorithm = ssh.KeyAlgoRSASHA256
				info = "\x30\x31\x30\x0d\x06\x09\x60\x86\x48\x01\x65\x03\x04\x02\x01\x05\x00\x04\x20"
			}
			_, err := signer.(ssh.AlgorithmSigner).SignWithAlgorithm(rand.Reader, data, algorithm)
			require.NoError(t, err)
			blob := signer.PublicKey().Marshal()
			if kind == oldKind {
				want = append(want, sent([]byte{13}, str(blob), str(joined([]byte(info), digest[:])), num(0)))
			} else {
				want = append(want, sent([]byte{13}, str(blob), str(data), str(algorithm), num(0)))
			}
		}
		assert.Equal(t, want, log.lines(), kind)
	}
}

func TestATokenThatWantsItsPINGetsItInAHelperOfItsOwn(t *testing.T) {
	for _, code := range []uint32{pkcs11NoKeys, pkcs11WantsPIN} {
		for _, kind := range []string{pkcs11Helper, oldKind} {
			helper, log := use(t, plan{Kind: kind, Keys: token(t, kind)[:2], PIN: "1234", Code: code})
			var prompts []string
			p, err := OpenProvider(t.Context(), library, PKCS11Options{Helper: helper,
				PIN: func(_ context.Context, prompt string) (string, error) {
					prompts = append(prompts, prompt)
					return "1234", nil
				}})
			require.NoError(t, err, kind)
			assert.Equal(t, []string{"Enter PIN for '/lib/token.so': "}, prompts)
			assert.Equal(t, append(opening(kind), started("-v"), add("1234")), log.lines(), kind)
			sig, err := p.Signers()[1].Sign(rand.Reader, []byte("the data"))
			require.NoError(t, err, kind)
			require.NoError(t, p.Signers()[1].PublicKey().Verify([]byte("the data"), sig))
			require.NoError(t, p.Close())
		}
	}
}

func TestALibraryThatDoesNotOpenIsAnError(t *testing.T) {
	asked := 0
	try := func(code uint32, pin string, failure error) error {
		helper, _ := use(t, plan{Kind: oldKind, Keys: token(t, oldKind)[1:2], PIN: "1234", Code: code})
		o := PKCS11Options{Helper: helper}
		if pin != "" || failure != nil {
			o.PIN = func(context.Context, string) (string, error) { asked++; return pin, failure }
		}
		_, err := OpenProvider(t.Context(), library, o)
		return err
	}
	require.ErrorIs(t, try(pkcs11NoKeys, "", nil), addFailure(pkcs11NoKeys))
	require.ErrorIs(t, try(pkcs11NoKeys, "0000", nil), addFailure(pkcs11NoKeys))
	left := errors.New("the user left")
	require.ErrorIs(t, try(pkcs11WantsPIN, "", left), left)
	assert.Equal(t, 2, asked)
	for code, says := range map[uint32]string{pkcs11Generic: "does not load", pkcs11LoginFailed: "refuses the PIN",
		pkcs11NoSlots: "no slot", pkcs11Locked: "is locked", 77: "error 77"} {
		require.ErrorContains(t, try(code, "1234", nil), says)
	}
	assert.Equal(t, 2, asked, "a PIN helps with none of these")
}

func TestTheOldHelperSignsNoEd25519(t *testing.T) {
	_, signer := newSigner(t)
	key := digestKey{&tokenKey{public: signer.PublicKey()}}
	assert.NotNil(t, key.Public())
	_, err := key.Sign(rand.Reader, []byte("the data"), crypto.Hash(0))
	require.ErrorContains(t, err, "ssh-ed25519")
}

func TestACertificateOfATokenSignsWithItsKey(t *testing.T) {
	key, signer := newSigner(t)
	cert := certify(t, signer.PublicKey())
	helper, log := use(t, plan{Kind: pkcs11Helper, Keys: [][]byte{pkcs8(t, key)},
		Certs: [][]byte{cert.Marshal(), str("ssh-unknown"), newSKKey(t, ssh.KeyAlgoSKED25519, 0).public}})
	p := open(t, helper)
	require.Len(t, p.Signers(), 2)
	require.Len(t, p.Skipped(), 2, "a key nothing here can use is named")
	assert.ErrorContains(t, p.Skipped()[1], "a key of type sk-ssh-ed25519@openssh.com")
	assert.Equal(t, cert.Marshal(), p.Signers()[1].PublicKey().Marshal())
	sig, err := p.Signers()[1].Sign(rand.Reader, []byte("the data"))
	require.NoError(t, err)
	require.NoError(t, cert.Verify([]byte("the data"), sig))
	assert.Equal(t, sent([]byte{13}, str(signer.PublicKey().Marshal()), str("the data"), str("ssh-ed25519"), num(0)),
		log.lines()[4], "the request has the key and not the certificate")
}

func TestAHelperThatEndsClosesTheProvider(t *testing.T) {
	helper, _ := use(t, plan{Kind: pkcs11Helper, Fate: "die"})
	_, err := OpenProvider(t.Context(), library, PKCS11Options{Helper: helper})
	require.ErrorContains(t, err, "the fake helper is broken")

	helper, _ = use(t, plan{Kind: pkcs11Helper, Keys: token(t, pkcs11Helper)[1:2]})
	ctx, cancel := context.WithCancel(t.Context())
	p, err := OpenProvider(ctx, library, PKCS11Options{Helper: helper})
	require.NoError(t, err)
	cancel()
	select {
	case <-p.helper.ended:
	case <-time.After(endWait):
		assert.Fail(t, "the helper outlived its context")
	}
	_, err = p.Signers()[0].Sign(rand.Reader, []byte("the data"))
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, p.Close())
}

func TestAnAnswerOutOfPlaceIsAnError(t *testing.T) {
	for name, c := range map[string]struct {
		answer []byte
		says   string
	}{
		"to the first request": {[]byte{99}, "unknown type 99"},
		"an empty message":     {[]byte{}, "a message of 0 bytes"},
	} {
		helper, _ := use(t, plan{Kind: pkcs11Helper, Answer: c.answer})
		_, err := OpenProvider(t.Context(), library, PKCS11Options{Helper: helper})
		require.ErrorContains(t, err, c.says, name)
	}
	p := &Provider{library: library}
	require.ErrorContains(t, p.list(joined(num(1), str("ssh-unknown"), str("label"))), "none to sign with")
	require.Error(t, p.list(num(1)))
	require.Error(t, p.list(nil))
}

func TestATokenThatRefusesKeepsItsProvider(t *testing.T) {
	helper, _ := use(t, plan{Kind: pkcs11Helper, Keys: token(t, pkcs11Helper)[1:2]})
	p := open(t, helper)
	_, other := newSigner(t)
	stranger := &tokenKey{provider: p, public: other.PublicKey(), algorithms: []string{ssh.KeyAlgoED25519}}
	_, err := stranger.Sign(rand.Reader, []byte("the data"))
	require.ErrorContains(t, err, "the token did not sign")
	_, err = p.Signers()[0].Sign(rand.Reader, []byte("the data"))
	require.NoError(t, err)
}
