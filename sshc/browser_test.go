package sshc

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// browserAgent has a security key, and signs with it as a web browser does.
type browserAgent struct {
	agent.Agent
	device *ecdsa.PrivateKey
	key    ssh.PublicKey
}

func newBrowserAgent(t *testing.T) *browserAgent {
	device, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	point, err := device.PublicKey.Bytes()
	require.NoError(t, err)
	key, err := ssh.ParsePublicKey(ssh.Marshal(struct {
		Kind, Curve string
		Point       []byte
		Application string
	}{ssh.KeyAlgoSKECDSA384, "nistp384", point, "example.com"}))
	require.NoError(t, err)
	return &browserAgent{agent.NewKeyring(), device, key}
}

func (b *browserAgent) List() ([]*agent.Key, error) {
	return []*agent.Key{{Format: b.key.Type(), Blob: b.key.Marshal()}}, nil
}

func (b *browserAgent) Sign(_ ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	const origin = "https://example.com"
	page, err := json.Marshal(struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Origin    string `json:"origin"`
	}{"webauthn.get", base64.RawURLEncoding.EncodeToString(data), origin})
	if err != nil {
		return nil, err
	}
	application, digest := sha256.Sum256([]byte("example.com")), sha256.Sum256(page)
	signed := append(binary.BigEndian.AppendUint32(append(application[:], 1), 7), digest[:]...)
	sum := sha512.Sum384(signed)
	r, s, err := ecdsa.Sign(rand.Reader, b.device, sum[:])
	return &ssh.Signature{
		Format: ssh.KeyAlgoWebAuthnSKECDSA384,
		Blob:   ssh.Marshal(struct{ R, S *big.Int }{r, s}),
		Rest: ssh.Marshal(struct {
			Flags      byte
			Counter    uint32
			Origin     string
			Page       []byte
			Extensions string
		}{1, 7, origin, page, ""}),
	}, err
}

func TestASignatureOfABrowserSignsIn(t *testing.T) {
	config := &ssh.ServerConfig{
		PublicKeyAuthAlgorithms: []string{ssh.KeyAlgoSKECDSA384, ssh.KeyAlgoWebAuthnSKECDSA384},
		PublicKeyCallback:       func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil },
	}
	signer, _ := made(t, "mldsa44_ed25519")
	config.AddHostKey(signer)
	to := fmt.Sprintf(
		"Host t\nHostName 127.0.0.1\nPort %d\nUser me\nStrictHostKeyChecking no\nUserKnownHostsFile /dev/null\nIdentityAgent %s\nIdentityFile none\n",
		host(t, config, nil), serve(t, newBrowserAgent(t)))
	_, err := dial(t, keep(t, to), "t", Options{})
	require.NoError(t, err)
	// The name of the format alone lets no key sign in, as for ssh.
	_, err = dial(t, keep(t, to+"PubkeyAcceptedAlgorithms webauthn-*\n"), "t", Options{})
	kindIs(t, err, Auth)
}
