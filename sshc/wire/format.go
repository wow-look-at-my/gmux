// format.go has the formats of golang.org/x/crypto/ssh that a user of a connection needs.

package wire

import "golang.org/x/crypto/ssh"

// Marshal writes a message as the protocol does.
func Marshal(message any) []byte { return ssh.Marshal(message) }

// Unmarshal reads a message into out, which points to a struct.
func Unmarshal(data []byte, out any) error { return ssh.Unmarshal(data, out) }

// ParsePrivateKey reads a private key file that needs no passphrase.
func ParsePrivateKey(file []byte) (Signer, error) { return ssh.ParsePrivateKey(file) }
