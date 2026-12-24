// keyfile.go reads a private key file that holds a security key handle, in the format of OpenSSH.

package sshhelper

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"

	"golang.org/x/crypto/ssh"
)

const keyFileMagic = "openssh-key-v1\x00"

// keyHandle is a private key of a security key: the handle that only the security key can use.
type keyHandle struct {
	public ssh.PublicKey
	flags  byte
	// private is the key as ssh writes it to ssh-sk-helper.
	private []byte
}

// readKeyFile reads a private key file. Without a passphrase it needs, it fails with ssh.PassphraseMissingError. With
// a wrong passphrase, it fails with x509.IncorrectPasswordError.
func readKeyFile(ctx context.Context, file, passphrase []byte) (*keyHandle, error) {
	block, _ := pem.Decode(file)
	if block == nil || block.Type != "OPENSSH PRIVATE KEY" {
		return nil, errors.New("not a private key file of OpenSSH")
	}
	body, ok := bytes.CutPrefix(block.Bytes, []byte(keyFileMagic))
	if !ok {
		return nil, errors.New("a private key file of an unknown format")
	}
	var w struct {
		Cipher, KDF string
		KDFOptions  []byte
		Keys        uint32
		Public      []byte
		Private     []byte
		Tag         []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("the private key file: %w", err)
	}
	if w.Keys != 1 {
		return nil, fmt.Errorf("a private key file with %d keys", w.Keys)
	}
	public, err := ssh.ParsePublicKey(w.Public)
	if err != nil {
		return nil, fmt.Errorf("the public key in the private key file: %w", err)
	}
	if _, ok := skNames[public.Type()]; !ok {
		return nil, fmt.Errorf("a private key file with a key of type %s, not of a security key", public.Type())
	}
	private := w.Private
	if w.Cipher != "none" || w.KDF != "none" {
		if len(passphrase) == 0 {
			return nil, &ssh.PassphraseMissingError{PublicKey: public}
		}
		private, err = openKeyFile(ctx, w.Cipher, w.KDF, w.KDFOptions, w.Private, w.Tag, passphrase)
		if err != nil {
			return nil, err
		}
	}
	return parseHandle(public, w.Public, private)
}

// parseHandle reads the private part of a key file. The key in it starts with the public key, as blob has it.
func parseHandle(public ssh.PublicKey, blob, private []byte) (*keyHandle, error) {
	var check struct {
		Check1, Check2 uint32
		Rest           []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(private, &check); err != nil || check.Check1 != check.Check2 {
		return nil, x509.IncorrectPasswordError
	}
	handle, ok := bytes.CutPrefix(check.Rest, blob)
	if !ok {
		return nil, errors.New("the private and the public part of the key file are not of the same key")
	}
	var h struct {
		Flags            byte
		Handle, Reserved []byte
		Tail             []byte `ssh:"rest"`
	}
	var tail struct {
		Comment string
		Pad     []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(handle, &h); err != nil {
		return nil, fmt.Errorf("the private part of the key file: %w", err)
	}
	if err := ssh.Unmarshal(h.Tail, &tail); err != nil {
		return nil, fmt.Errorf("the comment of the key file: %w", err)
	}
	for i, b := range tail.Pad {
		if b != byte(i+1) {
			return nil, errors.New("the private part of the key file has the wrong padding")
		}
	}
	return &keyHandle{public: public, flags: h.Flags, private: check.Rest[:len(check.Rest)-len(h.Tail)]}, nil
}
