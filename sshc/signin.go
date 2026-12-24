// signin.go signs in to a host: which keys and which questions, in the order of the config.

package sshc

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// signIn is one try to sign in.
type signIn struct {
	ctx  context.Context
	conf *sshconf.Config
	o    Options
	// address is the name and the port the host's key is known by.
	address string
	// why is the reason this side ended the try. The library hides it in a longer one.
	why *Error
	// program is why the ssh program can sign in where this client cannot.
	program string
	socket  net.Conn
	keyring agent.ExtendedAgent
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

// plain is the address with the usual port.
func (s *signIn) plain() string {
	host, _, _ := net.SplitHostPort(s.address)
	return net.JoinHostPort(host, "22")
}

func (s *signIn) close() {
	if s.socket != nil {
		s.socket.Close()
	}
}

// config is what the library needs for the host.
func (s *signIn) config() (*ssh.ClientConfig, error) {
	conf := s.conf
	s.address = net.JoinHostPort(conf.HostName, strconv.Itoa(conf.Port))
	if alias := conf.Value("hostkeyalias"); alias != "" {
		s.address = net.JoinHostPort(strings.ToLower(alias), "22")
	}
	keys, err := s.hostKeys()
	if err != nil {
		return nil, err
	}
	config := &ssh.ClientConfig{
		User: conf.User, HostKeyCallback: keys.verify, AuthCallback: s.next,
		BannerCallback: func(message string) error {
			if s.o.Console != nil {
				_, _ = io.WriteString(s.o.Console, message)
			}
			return nil
		},
	}
	if config.HostKeyAlgorithms, err = keys.algorithms(); err != nil {
		return nil, err
	}
	good, weak := ssh.SupportedAlgorithms(), ssh.InsecureAlgorithms()
	for _, list := range []struct {
		keyword     string
		usual, more []string
		to          *[]string
	}{
		{"ciphers", good.Ciphers, weak.Ciphers, &config.Ciphers},
		{"macs", good.MACs, weak.MACs, &config.MACs},
		{"kexalgorithms", good.KeyExchanges, weak.KeyExchanges, &config.KeyExchanges},
	} {
		names, err := assemble(conf.Value(list.keyword), list.usual, append(slices.Clone(list.usual), list.more...))
		if err != nil {
			return nil, failed(Program, "%s: %w", list.keyword, err)
		}
		*list.to = names
	}
	return config, nil
}

// usualOrder is the order ssh tries its ways to sign in.
const usualOrder = "gssapi-with-mic,hostbased,publickey,keyboard-interactive,password"

// next picks the way to try next.
func (s *signIn) next(now *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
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
		if !slices.Contains(now.AllowedMethods, way) || slices.Contains(now.TriedMethods, way) {
			continue
		}
		switch way {
		case "gssapi-with-mic":
			if s.conf.Yes("gssapiauthentication") {
				s.program = "the host takes Kerberos, which gmux's own ssh does not have"
			}
		case "publickey":
			if s.conf.Yes("pubkeyauthentication") || strings.HasPrefix(s.conf.Value("pubkeyauthentication"), "unbound") ||
				s.conf.Value("pubkeyauthentication") == "host-bound" {
				return ssh.PublicKeysCallback(s.signers), nil
			}
		case "keyboard-interactive", "password":
			if s.program != "" {
				// The program can come in without a question, so it goes first.
				return nil, s.refuse(Program, "%s", s.program)
			}
			if !s.asks() || !s.conf.Yes(map[string]string{
				"password": "passwordauthentication", "keyboard-interactive": "kbdinteractiveauthentication",
			}[way]) {
				continue
			}
			if way == "password" {
				return ssh.RetryableAuthMethod(ssh.PasswordCallback(s.password), tries), nil
			}
			return ssh.RetryableAuthMethod(ssh.KeyboardInteractive(s.challenge), tries), nil
		}
	}
	if s.program != "" {
		return nil, s.refuse(Program, "%s", s.program)
	}
	return nil, s.refuse(Auth, "%s@%s: Permission denied (%s).", s.conf.User, s.conf.HostName, strings.Join(now.AllowedMethods, ","))
}

func (s *signIn) password() (string, error) {
	return s.o.Console.Ask(s.ctx, fmt.Sprintf("%s@%s's password: ", s.conf.User, s.conf.Name), true)
}

// challenge asks the questions of the host.
func (s *signIn) challenge(name, instruction string, questions []string, echos []bool) ([]string, error) {
	for _, text := range []string{name, instruction} {
		if text != "" {
			s.tell("%s\n", strings.TrimRight(text, "\r\n"))
		}
	}
	answers := make([]string, len(questions))
	for i, question := range questions {
		answer, err := s.o.Console.Ask(s.ctx, fmt.Sprintf("(%s@%s) %s", s.conf.User, s.conf.Name, question), !echos[i])
		if err != nil {
			return nil, err
		}
		answers[i] = answer
	}
	return answers, nil
}

// agentSocket is the socket of the user's key agent, or empty for none.
func agentSocket(conf *sshconf.Config) (string, error) {
	return socketOf(conf, conf.Value("identityagent"))
}

func socketOf(conf *sshconf.Config, value string) (string, error) {
	switch {
	case value == "" || value == "SSH_AUTH_SOCK":
		return os.Getenv("SSH_AUTH_SOCK"), nil
	case strings.EqualFold(value, "none"):
		return "", nil
	case value[0] == '$' && !strings.HasPrefix(value, "${"):
		return os.Getenv(value[1:]), nil
	}
	return conf.Path(value)
}

// forwardedAgent is the socket of the agent the config lends to the host, or empty for none.
func forwardedAgent(conf *sshconf.Config) (string, error) {
	switch value := conf.Value("forwardagent"); strings.ToLower(value) {
	case "", "no", "false":
		return "", nil
	case "yes", "true":
		return agentSocket(conf)
	default:
		return socketOf(conf, value)
	}
}
