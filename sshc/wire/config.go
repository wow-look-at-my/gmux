// config.go holds minRekeyThreshold.

package wire

import (
	"crypto/rand"
	"errors"
	"io"
	"math"
	"slices"
	"time"
)

// minRekeyThreshold is the least that lets data through between key exchanges.
const minRekeyThreshold uint64 = 256

// Config has the transport's settings.
type Config struct {
	// Rand is the source of random bytes. The default is crypto/rand.
	Rand io.Reader

	// RekeyThreshold is how many bytes go one way before new keys. The default is by the cipher.
	RekeyThreshold uint64

	// RekeyInterval is how long keys last. Zero is forever.
	RekeyInterval time.Duration

	// The allowed algorithms, the preferred one first. A name this package does not have is left out.
	KeyExchanges []string
	Ciphers      []string
	MACs         []string

	// Compressions are the allowed compressions, the preferred one first. The default is none.
	Compressions []string
}

// SetDefaults fills the fields that are not set.
func (c *Config) SetDefaults() {
	if c.Rand == nil {
		c.Rand = rand.Reader
	}
	c.Ciphers = known(c.Ciphers, supported.Ciphers, func(name string) bool { return cipherModes[name] != nil })
	c.KeyExchanges = known(c.KeyExchanges, supported.KeyExchanges, func(name string) bool { return kexAlgoMap[name] != nil })
	c.MACs = known(c.MACs, supported.MACs, func(name string) bool { return macModes[name] != nil })
	c.Compressions = known(c.Compressions, []string{CompressionNone}, func(name string) bool {
		return slices.Contains(supported.Compressions, name) || slices.Contains(insecure.Compressions, name)
	})
	if c.RekeyThreshold > 0 {
		c.RekeyThreshold = min(max(c.RekeyThreshold, minRekeyThreshold), math.MaxInt64)
	}
}

// known returns the names that exist, or the usual ones when none is given.
func known(names, usual []string, exists func(string) bool) []string {
	if len(names) == 0 {
		names = usual
	}
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return !exists(name) })
}

// HostBound says which kind of public key signature a sign-in makes.
type HostBound int

const (
	// HostBoundAuto names the host's key in the signature when the host can take that.
	HostBoundAuto HostBound = iota
	// HostBoundNever makes plain signatures only.
	HostBoundNever
	// HostBoundAlways makes signatures that name the host's key only.
	HostBoundAlways
)

// PasswordChangeCallback answers a host that wants a new password. The prompt is the host's.
type PasswordChangeCallback func(prompt, language string) (old, new string, err error)

// ClientConfig says how a client connects and signs in. It must not change after a call that takes it.
type ClientConfig struct {
	Config

	// User is the name to sign in as.
	User string

	// Auth has the ways to sign in. Of the ways with one method name, only the first is tried.
	Auth []AuthMethod

	// AuthCallback picks each next way to sign in. When it returns none, Auth has the next one.
	AuthCallback ClientAuthCallback

	// PublicKeyBinding is PubkeyAuthentication of ssh_config: yes, unbound or host-bound.
	PublicKeyBinding HostBound

	// PasswordChangeCallback is called when the host says that the password is too old.
	PasswordChangeCallback PasswordChangeCallback

	// GSSAPIKeyExchange puts the GSSAPI key exchanges before all others. Nil is off.
	GSSAPIKeyExchange *GSSAPIKeyExchange

	// HostKeyCallback checks the host's key, at first and each time the host shows another. It must be set.
	HostKeyCallback HostKeyCallback

	// BannerCallback gets each message the host sends during the sign-in.
	BannerCallback BannerCallback

	// Waits is called with true as the sign-in begins to wait for the host, and with false once it does not.
	Waits func(waits bool)

	// ClientVersion is the version line. The default is SSH-2.0-gmux.
	ClientVersion string

	// HostKeyAlgorithms lists the accepted host key algorithms, the preferred one first.
	HostKeyAlgorithms []string

	// Timeout is how long Dial waits for the network connection. Zero is no limit.
	Timeout time.Duration
}

// check fills the defaults and refuses a config that cannot work.
func (c *ClientConfig) check() error {
	c.SetDefaults()
	if c.HostKeyCallback == nil {
		return errors.New("ssh: must specify HostKeyCallback")
	}
	c.HostKeyAlgorithms = known(c.HostKeyAlgorithms, supported.HostKeys, func(name string) bool {
		return slices.Contains(supported.HostKeys, name) || slices.Contains(insecure.HostKeys, name)
	})
	if len(c.HostKeyAlgorithms) == 0 {
		return errors.New("ssh: no supported host key algorithms")
	}
	if c.GSSAPIKeyExchange != nil && c.GSSAPIKeyExchange.Client == nil {
		return errors.New("ssh: GSSAPIKeyExchange has no Client")
	}
	return nil
}
