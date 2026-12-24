// auth_pubkey.go holds publicKeyCallback.

package wire

import (
	"cmp"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	methodPublicKey = "publickey"
	methodHostBound = "publickey-hostbound-v00@openssh.com"
)

// publicKeyCallback signs in with one key after the other.
type publicKeyCallback func() ([]Signer, error)

// PublicKeys signs in with these keys.
func PublicKeys(signers ...Signer) AuthMethod {
	return publicKeyCallback(func() ([]Signer, error) { return signers, nil })
}

// PublicKeysCallback signs in with the keys that the function returns.
func PublicKeysCallback(getSigners func() (signers []Signer, err error)) AuthMethod {
	return publicKeyCallback(getSigners)
}

func (cb publicKeyCallback) method() string { return methodPublicKey }

// signerWithAlgorithms limits a signer to some algorithms.
type signerWithAlgorithms struct {
	AlgorithmSigner
	algorithms []string
}

func (s *signerWithAlgorithms) Algorithms() []string { return s.algorithms }

// defaultSigner is a Signer that knows only the algorithm of its key.
type defaultSigner struct {
	Signer
}

func (s defaultSigner) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*Signature, error) {
	if algorithm != underlyingAlgo(s.PublicKey().Type()) {
		return nil, fmt.Errorf("ssh: the signer has no algorithm %q", algorithm)
	}
	return s.Sign(rand, data)
}

// withAlgorithms tells the algorithms of a signer. A plain Signer has one, and an AlgorithmSigner all of its key type.
func withAlgorithms(signer Signer) MultiAlgorithmSigner {
	format := underlyingAlgo(signer.PublicKey().Type())
	switch s := signer.(type) {
	case MultiAlgorithmSigner:
		return s
	case AlgorithmSigner:
		return &signerWithAlgorithms{s, algorithmsForKeyFormat(format)}
	default:
		return &signerWithAlgorithms{defaultSigner{signer}, []string{format}}
	}
}

// pickSignatureAlgorithm picks the first algorithm of the signer that the host has too.
func pickSignatureAlgorithm(signer Signer, extensions map[string][]byte) (MultiAlgorithmSigner, string, error) {
	as := withAlgorithms(signer)
	keyFormat := signer.PublicKey().Type()

	if list, ok := extensions[extServerSigAlgs]; ok {
		// The host lists signature algorithms only. Each stands for its certificates too.
		serverAlgos := strings.Split(string(list), ",")
		for _, algo := range serverAlgos {
			if cert, ok := certificateAlgo(algo); ok {
				serverAlgos = append(serverAlgos, cert)
			}
		}

		var keyAlgos []string
		for _, signerAlgo := range as.Algorithms() {
			for _, algo := range algorithmsForKeyFormat(keyFormat) {
				if underlyingAlgo(algo) == signerAlgo {
					keyAlgos = append(keyAlgos, algo)
				}
			}
		}
		if algo, err := findCommon("public key signature algorithm", keyAlgos, serverAlgos); err == nil {
			return as, algo, nil
		}
	}

	// Some hosts have no list, or a short one. The algorithm of the key can still work.
	if !slices.Contains(as.Algorithms(), underlyingAlgo(keyFormat)) {
		return as, "", fmt.Errorf("ssh: no common public key signature algorithm, server only supports %q for key type %q, signer only supports %v",
			underlyingAlgo(keyFormat), keyFormat, as.Algorithms())
	}
	return as, keyFormat, nil
}

// publicKeyRequest is what a request has after the name of the method.
type publicKeyRequest struct {
	HasSig   bool
	Algoname string
	PubKey   []byte
	// Rest is the host key of a host-bound request.
	Rest []byte `ssh:"rest"`
}

// hostBound reports whether signatures name the host's key.
func (x *authExchange) hostBound() (bool, error) {
	bound := x.config.PublicKeyBinding == HostBoundAlways ||
		x.config.PublicKeyBinding == HostBoundAuto && string(x.c.extensions[extHostBound]) == "0"
	if bound && len(x.c.transport.first.hostKeyBlob) == 0 {
		if x.config.PublicKeyBinding == HostBoundAlways {
			return false, errors.New("ssh: the host has no key to bind a signature to")
		}
		return false, nil
	}
	return bound, nil
}

func (cb publicKeyCallback) auth(x *authExchange) (authResult, []string, error) {
	// Each key is shown first. Only a key the host takes makes a signature.
	bound, err := x.hostBound()
	if err != nil {
		return authFailure, nil, err
	}
	signers, err := cb()
	if err != nil {
		return authFailure, nil, err
	}
	signers = slices.Clone(signers)
	var methods []string
	var errSigAlgo error

	origSignersLen := len(signers)
	for idx := 0; idx < len(signers); idx++ {
		pub := signers[idx].PublicKey()
		as, algo, err := pickSignatureAlgorithm(signers[idx], x.signatureExtensions(pub))
		if err != nil {
			// The first such error tells why, when no other key works.
			if errSigAlgo == nil {
				errSigAlgo = err
			}
			continue
		}
		ok, left, err := x.showKey(pub, algo)
		if err != nil {
			return authFailure, nil, err
		}
		if left != nil {
			methods = left
		}
		if !ok {
			if idx < origSignersLen && isRSACert(algo) && algo != ssh.CertAlgoRSAv01 && slices.Contains(as.Algorithms(), ssh.KeyAlgoRSA) {
				signers = append(signers, &signerWithAlgorithms{as, []string{ssh.KeyAlgoRSA}})
			}
			continue
		}

		if err := x.sendSignature(as, algo, pub, bound); err != nil {
			if x.broken != nil {
				return authFailure, nil, err
			}
			// This key does not sign, and the next one can.
			errSigAlgo = cmp.Or(errSigAlgo, err)
			continue
		}
		result, left, err := x.finish()
		if err != nil {
			return authFailure, nil, err
		}
		methods = left

		if result != authFailure || !slices.Contains(methods, methodPublicKey) {
			return result, methods, nil
		}
	}

	return authFailure, methods, errSigAlgo
}

// sendSignature sends the request with the signature of a key.
func (x *authExchange) sendSignature(as MultiAlgorithmSigner, algo string, pub PublicKey, bound bool) error {
	method, request := methodPublicKey, publicKeyRequest{HasSig: true, Algoname: algo, PubKey: pub.Marshal()}
	if bound {
		method, request.Rest = methodHostBound, wireString(x.c.transport.first.hostKeyBlob)
	}
	payload := ssh.Marshal(&request)
	sig, err := as.SignWithAlgorithm(x.config.Rand, x.signedData(method, payload), underlyingAlgo(algo))
	if err != nil {
		return err
	}
	return x.request(method, append(payload, wireString(ssh.Marshal(sig))...))
}

type userAuthPubKeyOkMsg struct {
	Algo   string `sshtype:"60"`
	PubKey []byte
}

// showKey asks the host whether it takes a key. For a no it returns the methods the host takes.
func (x *authExchange) showKey(key PublicKey, algo string) (bool, []string, error) {
	blob := key.Marshal()
	if err := x.request(methodPublicKey, ssh.Marshal(&publicKeyRequest{Algoname: algo, PubKey: blob})); err != nil {
		return false, nil, err
	}
	packet, err := x.readPacket()
	if err != nil {
		return false, nil, err
	}
	switch packet[0] {
	case msgUserAuthPubKeyOk:
		var msg userAuthPubKeyOkMsg
		if err := ssh.Unmarshal(packet, &msg); err != nil {
			return false, nil, err
		}
		// Some hosts answer with the key type, so any algorithm of the key is right.
		return slices.Contains(algorithmsForKeyFormat(key.Type()), msg.Algo) && bytes.Equal(msg.PubKey, blob), nil, nil
	case msgUserAuthFailure:
		_, methods, _, err := outcome(packet)
		return false, methods, err
	default:
		return false, nil, unexpectedMessageError(msgUserAuthPubKeyOk, packet[0])
	}
}

// signatureExtensions are the extensions as they count for a key.
func (x *authExchange) signatureExtensions(key PublicKey) map[string][]byte {
	_, listed := x.c.extensions[extServerSigAlgs]
	if !listed || key.Type() != ssh.KeyAlgoRSA || !bytes.Contains(x.c.serverVersion, []byte("-OpenSSH_7.4")) {
		return x.c.extensions
	}
	fixed := maps.Clone(x.c.extensions)
	fixed[extServerSigAlgs] = []byte(ssh.KeyAlgoRSASHA256 + "," + ssh.KeyAlgoRSASHA512)
	return fixed
}
