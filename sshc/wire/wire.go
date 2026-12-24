// Copyright The Go Authors. All rights reserved. Use of this source code is
// governed by a BSD-style license that can be found in the LICENSE file.
//
// This package is derived from golang.org/x/crypto/ssh.

// Package wire is the client side of the ssh protocol, with every algorithm and extension of OpenSSH's own client.
// Keys, certificates and signatures are the types of golang.org/x/crypto/ssh.
package wire

import (
	"math/big"
	"slices"

	"golang.org/x/crypto/ssh"
)

// These types and functions are those of golang.org/x/crypto/ssh.
type (
	PublicKey                 = ssh.PublicKey
	Signer                    = ssh.Signer
	AlgorithmSigner           = ssh.AlgorithmSigner
	MultiAlgorithmSigner      = ssh.MultiAlgorithmSigner
	Signature                 = ssh.Signature
	ConnMetadata              = ssh.ConnMetadata
	Channel                   = ssh.Channel
	OpenChannelError          = ssh.OpenChannelError
	RejectionReason           = ssh.RejectionReason
	HostKeyCallback           = ssh.HostKeyCallback
	BannerCallback            = ssh.BannerCallback
	AlgorithmNegotiationError = ssh.AlgorithmNegotiationError
	GSSAPIClient              = ssh.GSSAPIClient
)

const (
	Prohibited         = ssh.Prohibited
	ConnectionFailed   = ssh.ConnectionFailed
	UnknownChannelType = ssh.UnknownChannelType
	ResourceShortage   = ssh.ResourceShortage
)

// InsecureIgnoreHostKey accepts any host key.
func InsecureIgnoreHostKey() HostKeyCallback { return ssh.InsecureIgnoreHostKey() }

// FixedHostKey accepts one host key only.
func FixedHostKey(key PublicKey) HostKeyCallback { return ssh.FixedHostKey(key) }

// BannerDisplayStderr writes a banner to the standard error output, with no control characters.
func BannerDisplayStderr() BannerCallback { return ssh.BannerDisplayStderr() }

const (
	serviceUserAuth = "ssh-userauth"
	serviceSSH      = "ssh-connection"
)

// certKeyAlgos has the signature algorithm of each certificate algorithm.
var certKeyAlgos = map[string]string{
	ssh.CertAlgoRSAv01:        ssh.KeyAlgoRSA,
	ssh.CertAlgoRSASHA256v01:  ssh.KeyAlgoRSASHA256,
	ssh.CertAlgoRSASHA512v01:  ssh.KeyAlgoRSASHA512,
	ssh.CertAlgoECDSA256v01:   ssh.KeyAlgoECDSA256,
	ssh.CertAlgoECDSA384v01:   ssh.KeyAlgoECDSA384,
	ssh.CertAlgoECDSA521v01:   ssh.KeyAlgoECDSA521,
	ssh.CertAlgoSKECDSA256v01: ssh.KeyAlgoSKECDSA256,
	ssh.CertAlgoED25519v01:    ssh.KeyAlgoED25519,
	ssh.CertAlgoSKED25519v01:  ssh.KeyAlgoSKED25519,
}

// underlyingAlgo is the signature algorithm of a key or certificate algorithm.
func underlyingAlgo(algo string) string {
	if key, ok := certKeyAlgos[algo]; ok {
		return key
	}
	return algo
}

// certificateAlgo is the certificate algorithm that signs with algo.
func certificateAlgo(algo string) (string, bool) {
	for cert, key := range certKeyAlgos {
		if key == algo {
			return cert, true
		}
	}
	return "", false
}

// algorithmsForKeyFormat lists the signature algorithms of a key type, the preferred one first.
func algorithmsForKeyFormat(format string) []string {
	switch format {
	case ssh.KeyAlgoRSA:
		return []string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSA}
	case ssh.CertAlgoRSAv01:
		return []string{ssh.CertAlgoRSASHA256v01, ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSAv01}
	default:
		return []string{format}
	}
}

// isRSACert reports whether algo is an RSA certificate algorithm.
func isRSACert(algo string) bool {
	return slices.Contains(algorithmsForKeyFormat(ssh.CertAlgoRSAv01), algo)
}

// parseSignature reads a signature blob. Only a security key's signature has bytes after the blob in it.
func parseSignature(blob []byte) (*Signature, bool) {
	sig := new(Signature)
	if err := ssh.Unmarshal(blob, sig); err != nil {
		return nil, false
	}
	if len(sig.Rest) > 0 && sig.Format != ssh.KeyAlgoSKECDSA256 && sig.Format != ssh.KeyAlgoSKED25519 {
		return nil, false
	}
	return sig, true
}

// wireString is b with its length before it.
func wireString(b []byte) []byte {
	return ssh.Marshal(struct{ B []byte }{b})
}

// mpint is n as the protocol writes a number, with its length before it.
func mpint(n *big.Int) []byte {
	return ssh.Marshal(struct{ N *big.Int }{n})
}

// parseString takes a string off the front of in.
func parseString(in []byte) (out, rest []byte, ok bool) {
	var s struct {
		Out  []byte
		Rest []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(in, &s); err != nil {
		return nil, nil, false
	}
	return s.Out, s.Rest, true
}
