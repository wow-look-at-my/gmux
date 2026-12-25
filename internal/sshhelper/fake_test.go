// fake_test.go holds the helper side of the protocols, as the C source has it. The test binary is the helper: it plays
// one when planVariable is set.

package sshhelper

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	_ "crypto/sha512"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

const planVariable = "SSHHELPER_TEST_PLAN"

// plan says which helper the test binary plays, and how.
type plan struct {
	// Kind is the name of the helper.
	Kind string
	// Dir gets what the helper read.
	Dir string
	// Keys are the private keys it has. Certs are certificates to list after them.
	Keys, Certs [][]byte
	// PIN is what the token or the security key wants. Code is the error without it.
	PIN  string
	Code uint32
	// Answer is sent in place of any answer. Fate is "die", "hang" or empty.
	Answer []byte
	Fate   string
}

// use makes the test binary play p, and returns its path.
func use(t *testing.T, p plan) (helper string, log *journal) {
	t.Helper()
	p.Dir = t.TempDir()
	text, err := json.Marshal(p)
	require.NoError(t, err)
	t.Setenv(planVariable, string(text))
	helper, err = os.Executable()
	require.NoError(t, err)
	return helper, &journal{t: t, path: filepath.Join(p.Dir, "journal")}
}

// journal is what the helper read. It has a line for each start, with the arguments, and one for each message.
type journal struct {
	t    *testing.T
	path string
}

func (j *journal) lines() []string {
	j.t.Helper()
	text, err := os.ReadFile(j.path)
	require.NoError(j.t, err)
	return strings.Split(strings.TrimSpace(string(text)), "\n")
}

// started is the line of a start, and sent the line of a message with its length.
func started(args ...string) string { return fmt.Sprintf("start leader=true %q", args) }

func sent(message ...[]byte) string { return hex.EncodeToString(str(bytes.Join(message, nil))) }

// str and num are a string and a number as ssh writes them.
func str[T string | []byte](s T) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(s))), s...)
}

func num(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }

func pkcs8(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return der
}

func TestMain(m *testing.M) {
	text := os.Getenv(planVariable)
	if text == "" {
		os.Exit(m.Run())
	}
	var p plan
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := p.play(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(255)
	}
	os.Exit(0)
}

func (p *plan) play() error {
	sid, err := unix.Getsid(0)
	if err != nil {
		return err
	}
	p.note(fmt.Sprintf("start leader=%t %q", sid == os.Getpid(), os.Args[1:]))
	for {
		message, err := p.read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch p.Fate {
		case "die":
			return errors.New("the fake helper is broken")
		case "hang":
			time.Sleep(time.Hour)
		}
		answer := p.Answer
		if answer == nil {
			if answer, err = p.answer(message); err != nil {
				return err
			}
		}
		if _, err := os.Stdout.Write(str(answer)); err != nil {
			return err
		}
		if !strings.HasPrefix(p.Kind, pkcs11Helper) {
			return nil
		}
	}
}

func (p *plan) note(line string) {
	f, err := os.OpenFile(filepath.Join(p.Dir, "journal"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = fmt.Fprintln(f, line)
	}
	if err != nil {
		panic(err)
	}
	f.Close()
}

func (p *plan) read() ([]byte, error) {
	size := make([]byte, 4)
	if _, err := io.ReadFull(os.Stdin, size); err != nil {
		return nil, err
	}
	message := make([]byte, binary.BigEndian.Uint32(size))
	_, err := io.ReadFull(os.Stdin, message)
	p.note(hex.EncodeToString(size) + hex.EncodeToString(message))
	return message, err
}

func (p *plan) answer(message []byte) ([]byte, error) {
	switch p.Kind {
	case securityKeyHelper:
		return p.answerSecurityKey(message)
	case keysignHelper:
		return p.answerKeysign(message)
	}
	return p.answerPKCS11(message)
}

// answerSecurityKey signs as a security key does: over the hashes of the application and of the data, with the flags
// and the counter between them.
func (p *plan) answerSecurityKey(message []byte) ([]byte, error) {
	var r struct {
		Version   byte
		Type      uint32
		Stderr    bool
		Level     uint32
		Key       []byte
		Provider  string
		Data      []byte
		Algorithm string
		Compat    uint32
		PIN       string
		Trailing  []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(message, &r); err != nil {
		return nil, err
	}
	if r.Version != 5 || r.Type != 1 || len(r.Trailing) != 0 {
		return nil, fmt.Errorf("a request of version %d and type %d", r.Version, r.Type)
	}
	if p.PIN != r.PIN {
		return joined([]byte{5}, num(0), num(p.Code)), nil
	}
	key, err := x509.ParsePKCS8PrivateKey(p.Keys[0])
	if err != nil {
		return nil, err
	}
	const flags, counter = 0x01, 7
	application, data := sha256.Sum256([]byte("ssh:")), sha256.Sum256(r.Data)
	signed := joined(application[:], []byte{flags}, num(counter), data[:])
	var kind string
	var blob []byte
	switch key := key.(type) {
	case ed25519.PrivateKey:
		kind, blob = ssh.KeyAlgoSKED25519, ed25519.Sign(key, signed)
	case *ecdsa.PrivateKey:
		hash := crypto.SHA256
		if kind = ssh.KeyAlgoSKECDSA256; key.Curve == elliptic.P384() {
			hash, kind = crypto.SHA384, ssh.KeyAlgoSKECDSA384
		}
		digest := hash.New()
		digest.Write(signed)
		x, y, err := ecdsa.Sign(rand.Reader, key, digest.Sum(nil))
		if err != nil {
			return nil, err
		}
		blob = ssh.Marshal(struct{ R, S *big.Int }{x, y})
	}
	return joined([]byte{5}, num(1), str(joined(str(kind), str(blob), []byte{flags}, num(counter)))), nil
}

func joined(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// answerKeysign signs with the host key, for a connection that is a later descriptor and has the address in the data.
func (p *plan) answerKeysign(message []byte) ([]byte, error) {
	var r struct {
		Version byte
		Socket  uint32
		Data    []byte
	}
	if err := ssh.Unmarshal(message, &r); err != nil {
		return nil, err
	}
	name, err := unix.Getsockname(int(r.Socket))
	if err != nil {
		return nil, fmt.Errorf("cannot get local name for fd: %w", err)
	}
	if own, ok := name.(*unix.SockaddrUnix); !ok || !strings.Contains(string(r.Data), own.Name) {
		return nil, errors.New("not a valid request")
	}
	key, err := x509.ParsePKCS8PrivateKey(p.Keys[0])
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, err
	}
	sig, err := signer.Sign(rand.Reader, r.Data)
	if err != nil {
		return nil, err
	}
	return joined([]byte{2}, str(ssh.Marshal(sig))), nil
}

// answerPKCS11 answers a request. An error ends the helper, as fatal does in C.
func (p *plan) answerPKCS11(message []byte) ([]byte, error) {
	switch message[0] {
	case 20:
		var r struct{ Library, PIN string }
		if err := ssh.Unmarshal(message[1:], &r); err != nil {
			return nil, err
		}
		if r.PIN != p.PIN {
			return joined([]byte{5}, num(p.Code)), nil
		}
		return p.listed()
	case 13:
		if strings.HasSuffix(p.Kind, "-old") {
			return p.signDigest(message[1:])
		}
		return p.signData(message[1:])
	}
	return nil, fmt.Errorf("Unknown message %d", message[0])
}

func (p *plan) listed() ([]byte, error) {
	list := joined([]byte{12}, num(uint32(len(p.Keys)+len(p.Certs))))
	for i := range p.Keys {
		_, signer, err := p.key(i)
		if err != nil {
			return nil, err
		}
		list = joined(list, str(signer.PublicKey().Marshal()), str(fmt.Sprintf("key %d", i)))
	}
	for _, cert := range p.Certs {
		list = joined(list, str(cert), str("certificate"))
	}
	return list, nil
}

func (p *plan) key(i int) (any, ssh.Signer, error) {
	key, err := x509.ParsePKCS8PrivateKey(p.Keys[i])
	if err != nil {
		return nil, nil, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	return key, signer, err
}

// held finds a key of the token. It is nil for a key the token does not have.
func (p *plan) held(blob []byte) (any, ssh.Signer) {
	for i := range p.Keys {
		if key, signer, err := p.key(i); err == nil && bytes.Equal(signer.PublicKey().Marshal(), blob) {
			return key, signer
		}
	}
	return nil, nil
}

func (p *plan) signDigest(body []byte) ([]byte, error) {
	var r struct {
		Key, Digest []byte
		Flags       uint32
		Discarded   []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	var sig []byte
	var err error
	switch key, _ := p.held(r.Key); key := key.(type) {
	case *rsa.PrivateKey:
		sig, err = rsa.SignPKCS1v15(rand.Reader, key, crypto.Hash(0), r.Digest)
	case *ecdsa.PrivateKey:
		sig, err = ecdsa.SignASN1(rand.Reader, key, r.Digest)
	default:
		return []byte{30}, nil
	}
	if err != nil {
		return []byte{30}, nil
	}
	return joined([]byte{14}, str(sig)), nil
}

func (p *plan) signData(body []byte) ([]byte, error) {
	var r struct {
		Key, Data []byte
		Algorithm string
		Compat    uint32
	}
	if err := ssh.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	_, signer := p.held(r.Key)
	able, ok := signer.(ssh.AlgorithmSigner)
	if !ok {
		return []byte{30}, nil
	}
	sig, err := able.SignWithAlgorithm(rand.Reader, r.Data, r.Algorithm)
	if err != nil {
		return []byte{30}, nil
	}
	return joined([]byte{14}, str(ssh.Marshal(sig))), nil
}
