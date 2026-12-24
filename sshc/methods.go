// methods.go picks the ways to sign in, in the order of the config.

package sshc

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/wow-look-at-my/go-tmux/internal/gss"
	"github.com/wow-look-at-my/go-tmux/internal/sshhelper"
	"github.com/wow-look-at-my/go-tmux/pty"
	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/sshc/wire"
)

// usualOrder is the order ssh tries its ways to sign in.
const usualOrder = "gssapi-keyex,gssapi-with-mic,hostbased,publickey,keyboard-interactive,password"

// next picks the way to try next.
func (s *signIn) next(now *wire.ClientAuthContext) (wire.AuthMethod, error) {
	s.meta = now.Metadata
	order := s.conf.Value("preferredauthentications")
	if order == "" {
		order = usualOrder
	}
	tries, err := strconv.Atoi(s.conf.Value("numberofpasswordprompts"))
	if err != nil {
		return nil, s.refuse(Program, "NumberOfPasswordPrompts: %w", err)
	}
	for _, way := range strings.Split(order, ",") {
		way = strings.TrimSpace(way)
		if !slices.Contains(now.AllowedMethods, way) {
			continue
		}
		if slices.Contains(now.TriedMethods, way) {
			if way == "publickey" {
				if method := s.openClosed(); method != nil {
					return method, nil
				}
			}
			continue
		}
		if s.program != "" && (way == "keyboard-interactive" || way == "password") {
			// The program can come in without a question, so it goes first.
			return nil, s.refuse(Program, "%s", s.program)
		}
		if method := s.method(way, tries); method != nil {
			return method, nil
		}
	}
	if s.program != "" {
		return nil, s.refuse(Program, "%s", s.program)
	}
	return nil, s.refuse(Auth, "%s@%s: Permission denied (%s).", s.conf.User, s.conf.HostName, strings.Join(now.AllowedMethods, ","))
}

// method is one way to sign in, or nil when the config or the machine leaves it out.
func (s *signIn) method(way string, tries int) wire.AuthMethod {
	switch way {
	case "gssapi-keyex":
		if s.conf.Yes("gssapikeyexchange") && s.tickets != nil {
			return wire.GSSAPIKeyexAuthMethod()
		}
	case "gssapi-with-mic":
		if !s.conf.Yes("gssapiauthentication") {
			return nil
		}
		if client := s.kerberos(); client != nil {
			return wire.GSSAPIWithMICAuthMethod(client, s.conf.HostName)
		}
	case "hostbased":
		if s.conf.Yes("hostbasedauthentication") {
			return wire.HostbasedCallback(s.hostbased)
		}
	case "publickey":
		switch strings.ToLower(s.conf.Value("pubkeyauthentication")) {
		case "no", "false":
			return nil
		}
		return wire.PublicKeysCallback(s.signers)
	case "keyboard-interactive":
		if tries > 0 && s.asks() && !s.unsafe && s.conf.Yes("kbdinteractiveauthentication") {
			devices := s.conf.Value("kbdinteractivedevices")
			return wire.RetryableAuthMethod(wire.KeyboardInteractiveDevices(s.challenge, devices), tries)
		}
	case "password":
		if tries > 0 && s.asks() && !s.unsafe && s.conf.Yes("passwordauthentication") {
			return wire.RetryableAuthMethod(wire.PasswordCallback(s.password), tries)
		}
	}
	return nil
}

// kerberos is the user's tickets for the host, or nil when the user has none that is good for it.
func (s *signIn) kerberos() *gss.Client {
	if s.tickets != nil || s.noTickets {
		return s.tickets
	}
	s.noTickets = true
	client, err := gss.New(gss.Options{
		Delegate: s.conf.Yes("gssapidelegatecredentials"), Client: s.conf.Value("gssapiclientidentity"),
		Server: s.conf.Value("gssapiserveridentity"), TrustDNS: s.conf.Yes("gssapitrustdns"),
	})
	if err == nil {
		err = client.Check("host@" + s.conf.HostName)
	}
	if err != nil {
		if errors.Is(err, gss.ErrUnsupportedCache) && hasTickets(s.ctx) {
			s.program = "only the Kerberos library of this machine reads the tickets of the user"
		}
		if !errors.Is(err, gss.ErrNoTickets) {
			s.o.logf("%s: Kerberos: %v", s.conf.Name, err)
		}
		return nil
	}
	s.tickets = client
	return client
}

// hasTickets asks the klist of the machine for a ticket that is good now.
func hasTickets(ctx context.Context) bool {
	return pty.Run(exec.CommandContext(ctx, "klist", "-s")) == nil
}

// kerberosExchange is the key exchange with the tickets of the user, for a config that asks for it.
func (s *signIn) kerberosExchange() *wire.GSSAPIKeyExchange {
	if !s.conf.Yes("gssapikeyexchange") {
		return nil
	}
	client := s.kerberos()
	if client == nil {
		return nil
	}
	exchange := &wire.GSSAPIKeyExchange{Client: client, Target: s.conf.HostName, Delegate: s.conf.Yes("gssapidelegatecredentials")}
	if names := s.conf.Value("gssapikexalgorithms"); names != "" {
		for _, name := range strings.Split(names, ",") {
			if slices.Contains(wire.GSSAPIKeyExchanges(), name) {
				exchange.Algorithms = append(exchange.Algorithms, name)
			}
		}
	}
	return exchange
}

// hostbased are the host keys of this machine, which vouch for the user through ssh-keysign.
func (s *signIn) hostbased() ([]wire.HostbasedKey, error) {
	raw, ok := s.wire.(syscall.Conn)
	if !ok {
		return nil, errors.New("hostbased sign-in needs a socket of its own to the host")
	}
	control, err := raw.SyscallConn()
	if err != nil {
		return nil, err
	}
	keys, err := sshhelper.HostKeys("")
	if err != nil {
		s.o.logf("%s: %v", s.conf.Name, err)
	}
	usual := wire.SupportedAlgorithms().HostKeys
	names, err := assemble(s.conf.Value("hostbasedacceptedalgorithms"), usual, append(slices.Clone(usual), wire.InsecureAlgorithms().HostKeys...))
	if err != nil {
		return nil, s.refuse(Program, "HostbasedAcceptedAlgorithms: %w", err)
	}
	me, err := user.Current()
	if err != nil {
		return nil, err
	}
	var out []wire.HostbasedKey
	for _, name := range names {
		for _, key := range keys {
			plain := key
			cert, signed := key.(*ssh.Certificate)
			if signed {
				plain = cert.Key
			}
			if strings.HasSuffix(name, certSuffix) != signed || kindOf(name) != plain.Type() {
				continue
			}
			out = append(out, wire.HostbasedKey{
				Algorithm: name, PublicKey: key, ClientHost: localName(s.wire.LocalAddr()) + ".", ClientUser: me.Username,
				Sign: func(data []byte) (signature *ssh.Signature, err error) {
					failure := control.Control(func(fd uintptr) {
						signature, err = sshhelper.SignHostbased(s.ctx, "", int(fd), key, data)
					})
					return signature, errors.Join(err, failure)
				},
			})
		}
	}
	return out, nil
}

// localName is the name of this machine as the host sees its address.
func localName(address net.Addr) string {
	if host, _, err := net.SplitHostPort(address.String()); err == nil {
		if found, err := net.LookupAddr(host); err == nil && len(found) > 0 {
			return strings.TrimSuffix(found[0], ".")
		}
	}
	name, err := os.Hostname()
	if err != nil {
		return "UNKNOWN"
	}
	return name
}
