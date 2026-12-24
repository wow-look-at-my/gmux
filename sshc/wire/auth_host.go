// auth_host.go holds HostbasedKey.

package wire

import (
	"slices"

	"golang.org/x/crypto/ssh"
)

// HostbasedKey is a key of this machine that vouches for its user.
type HostbasedKey struct {
	// Algorithm is the signature algorithm, or the certificate algorithm of a certificate.
	Algorithm string
	PublicKey PublicKey
	// ClientHost is the full name of this machine. OpenSSH ends it with a dot.
	ClientHost string
	// ClientUser is the name of the user on this machine.
	ClientUser string
	Sign       func(data []byte) (*Signature, error)
}

type hostbasedCallback func() ([]HostbasedKey, error)

// HostbasedCallback signs in with the keys of this machine, one after the other.
func HostbasedCallback(getKeys func() ([]HostbasedKey, error)) AuthMethod {
	return hostbasedCallback(getKeys)
}

func (cb hostbasedCallback) method() string { return "hostbased" }

func (cb hostbasedCallback) auth(x *authExchange) (authResult, []string, error) {
	keys, err := cb()
	if err != nil {
		return authFailure, nil, err
	}
	var methods []string
	for _, key := range keys {
		payload := ssh.Marshal(struct {
			Algorithm              string
			PublicKey              []byte
			ClientHost, ClientUser string
		}{key.Algorithm, key.PublicKey.Marshal(), key.ClientHost, key.ClientUser})
		sig, err := key.Sign(x.signedData(cb.method(), payload))
		if err != nil {
			return authFailure, methods, err
		}
		if err := x.request(cb.method(), append(payload, wireString(ssh.Marshal(sig))...)); err != nil {
			return authFailure, methods, err
		}
		result, left, err := x.finish()
		if err != nil {
			return authFailure, methods, err
		}
		methods = left
		if result != authFailure || !slices.Contains(methods, cb.method()) {
			return result, methods, nil
		}
	}
	return authFailure, methods, nil
}
