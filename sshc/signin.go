// signin.go signs in to a host: which keys and which questions, in the order of the config.

package sshc

import (
	"context"
	"crypto/rsa"
	"errors"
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

// identity is a key file of the user.
type identity struct {
	path string
	// public is nil for a file that is not there.
	public ssh.PublicKey
	// signer is nil for a key that needs a passphrase, or that a security key holds.
	signer ssh.Signer
	locked bool
}

// readIdentity reads a key file and the public file beside it. It asks nothing.
func readIdentity(path string) (identity, error) {
	id := identity{path: path}
	if text, err := os.ReadFile(path + ".pub"); err == nil {
		if key, _, _, _, err := ssh.ParseAuthorizedKey(text); err == nil {
			id.public = key
		}
	}
	text, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return id, nil
		}
		return id, err
	}
	// A config can name the public file of a key that only the agent has.
	if key, _, _, _, err := ssh.ParseAuthorizedKey(text); err == nil {
		id.public = key
		return id, nil
	}
	signer, err := ssh.ParsePrivateKey(text)
	var locked *ssh.PassphraseMissingError
	switch {
	case err == nil:
		id.signer, id.public = signer, signer.PublicKey()
	case errors.As(err, &locked):
		id.locked = true
		if locked.PublicKey != nil {
			id.public = locked.PublicKey
		}
	case id.public == nil:
		return id, fmt.Errorf("%s: %w", path, err)
	}
	return id, nil
}

// touched reports whether each use of a key waits for a touch of a security key.
func touched(key ssh.PublicKey) bool { return strings.HasPrefix(key.Type(), "sk-") }

func same(a, b ssh.PublicKey) bool { return string(a.Marshal()) == string(b.Marshal()) }

// signers are the keys to try, in the order of ssh. Certificates, the agent's keys the config names, the agent's
// other keys, and then the key files.
func (s *signIn) signers() ([]ssh.Signer, error) {
	files, named, err := s.conf.Identities()
	if err != nil {
		return nil, s.refuse(Program, "IdentityFile: %w", err)
	}
	certs, err := s.conf.Paths("certificatefile")
	if err != nil {
		return nil, s.refuse(Program, "CertificateFile: %w", err)
	}
	var ids []identity
	for _, file := range files {
		id, err := readIdentity(file)
		if err != nil {
			s.tell("Load key: %v\n", err)
			continue
		}
		if id.public != nil || id.locked {
			ids = append(ids, id)
		}
	}
	held := s.agentKeys()
	var listed, own, files2 []ssh.Signer
	for _, id := range ids {
		at := slices.IndexFunc(held, func(have ssh.Signer) bool { return id.public != nil && same(have.PublicKey(), id.public) })
		if at >= 0 {
			listed = append(listed, held[at])
			held = slices.Delete(held, at, at+1)
			continue
		}
		if signer := s.fileSigner(id, named); signer != nil {
			files2 = append(files2, signer)
		}
	}
	if !s.conf.Yes("identitiesonly") {
		own = held
	}
	keys := slices.Concat(listed, own, files2)
	if len(certs) == 0 {
		for _, file := range files {
			certs = append(certs, file+"-cert.pub")
		}
	}
	keys = append(certificates(certs, slices.Concat(listed, held, files2)), keys...)
	keys = slices.DeleteFunc(keys, func(key ssh.Signer) bool {
		return s.o.NoTouch && touched(key.PublicKey()) || strong(s.conf, key.PublicKey()) != nil
	})
	return s.accepted(keys)
}

// accepted holds the keys to the algorithms of the config.
func (s *signIn) accepted(keys []ssh.Signer) ([]ssh.Signer, error) {
	spec := s.conf.Value("pubkeyacceptedalgorithms")
	if spec == "" {
		return keys, nil
	}
	usual := ssh.SupportedAlgorithms().PublicKeyAuths
	names, err := assemble(spec, usual, append(slices.Clone(usual), ssh.InsecureAlgorithms().PublicKeyAuths...))
	if err != nil {
		return nil, s.refuse(Program, "PubkeyAcceptedAlgorithms: %w", err)
	}
	var out []ssh.Signer
	for _, key := range keys {
		var fit []string
		for _, name := range names {
			if kindOf(name) == key.PublicKey().Type() {
				fit = append(fit, name)
			}
		}
		if len(fit) == 0 {
			continue
		}
		if with, ok := key.(ssh.AlgorithmSigner); ok {
			if limited, err := ssh.NewSignerWithAlgorithms(with, fit); err == nil {
				key = limited
			}
		}
		out = append(out, key)
	}
	return out, nil
}

// certificates pairs each certificate file with the key it is for.
func certificates(files []string, keys []ssh.Signer) []ssh.Signer {
	var out []ssh.Signer
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		key, _, _, _, err := ssh.ParseAuthorizedKey(text)
		if err != nil {
			continue
		}
		cert, ok := key.(*ssh.Certificate)
		if !ok {
			continue
		}
		for _, signer := range keys {
			if same(signer.PublicKey(), cert.Key) {
				if with, err := ssh.NewCertSigner(cert, signer); err == nil {
					out = append(out, with)
				}
				break
			}
		}
	}
	return out
}

// agentKeys are the keys of the user's agent.
func (s *signIn) agentKeys() []ssh.Signer {
	socket, err := agentSocket(s.conf)
	if err != nil || socket == "" {
		return nil
	}
	if s.socket == nil {
		var dialer net.Dialer
		if s.socket, err = dialer.DialContext(s.ctx, "unix", socket); err != nil {
			s.socket = nil
			s.o.logf("%s: the key agent gives no answer: %v", s.conf.Name, err)
			return nil
		}
		// A key that waits for a touch holds the question open. The end of the try ends it.
		context.AfterFunc(s.ctx, s.close)
		s.keyring = agent.NewClient(s.socket)
	}
	keys, err := s.keyring.Signers()
	if err != nil {
		s.o.logf("%s: the key agent lists no keys: %v", s.conf.Name, err)
		return nil
	}
	return keys
}

// fileSigner is the signer of a key file, or nil for a key this client cannot use.
func (s *signIn) fileSigner(id identity, named bool) ssh.Signer {
	switch {
	case id.signer != nil:
		return id.signer
	case id.public != nil && touched(id.public):
		if !s.o.NoTouch && exists(id.path) {
			s.program = "the security key of " + id.path + " is in no agent, and gmux's own ssh does not reach it"
		}
	case id.locked:
		if s.conf.Yes("usekeychain") {
			s.program = "the passphrase of " + id.path + " is in the keychain"
			return nil
		}
		if s.asks() && id.public != nil {
			return &lockedKey{s: s, id: id}
		}
		if s.asks() && named {
			s.program = "the key file " + id.path + " needs its passphrase before it says which key it is"
		}
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// lockedKey is a key file with a passphrase. It asks for the passphrase once the host takes the key.
type lockedKey struct {
	s    *signIn
	id   identity
	open ssh.AlgorithmSigner
}

func (k *lockedKey) PublicKey() ssh.PublicKey { return k.id.public }

func (k *lockedKey) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return k.SignWithAlgorithm(rand, data, "")
}

func (k *lockedKey) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	if k.open == nil {
		if err := k.unlock(); err != nil {
			return nil, err
		}
	}
	return k.open.SignWithAlgorithm(rand, data, algorithm)
}

func (k *lockedKey) unlock() error {
	text, err := os.ReadFile(k.id.path)
	if err != nil {
		return err
	}
	tries, err := strconv.Atoi(k.s.conf.Value("numberofpasswordprompts"))
	if err != nil {
		return err
	}
	for range tries {
		word, err := k.s.o.Console.Ask(k.s.ctx, "Enter passphrase for key '"+k.id.path+"': ", true)
		if err != nil {
			return err
		}
		if word == "" {
			break
		}
		raw, err := ssh.ParseRawPrivateKeyWithPassphrase(text, []byte(word))
		if err != nil {
			continue
		}
		signer, err := ssh.NewSignerFromKey(raw)
		if err != nil {
			return err
		}
		with, ok := signer.(ssh.AlgorithmSigner)
		if !ok {
			return fmt.Errorf("%s: this key signs in no way ssh knows", k.id.path)
		}
		k.open = with
		k.s.lend(raw, k.id.path)
		return nil
	}
	return fmt.Errorf("the passphrase of %s was not given", k.id.path)
}

// lend gives an opened key to the agent, when the config says to.
func (s *signIn) lend(raw any, path string) {
	how := s.conf.List("addkeystoagent")
	if s.keyring == nil || len(how) != 1 || !strings.EqualFold(how[0], "yes") {
		return
	}
	if err := s.keyring.Add(agent.AddedKey{PrivateKey: raw, Comment: path}); err != nil {
		s.o.logf("%s: the key agent did not take %s: %v", s.conf.Name, path, err)
	}
}

func rsaBits(key ssh.PublicKey) int {
	if with, ok := key.(ssh.CryptoPublicKey); ok {
		if plain, ok := with.CryptoPublicKey().(*rsa.PublicKey); ok {
			return plain.N.BitLen()
		}
	}
	return 0
}
