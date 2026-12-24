// kex.go holds kexResult.

package wire

import (
	"crypto"
	"crypto/ecdh"
	_ "crypto/sha1"
	"crypto/sha256"
	_ "crypto/sha512"
	"errors"
	"fmt"
	"io"
	"math/big"

	"golang.org/x/crypto/ssh"
)

// kexResult is the outcome of a key exchange.
type kexResult struct {
	// H is the exchange hash, and K the shared secret as the hash takes it.
	H []byte
	K []byte

	// HostKey is the host key in H. Signature is what it made of H.
	HostKey   []byte
	Signature []byte

	// Hash makes H and the keys.
	Hash crypto.Hash

	// SessionID is the first H of the connection.
	SessionID []byte

	// proven says that the method itself proved who the host is, so there is no signature.
	proven bool
}

// handshakeMagics are the parts of the exchange hash that every method has.
type handshakeMagics struct {
	clientVersion, serverVersion []byte
	clientKexInit, serverKexInit []byte
}

// kexRun is one key exchange on a connection.
type kexRun struct {
	conn   packetConn
	rand   io.Reader
	magics *handshakeMagics
	// groupBits is the size a group exchange asks for.
	groupBits uint32
}

// kexAlgorithm is one key exchange method. The caller checks the host key and its signature.
type kexAlgorithm interface {
	Client(x *kexRun) (*kexResult, error)
}

// share is this side's half of a key agreement.
type share struct {
	public []byte
	// agree makes the shared secret from the host's half, as the exchange hash takes it.
	agree func(theirs []byte) ([]byte, error)
}

// startShare makes a new half.
type startShare func(rand io.Reader) (*share, error)

// kexShareMsg has this side's half. A number has the same form as a string.
type kexShareMsg struct {
	Share []byte `sshtype:"30|32"`
}

type kexReplyMsg struct {
	HostKey   []byte `sshtype:"31|33"`
	Share     []byte
	Signature []byte
}

// send sends a message under the number of the method.
func (x *kexRun) send(number byte, msg any) error {
	packet := ssh.Marshal(msg)
	packet[0] = number
	return x.conn.writePacket(packet)
}

// receive waits for the message with that number.
func (x *kexRun) receive(number byte, msg any) error {
	packet, err := x.conn.readPacket()
	if err != nil {
		return err
	}
	if packet[0] != number {
		return unexpectedMessageError(number, packet[0])
	}
	return ssh.Unmarshal(packet, msg)
}

// exchangeHash is H. The group is the part that only a group exchange has.
func (x *kexRun) exchangeHash(hash crypto.Hash, hostKey, group, mine, theirs, secret []byte) []byte {
	h := hash.New()
	for _, part := range [][]byte{
		x.magics.clientVersion, x.magics.serverVersion, x.magics.clientKexInit, x.magics.serverKexInit, hostKey,
	} {
		h.Write(wireString(part))
	}
	h.Write(group)
	h.Write(wireString(mine))
	h.Write(wireString(theirs))
	h.Write(secret)
	return h.Sum(nil)
}

// swap trades halves with the host, under the message numbers of the method.
func (x *kexRun) swap(hash crypto.Hash, start startShare, group []byte, init, reply byte) (*kexResult, error) {
	mine, err := start(x.rand)
	if err != nil {
		return nil, err
	}
	if err := x.send(init, &kexShareMsg{mine.public}); err != nil {
		return nil, err
	}
	var answer kexReplyMsg
	if err := x.receive(reply, &answer); err != nil {
		return nil, err
	}
	secret, err := mine.agree(answer.Share)
	if err != nil {
		return nil, err
	}
	return &kexResult{
		H:         x.exchangeHash(hash, answer.HostKey, group, mine.public, answer.Share, secret),
		K:         secret,
		HostKey:   answer.HostKey,
		Signature: answer.Signature,
		Hash:      hash,
	}, nil
}

// plainKex is a method that trades one half each.
type plainKex struct {
	hash  crypto.Hash
	start startShare
}

func (k *plainKex) Client(x *kexRun) (*kexResult, error) {
	return x.swap(k.hash, k.start, nil, msgKexInitShare, msgKexReply)
}

// groupKex is a method whose group the host picks, RFC 4419.
type groupKex struct {
	hash crypto.Hash
}

func (k *groupKex) Client(x *kexRun) (*kexResult, error) {
	group, parts, err := x.chooseGroup(msgKexDHGexRequest, msgKexDHGexGroup)
	if err != nil {
		return nil, err
	}
	return x.swap(k.hash, group.start, parts, msgKexDHGexInit, msgKexDHGexReply)
}

// kexAlgoMap has every key exchange a config can name.
var kexAlgoMap = map[string]kexAlgorithm{
	KeyExchangeMLKEM768X25519:         &plainKex{crypto.SHA256, startMLKEM},
	KeyExchangeMLKEM768P256:           &plainKex{crypto.SHA256, startMLKEMP256},
	KeyExchangeSNTRUP761X25519:        &plainKex{crypto.SHA512, startSNTRUP},
	KeyExchangeSNTRUP761X25519OpenSSH: &plainKex{crypto.SHA512, startSNTRUP},
	KeyExchangeCurve25519:             &plainKex{crypto.SHA256, startCurve(ecdh.X25519())},
	KeyExchangeCurve25519LibSSH:       &plainKex{crypto.SHA256, startCurve(ecdh.X25519())},
	KeyExchangeECDHP256:               &plainKex{crypto.SHA256, startCurve(ecdh.P256())},
	KeyExchangeECDHP384:               &plainKex{crypto.SHA384, startCurve(ecdh.P384())},
	KeyExchangeECDHP521:               &plainKex{crypto.SHA512, startCurve(ecdh.P521())},
	KeyExchangeDHGEXSHA256:            &groupKex{crypto.SHA256},
	KeyExchangeDH14SHA256:             &plainKex{crypto.SHA256, group14.start},
	KeyExchangeDH16SHA512:             &plainKex{crypto.SHA512, group16.start},
	KeyExchangeDH18SHA512:             &plainKex{crypto.SHA512, group18.start},
	InsecureKeyExchangeDHGEXSHA1:      &groupKex{crypto.SHA1},
	InsecureKeyExchangeDH14SHA1:       &plainKex{crypto.SHA1, group14.start},
	InsecureKeyExchangeDH1SHA1:        &plainKex{crypto.SHA1, group1.start},
}

// curveSecret does the arithmetic of a curve. The library refuses a point that is not on it.
func curveSecret(key *ecdh.PrivateKey, theirs []byte) ([]byte, error) {
	point, err := key.Curve().NewPublicKey(theirs)
	if err != nil {
		return nil, fmt.Errorf("ssh: peer's %v public value is not valid: %w", key.Curve(), err)
	}
	secret, err := key.ECDH(point)
	if err != nil {
		return nil, fmt.Errorf("ssh: peer's %v public value is not valid: %w", key.Curve(), err)
	}
	return secret, nil
}

// startCurve is the key agreement of RFC 5656 and RFC 8731.
func startCurve(curve ecdh.Curve) startShare {
	return func(rand io.Reader) (*share, error) {
		key, err := curve.GenerateKey(rand)
		if err != nil {
			return nil, err
		}
		return &share{key.PublicKey().Bytes(), func(theirs []byte) ([]byte, error) {
			secret, err := curveSecret(key, theirs)
			if err != nil {
				return nil, err
			}
			return mpint(new(big.Int).SetBytes(secret)), nil
		}}, nil
	}
}

const curve25519Size = 32

// startHybrid joins a post-quantum method with a curve. The hash of both secrets is the shared secret.
func startHybrid(rand io.Reader, hash crypto.Hash, curve ecdh.Curve, public []byte, ciphertextSize int, open func(ciphertext []byte) ([]byte, error)) (*share, error) {
	key, err := curve.GenerateKey(rand)
	if err != nil {
		return nil, err
	}
	point := key.PublicKey().Bytes()
	hybrid := append(append([]byte(nil), public...), point...)
	return &share{hybrid, func(theirs []byte) ([]byte, error) {
		if len(theirs) != ciphertextSize+len(point) {
			return nil, errors.New("ssh: peer's hybrid public value has wrong length")
		}
		first, err := open(theirs[:ciphertextSize])
		if err != nil {
			return nil, err
		}
		second, err := curveSecret(key, theirs[ciphertextSize:])
		if err != nil {
			return nil, err
		}
		h := hash.New()
		h.Write(first)
		h.Write(second)
		return wireString(h.Sum(nil)), nil
	}}, nil
}

// keyID tells host keys apart.
func keyID(blob []byte) [sha256.Size]byte { return sha256.Sum256(blob) }
