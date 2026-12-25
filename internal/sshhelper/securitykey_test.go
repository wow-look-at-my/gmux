package sshhelper

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// skKey is a security key of the tests: the private key of the device, and the key as the messages have it.
type skKey struct {
	device any
	// public is the public key as ssh writes it, and private what ssh-sk-helper gets.
	public, private []byte
}

func newSKKey(t *testing.T, kind string, flags byte) skKey {
	t.Helper()
	var k skKey
	curve, name := elliptic.P256(), "nistp256"
	switch kind {
	case ssh.KeyAlgoSKED25519:
		public, device, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		k.device = device
		k.public = joined(str(kind), str([]byte(public)), str("ssh:"))
	case ssh.KeyAlgoSKECDSA384:
		curve, name = elliptic.P384(), "nistp384"
		fallthrough
	default:
		device, err := ecdsa.GenerateKey(curve, rand.Reader)
		require.NoError(t, err)
		k.device = device
		point, err := device.PublicKey.Bytes()
		require.NoError(t, err)
		k.public = joined(str(kind), str(name), str(point), str("ssh:"))
	}
	k.private = joined(k.public, []byte{flags}, str("a key handle"), str(""))
	return k
}

// parsed is the key out of a key file.
func (k skKey) parsed(t *testing.T) *ssh.SKPrivateKey {
	t.Helper()
	key, err := ssh.ParseRawPrivateKey(keyFile(k.public, k.private))
	require.NoError(t, err)
	return key.(*ssh.SKPrivateKey)
}

func keyFile(public, private []byte) []byte {
	block := joined(num(9), num(9), private, str("comment"))
	for pad := byte(1); len(block)%8 != 0; pad++ {
		block = append(block, pad)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: joined([]byte("openssh-key-v1\x00"),
		str("none"), str("none"), str(""), num(1), str(public), str(block))})
}

// request is the message for one signature.
func (k skKey) request(provider, data, pin string) string {
	return sent([]byte{5}, num(1), []byte{1}, num(2), str(k.private), str(provider), str(data), str(""), num(0), str(pin))
}

func TestASecurityKeySignsWithItsFlagsAndCounter(t *testing.T) {
	for kind, name := range map[string]string{
		ssh.KeyAlgoSKED25519: "ED25519-SK", ssh.KeyAlgoSKECDSA256: "ECDSA-SK", ssh.KeyAlgoSKECDSA384: "ECDSA384-SK",
	} {
		t.Run(kind, func(t *testing.T) {
			key := newSKKey(t, kind, skUserPresence)
			helper, log := use(t, plan{Kind: securityKeyHelper, Keys: [][]byte{pkcs8(t, key.device)}})
			var shown []string
			signer, err := NewSecurityKey(t.Context(), key.parsed(t), SecurityKeyOptions{
				Helper: helper,
				PIN: func(context.Context) (string, error) {
					return "", errors.New("no PIN was needed")
				},
				Notify: func(text string) func() {
					shown = append(shown, text)
					return func() { shown = append(shown, "done") }
				},
			})
			require.NoError(t, err)
			assert.Equal(t, key.public, signer.PublicKey().Marshal())

			sig, err := signer.Sign(rand.Reader, []byte("the data"))
			require.NoError(t, err)
			assert.Equal(t, kind, sig.Format)
			assert.Equal(t, []byte{1, 0, 0, 0, 7}, sig.Rest, "the flags and the counter")
			require.NoError(t, signer.PublicKey().Verify([]byte("the data"), sig))
			assert.Equal(t, []string{started(), key.request("internal", "the data", "")}, log.lines())
			assert.Equal(t, []string{"Confirm user presence for key " + name + " " +
				ssh.FingerprintSHA256(signer.PublicKey()), "done"}, shown)

			_, err = signer.SignWithAlgorithm(rand.Reader, []byte("the data"), kind)
			require.NoError(t, err)
			_, err = signer.SignWithAlgorithm(rand.Reader, []byte("the data"), ssh.KeyAlgoED25519)
			require.ErrorContains(t, err, "does not sign with ssh-ed25519")
		})
	}
}

func TestAKeyThatWantsNoTouchTellsTheUserNothing(t *testing.T) {
	key := newSKKey(t, ssh.KeyAlgoSKED25519, 0)
	helper, _ := use(t, plan{Kind: securityKeyHelper, Keys: [][]byte{pkcs8(t, key.device)}})
	signer, err := NewSecurityKey(t.Context(), key.parsed(t), SecurityKeyOptions{Helper: helper,
		Notify: func(text string) func() {
			assert.Fail(t, "the user was told", text)
			return nil
		}})
	require.NoError(t, err)
	_, err = signer.Sign(rand.Reader, []byte("the data"))
	require.NoError(t, err)
}

func TestARequestIsSentAgainWithThePIN(t *testing.T) {
	for name, c := range map[string]struct {
		flags byte
		code  uint32
		asked int
	}{
		"the helper says the passphrase is wrong":            {skUserPresence, 43, 1},
		"the key wants a PIN and the provider fails":         {skUserPresence | skUserVerification, 4, 1},
		"the provider fails for a key that wants no PIN":     {skUserPresence, 4, 0},
		"the key wants a PIN and no security key is present": {skUserPresence | skUserVerification, 60, 0},
	} {
		t.Run(name, func(t *testing.T) {
			key := newSKKey(t, ssh.KeyAlgoSKED25519, c.flags)
			helper, log := use(t, plan{Kind: securityKeyHelper, Keys: [][]byte{pkcs8(t, key.device)}, PIN: "1234", Code: c.code})
			asked, notes := 0, 0
			signer, err := NewSecurityKey(t.Context(), key.parsed(t), SecurityKeyOptions{Helper: helper,
				Provider: "/lib/provider.so",
				PIN:      func(context.Context) (string, error) { asked++; return "1234", nil },
				Notify:   func(string) func() { notes++; return nil }})
			require.NoError(t, err)
			sig, err := signer.Sign(rand.Reader, []byte("the data"))
			assert.Equal(t, c.asked, asked)
			assert.Equal(t, 1+c.asked, notes)
			lines := []string{started(), key.request("/lib/provider.so", "the data", "")}
			if c.asked == 0 {
				require.ErrorIs(t, err, skFailure(c.code))
			} else {
				require.NoError(t, err)
				require.NoError(t, signer.PublicKey().Verify([]byte("the data"), sig))
				lines = append(lines, started(), key.request("/lib/provider.so", "the data", "1234"))
			}
			assert.Equal(t, lines, log.lines())
		})
	}
}

func TestAPINThatIsNotThereOrWrongEndsTheSignature(t *testing.T) {
	key := newSKKey(t, ssh.KeyAlgoSKED25519, skUserPresence)
	helper, log := use(t, plan{Kind: securityKeyHelper, Keys: [][]byte{pkcs8(t, key.device)}, PIN: "1234", Code: 43})
	sign := func(pin func(context.Context) (string, error)) error {
		signer, err := NewSecurityKey(t.Context(), key.parsed(t), SecurityKeyOptions{Helper: helper, PIN: pin})
		require.NoError(t, err)
		_, err = signer.Sign(rand.Reader, []byte("the data"))
		return err
	}
	require.ErrorIs(t, sign(nil), skWrongPassphrase)
	left := errors.New("the user left")
	require.ErrorIs(t, sign(func(context.Context) (string, error) { return "", left }), left)
	require.ErrorIs(t, sign(func(context.Context) (string, error) { return "0000", nil }), skWrongPassphrase)
	assert.Len(t, log.lines(), 8, "a wrong PIN is not asked for a second time")
}

func TestAnAnswerThatIsNoSignatureIsAnError(t *testing.T) {
	key := newSKKey(t, ssh.KeyAlgoSKED25519, 0)
	for name, c := range map[string]struct {
		answer []byte
		says   string
	}{
		"another version":   {joined([]byte{4}, num(1), str("")), "the helper speaks version 4, not 5"},
		"another type":      {joined([]byte{5}, num(2), str("")), "unknown type 2"},
		"a short answer":    {[]byte{5, 0}, "not readable"},
		"no body":           {joined([]byte{5}, num(1)), "not readable"},
		"no code":           {joined([]byte{5}, num(0)), "not readable"},
		"no signature":      {joined([]byte{5}, num(1), str("")), "the signature"},
		"another algorithm": {joined([]byte{5}, num(1), str(joined(str("ssh-ed25519"), str("x")))), "not of sk-ssh-ed25519"},
		"an unknown code":   {joined([]byte{5}, num(0), num(99)), "ssh error 99"},
		"no feature":        {joined([]byte{5}, num(0), num(59)), "does not have a feature"},
	} {
		t.Run(name, func(t *testing.T) {
			helper, _ := use(t, plan{Kind: securityKeyHelper, Answer: c.answer})
			signer, err := NewSecurityKey(t.Context(), key.parsed(t), SecurityKeyOptions{Helper: helper})
			require.NoError(t, err)
			_, err = signer.Sign(rand.Reader, []byte("the data"))
			require.ErrorContains(t, err, c.says)
		})
	}
}

func TestAHelperThatDiesSaysWhy(t *testing.T) {
	key := newSKKey(t, ssh.KeyAlgoSKED25519, 0)
	helper, _ := use(t, plan{Kind: securityKeyHelper, Fate: "die"})
	signer, err := NewSecurityKey(t.Context(), key.parsed(t), SecurityKeyOptions{Helper: helper})
	require.NoError(t, err)
	_, err = signer.Sign(rand.Reader, []byte("the data"))
	require.ErrorContains(t, err, "the helper ended before it answered: exit status 255: the fake helper is broken")

	signer, err = NewSecurityKey(t.Context(), key.parsed(t), SecurityKeyOptions{Helper: "/nonexistent/helper"})
	require.NoError(t, err)
	_, err = signer.Sign(rand.Reader, []byte("the data"))
	require.ErrorContains(t, err, "/nonexistent/helper")
}

func TestAHelperEndsWithTheContext(t *testing.T) {
	key := newSKKey(t, ssh.KeyAlgoSKED25519, 0)
	helper, _ := use(t, plan{Kind: securityKeyHelper, Fate: "hang"})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	signer, err := NewSecurityKey(ctx, key.parsed(t), SecurityKeyOptions{Helper: helper})
	require.NoError(t, err)
	begun := time.Now()
	_, err = signer.Sign(rand.Reader, []byte("the data"))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(begun), endWait, "the helper was ended, and not waited for")
}
