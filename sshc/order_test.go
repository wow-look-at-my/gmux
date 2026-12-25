package sshc

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

func TestCertificatesComeBeforeTheKeysNoConfigNames(t *testing.T) {
	key := func(kind string) ssh.PublicKey { return bare{kind} }
	cert := func(kind string, options, extensions map[string]string) ssh.PublicKey {
		return &ssh.Certificate{Key: key(kind), Permissions: ssh.Permissions{CriticalOptions: options, Extensions: extensions}}
	}
	yes := func(name string) map[string]string { return map[string]string{name: ""} }
	ids := ranked([]*identity{
		{path: "plain", public: key(ssh.KeyAlgoED25519)},
		{path: "named", public: key(ssh.KeyAlgoED25519), named: true},
		{path: "locked"},
		{path: "with a PIN", public: cert(ssh.KeyAlgoSKED25519, yes("verify-required"), nil)},
		{path: "certificate", public: cert(ssh.KeyAlgoED25519, yes("verify-required"), nil)},
		{path: "with no touch", public: cert(ssh.KeyAlgoSKED25519, nil, yes("no-touch-required"))},
		{path: "with a touch", public: cert(ssh.KeyAlgoSKED25519, nil, nil)},
	})
	var paths []string
	for _, id := range ids {
		paths = append(paths, id.path)
	}
	assert.Equal(t, []string{"with no touch", "named", "certificate", "with a touch", "with a PIN", "plain", "locked"}, paths)
}

// bare is a key that has a kind and nothing else.
type bare struct{ kind string }

func (b bare) Type() string                        { return b.kind }
func (b bare) Marshal() []byte                     { return []byte(b.kind) }
func (b bare) Verify([]byte, *ssh.Signature) error { return nil }

func TestAWholeListOfHostKeyAlgorithmsKeepsItsOrder(t *testing.T) {
	sshd := sshtest.Start(t)
	known := keep(t, "box "+read(t, filepath.Join(sshd.Dir, "host.pub")))
	for value, first := range map[string]string{
		"rsa-sha2-512,ssh-ed25519": ssh.KeyAlgoRSASHA512,
		"^rsa-sha2-512":            ssh.CertAlgoED25519v01,
		"-ssh-ed25519-cert*":       ssh.KeyAlgoED25519,
	} {
		conf, err := sshconf.Resolve(t.Context(), []string{"-F", "none", "-o", "UserKnownHostsFile=" + known, "-o", "HostKeyAlgorithms=" + value}, "box")
		require.NoError(t, err)
		h, err := (&signIn{ctx: t.Context(), conf: conf, o: Options{Logf: t.Logf}}).hostKeys()
		require.NoError(t, err)
		names, err := h.algorithms()
		require.NoError(t, err)
		assert.Equal(t, first, names[0], value)
	}
}
