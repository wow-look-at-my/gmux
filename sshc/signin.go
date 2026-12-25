// signin.go signs in to a host: which keys and which questions, in the order of the config.

package sshc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/sshhelper"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh/agent"

	"golang.org/x/crypto/ssh"
)

// signIn is one try to sign in.
type signIn struct {
	ctx  context.Context
	conf *sshconf.Config
	o    Options
	// address is the name and the port of the host.
	address string
	// why is the reason this side ended the try. The library hides it in a longer one.
	why  *Error
	keys *hostKeys
	// unsafe is set for a host whose key is not the known one, which the config takes all the same.
	unsafe bool
	// wire is the connection under ssh, and meta what the handshake on it settled.
	wire net.Conn
	meta ssh.ConnMetadata

	socket   net.Conn
	keyring  agent.ExtendedAgent
	provider *sshhelper.Provider
	// closed are the key files that say which key they have only once they are open.
	closed []*identity
	// words counts the passwords that were asked for.
	words int

	// program is why the ssh program can sign in where this client cannot.
	program string
}

// refuse ends the try, and keeps the reason.
func (s *signIn) refuse(kind Kind, format string, args ...any) error {
	s.why = failed(kind, format, args...)
	return s.why
}

// asks reports whether the sign-in can ask the user.
func (s *signIn) asks() bool { return s.o.Console != nil && !s.conf.Yes("batchmode") }

// tell writes to the console, if there is one.
func (s *signIn) tell(format string, args ...any) {
	if s.o.Console != nil {
		fmt.Fprintf(s.o.Console, format, args...)
	}
}

func (s *signIn) close() {
	if s.socket != nil {
		s.socket.Close()
	}
}

// rekey reads RekeyLimit: how much data and how much time the keys of a connection last.
func rekey(words []string) (size uint64, last time.Duration, err error) {
	if len(words) == 0 {
		return 0, 0, nil
	}
	if words[0] == "" {
		return 0, 0, errors.New("it has no size")
	}
	if text := strings.ToLower(words[0]); text != "default" && text != "none" {
		shift := 0
		if at := strings.IndexByte("kmg", text[len(text)-1]); at >= 0 {
			text, shift = text[:len(text)-1], 10*(at+1)
		}
		if size, err = strconv.ParseUint(text, 10, 63-shift); err != nil {
			return 0, 0, err
		}
		size <<= shift
	}
	if len(words) > 1 {
		last, err = duration(words[1])
	}
	return size, last, err
}

// config is what the library needs for the host.
func (s *signIn) config() (*ssh.ClientConfig, error) {
	conf := s.conf
	s.address = net.JoinHostPort(conf.HostName, strconv.Itoa(conf.Port))
	if conf.Yes("gssapikeyexchange") && hasTicket(s.ctx) {
		// The ticket then proves the host too, before any host key does.
		return nil, failed(Program, "GSSAPIKeyExchange: the user has a Kerberos ticket, which only the ssh program uses")
	}
	keys, err := s.hostKeys()
	if err != nil {
		return nil, err
	}
	s.keys = keys
	config := &ssh.ClientConfig{
		Config: ssh.Config{OpenSSHCompat: true}, ClientVersion: "SSH-2.0-gmux",
		User: conf.User, HostKeyCallback: keys.verify, AuthCallback: s.next,
		PasswordChangeCallback: s.newPassword,
		BannerCallback: func(message string) error {
			if s.o.Console != nil && !s.quiet() {
				_, _ = io.WriteString(s.o.Console, message)
			}
			return nil
		},
	}
	if config.HostKeyAlgorithms, err = keys.algorithms(); err != nil {
		return nil, err
	}
	for _, list := range []struct {
		keyword string
		pick    func(ssh.Algorithms) []string
		to      *[]string
	}{
		{"ciphers", func(a ssh.Algorithms) []string { return a.Ciphers }, &config.Ciphers},
		{"macs", func(a ssh.Algorithms) []string { return a.MACs }, &config.MACs},
		{"kexalgorithms", func(a ssh.Algorithms) []string { return a.KeyExchanges }, &config.KeyExchanges},
	} {
		names, err := s.algorithms(list.keyword, list.pick)
		if err != nil {
			return nil, failed(Program, "%s: %w", list.keyword, err)
		}
		*list.to = names
	}
	if conf.Yes("compression") {
		config.Compressions = []string{ssh.CompressionZlibOpenSSH, ssh.CompressionNone}
	}
	if config.RekeyThreshold, config.RekeyInterval, err = rekey(conf.List("rekeylimit")); err != nil {
		return nil, failed(Program, "RekeyLimit: %w", err)
	}
	// ssh binds a signature to the host wherever the host can check that, for each other value.
	if !strings.EqualFold(conf.Value("pubkeyauthentication"), "unbound") {
		config.PublicKeyBinding = ssh.HostBoundAuto
	}
	if more := conf.Value("versionaddendum"); conf.Set("versionaddendum") {
		config.ClientVersion = "SSH-2.0-gmux " + more
	}
	return config, nil
}
